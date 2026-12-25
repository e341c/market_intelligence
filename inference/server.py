"""Сервис инференса: загружает PyTorch-модели из models.json и отдаёт прогнозы Go-бэкенду.

Запуск (из корня вашего ML-проекта, чтобы работал импорт src.models.direction):
    pip install fastapi uvicorn torch numpy pandas
    PYTHONPATH=. MODELS_CONFIG=inference/models.json uvicorn inference.server:app --port 8001

Типы моделей (поле kind в models.json):
    return     - предсказанная лог-доходность по горизонтам; сигнал = знак ŷ
    direction  - вероятность роста (activation: sigmoid, если модель выдаёт логиты); сигнал = P(up) > 0.5
    volatility - прогноз будущей волатильности (контекст риска, без направления)
    mfe / mae  - ожидаемые максимальные благоприятное / неблагоприятное отклонения (контекст риска)
"""
import importlib
import json
import logging
import math
import os
import re

import numpy as np
import torch
from fastapi import FastAPI, Request
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse
from pydantic import BaseModel

from inference.features import last_feature_row

# from src.features.pipeline import build_features

# Путь к конфигу со списком моделей.
CONFIG_PATH = os.environ.get("MODELS_CONFIG", "inference/models.json")

# Как показывать значения по типам: scale - множитель для отображения, unit - подпись единицы.
KIND_DISPLAY = {
    "return": (1e4, "bp"),      # лог-доходность -> базисные пункты
    "direction": (100.0, "%"),  # вероятность -> проценты
    "volatility": (1e4, "bp"),  # σ в долях -> базисные пункты
    "mfe": (1e4, "bp"),
    "mae": (1e4, "bp"),
}
# Типы, у которых есть направленный сигнал (их точность проверяется по факту).
DIRECTIONAL = ("return", "direction")


class CandleIn(BaseModel):
    """Свеча: t - unix-время, o/h/l/c - цены, v - объём (USD)."""
    t: int
    o: float
    h: float
    l: float
    c: float
    v: float


class FlowIn(BaseModel):
    """Поток ордеров за минуту t: суммы и размеры сделок в USD."""
    t: int                                # unix-время начала минуты
    buy: float                            # сумма покупок
    sell: float                           # сумма продаж
    trade_count: int | None = None        # число сделок за минуту
    avg_trade_size: float | None = None   # (buy + sell) / trade_count
    max_trade_size: float | None = None   # самая крупная сделка за минуту


class Item(BaseModel):
    """Один пул: свечи, поток ордеров и момент прогноза as_of.

    flow_from - с какого момента поток известен полностью (раньше - неизвестен)."""
    pool: str
    as_of: int
    candles: list[CandleIn]
    flow: list[FlowIn] = []
    flow_from: int | None = None


class PredictRequest(BaseModel):
    """Запрос на прогноз; models=None означает «все модели из конфига»."""
    items: list[Item]
    models: list[str] | None = None


def horizon_of(target: str):
    """Горизонт в минутах из имени таргета: target_direction_15m -> 15 (None, если не распознан)."""
    m = re.search(r"(\d+)m$", target)
    return int(m.group(1)) if m else None


def import_class(path: str):
    """Импортирует класс по строке "модуль:Класс" из models.json."""
    module_name, cls_name = path.split(":")
    return getattr(importlib.import_module(module_name), cls_name)


class LoadedModel:
    """Загруженная модель вместе со своей спецификацией из models.json."""

    def __init__(self, spec: dict):
        """Читает спецификацию, создаёт сеть и (если объявлены) скейлеры, загружает веса."""
        self.spec = spec
        self.kind = spec.get("kind", "return")
        if self.kind not in KIND_DISPLAY:
            raise ValueError(f"{spec['name']}: неизвестный kind {self.kind}")
        self.scale, self.unit = KIND_DISPLAY[self.kind]
        self.scale = spec.get("display_scale", self.scale)
        self.unit = spec.get("unit", self.unit)
        # сигнальный таргет: обязателен для направленных, для остальных - 5m или первый
        targets = spec["targets"]
        self.signal_target = spec.get("signal_target")
        if self.kind in DIRECTIONAL and not self.signal_target:
            raise ValueError(f"{spec['name']}: для kind={self.kind} нужен signal_target")
        if not self.signal_target:
            self.signal_target = next((t for t in targets if horizon_of(t) == 5), targets[0])

        # weights_only=True: безопасная загрузка без выполнения произвольного кода
        ckpt = torch.load(spec["weights"], map_location="cpu", weights_only=True)
        if "model" not in ckpt:
            ckpt = {"model": ckpt}  # старый формат: в файле только state_dict сети

        # порядок колонок должен совпадать с обучением
        # сверяем колонки с чекпойнтом: его порядок - это порядок при обучении
        for key in ("features", "targets"):
            if key not in ckpt:
                continue  # старый формат чекпойнта: остаётся порядок из models.json
            trained = list(ckpt[key])       # колонки и порядок при обучении
            declared = list(self.spec[key]) # колонки из models.json
            missing = sorted(set(trained) - set(declared))  # есть в чекпойнте, нет в JSON
            extra = sorted(set(declared) - set(trained))    # есть в JSON, нет в чекпойнте
            # разный состав или разная длина (дубликаты) - это настоящая ошибка
            if missing or extra or len(trained) != len(declared):
                raise ValueError(f"{self.name}: {key} не совпадают, не хватает {missing}, лишние {extra}")
            self.spec[key] = trained  # дальше везде используется порядок обучения

        # если init_args не заданы: (число признаков, число таргетов)
        args = spec.get("init_args", [len(spec["features"]), len(targets)])
        self.net = import_class(spec["class"])(*args, **spec.get("init_kwargs", {}))
        self.net.load_state_dict(ckpt["model"])
        self.net.eval()  # режим инференса

        # скейлеры необязательны: None, если модель обучалась без них
        self.x_scaler = self._load_scaler(ckpt, "x_scaler", len(spec["features"]))
        self.y_scaler = self._load_scaler(ckpt, "y_scaler", len(targets))

    def _load_scaler(self, ckpt: dict, key: str, num_features: int):
        """
        Создаёт скейлер "x_scaler" или "y_scaler" и загружает статистики обучающей выборки.
        models.json и чекпойнт обязаны согласоваться, иначе прогнозы будут молча неверными.
        """
        class_path = self.spec.get(key)  # "модуль:Класс", null или отсутствует
        state = ckpt.get(key)            # mean/std, сохранённые вместе с моделью
        if class_path is None:
            if state is not None:
                raise ValueError(f"{self.name}: в чекпойнте есть {key}, но в models.json он не объявлен")
            return None
        if state is None:
            raise ValueError(f"{self.name}: {key} объявлен в models.json, но его нет в чекпойнте")
        scaler = import_class(class_path)(num_features=num_features)  # пустой объект нужной формы
        scaler.load_state_dict(state)
        return scaler.eval()

    @property
    def name(self) -> str:
        """Имя модели из models.json."""
        return self.spec["name"]

    @torch.no_grad()
    def predict(self, x: torch.Tensor) -> np.ndarray:
        """Сырые признаки (N, n_features) -> прогнозы (N, n_targets) в единицах таргета."""
        if self.x_scaler is not None:
            x = self.x_scaler.transform(x)  # x_s = (x - x_mean) / x_std
        y = self.net(x)
        if self.y_scaler is not None:
            y = self.y_scaler.inverse_transform(y)  # y = y_s * y_std + y_mean
        return self.activate(y.cpu().numpy())

    def activate(self, raw: np.ndarray) -> np.ndarray:
        """Постобработка выхода модели.

        sigmoid:      p = 1 / (1 + e^-x)  - для логитов
        tanh_to_unit: p = (s + 1) / 2     - для выхода tanh: -1..1 -> 0..1, 0.5 = нейтрально
        """
        activation = self.spec.get("activation")
        if activation == "sigmoid":
            return 1.0 / (1.0 + np.exp(-raw))
        if activation == "tanh_to_unit":
            return (raw + 1.0) / 2.0
        return raw

    def result(self, pool: str, y: np.ndarray) -> dict:
        """Собирает ответ по одной паре (пул, модель)."""
        targets = self.spec["targets"]
        vals = {t: float(v) for t, v in zip(targets, y)}
        sig = vals[self.signal_target]
        sign, conf = 0, None
        if self.kind == "return":
            sign = (sig > 0) - (sig < 0)  # знак предсказанной доходности
            sigma = (self.spec.get("resid_std") or {}).get(self.signal_target)
            if sigma and sigma > 0:
                # P(знак верен) ~ Φ(|ŷ|/σ), Φ(z) = 0.5 (1 + erf(z/√2)); σ = std остатков на валидации
                conf = 0.5 * (1.0 + math.erf(abs(sig) / sigma / math.sqrt(2.0)))
        elif self.kind == "direction":
            sign = (sig > 0.5) - (sig < 0.5)  # P(up) выше или ниже 50%
            conf = max(sig, 1.0 - sig)        # вероятность выбранной стороны
        return {
            "pool": pool, "model": self.name, "kind": self.kind, "unit": self.unit,
            "targets": vals, "display": {t: v * self.scale for t, v in vals.items()},  # значение * scale
            "signal_target": self.signal_target, "signal_value": sig, "signal_sign": int(sign),
            "horizon_min": horizon_of(self.signal_target) or 0, "confidence": conf, "error": "",
        }


def load_models() -> dict:
    """Читает models.json и загружает все модели."""
    with open(CONFIG_PATH, encoding="utf-8") as f:
        specs = json.load(f)
    return {s["name"]: LoadedModel(s) for s in specs}


MODELS = load_models()
app = FastAPI(title="qMeridian inference")
# Логгер uvicorn: сообщения попадают в тот же терминал, что и access-лог.
log = logging.getLogger("uvicorn.error")


@app.exception_handler(RequestValidationError)
async def on_validation_error(request: Request, exc: RequestValidationError):
    """Показывает причину ответа 422: какое поле не прошло проверку."""
    errors = [{"loc": list(e["loc"]), "msg": e["msg"], "type": e["type"]} for e in exc.errors()[:5]]
    log.warning("422 на %s: %s", request.url.path, errors)
    return JSONResponse(status_code=422, content={"detail": errors})


@app.get("/health")
def health():
    """Проверка живости и список загруженных моделей."""
    return {"status": "ok", "models": list(MODELS)}


@app.get("/models")
def models():
    """Описание моделей: тип, признаки, таргеты."""
    return [{"name": m.name, "kind": m.kind, "features": m.spec["features"], "targets": m.spec["targets"],
            "signal_target": m.signal_target} for m in MODELS.values()]


@app.post("/predict")
def predict(req: PredictRequest):
    """Считает прогнозы всех (или выбранных) моделей для всех пулов за один проход."""
    results = []
    for model in MODELS.values():
        if req.models and model.name not in req.models:
            continue
        rows, ok_items = [], []
        for item in req.items:
            row, missing = last_feature_row(
                [c.model_dump() for c in item.candles],               # минутные свечи
                item.as_of,                                           # минута прогноза
                model.spec["features"],                               # порядок признаков как при обучении
                [f.model_dump(exclude_none=True) for f in item.flow], # без None, чтобы адаптер подставил NaN
                item.flow_from,                                       # начало известного потока
            )
            if row is None:
                # истории или потока ордеров не хватает - сообщаем, а не выдумываем значение
                shown = ", ".join(missing[:4]) + (f" (+{len(missing) - 4} more)" if len(missing) > 4 else "")
                results.append({"pool": item.pool, "model": model.name, "error": f"features unavailable: {shown}"})
                continue
            rows.append(row)
            ok_items.append(item)
        if not rows:
            continue
        # один forward-pass на модель: X имеет форму (N, n_features)
        x = torch.tensor(np.stack(rows), dtype=torch.float32)
        with torch.no_grad():
            y_hat = model.predict(x)
            # y_hat = model.activate(model.net(x).cpu().numpy())  # (N, n_targets)
        for item, y in zip(ok_items, y_hat):
            results.append(model.result(item.pool, y))
    return {"results": results}
