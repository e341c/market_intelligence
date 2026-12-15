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
    """Поток ордеров за минуту t: покупки и продажи в USD."""
    t: int
    buy: float
    sell: float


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


class LoadedModel:
    """Загруженная модель вместе со своей спецификацией из models.json."""

    def __init__(self, spec: dict):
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
        # "class": "src.models.direction:LinearModel" -> импортируем класс
        module_name, cls_name = spec["class"].split(":")
        cls = getattr(importlib.import_module(module_name), cls_name)
        # если init_args не заданы: (число признаков, число таргетов)
        args = spec.get("init_args", [len(spec["features"]), len(targets)])
        self.net = cls(*args, **spec.get("init_kwargs", {}))
        # weights_only=True: безопасная загрузка, читаются только тензоры
        self.net.load_state_dict(torch.load(spec["weights"], map_location="cpu", weights_only=True))
        self.net.eval()  # режим инференса

    @property
    def name(self) -> str:
        return self.spec["name"]

    def activate(self, raw: np.ndarray) -> np.ndarray:
        """Постобработка выхода: sigmoid(x) = 1 / (1 + e^-x) для логитов, иначе без изменений."""
        if self.spec.get("activation") == "sigmoid":
            return 1.0 / (1.0 + np.exp(-raw))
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
            conf = max(sig, 1.0 - sig)
        return {
            "pool": pool, "model": self.name, "kind": self.kind, "unit": self.unit,
            "targets": vals, "display": {t: v * self.scale for t, v in vals.items()},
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
            row, missing = last_feature_row([c.model_dump() for c in item.candles], item.as_of,
                                            model.spec["features"], [f.model_dump() for f in item.flow], item.flow_from)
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
            y_hat = model.activate(model.net(x).cpu().numpy())  # (N, n_targets)
        for item, y in zip(ok_items, y_hat):
            results.append(model.result(item.pool, y))
    return {"results": results}
