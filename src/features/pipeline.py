import numpy as np
import pandas as pd

from src.features.price import add_price_features
from src.features.time import add_time_features
from src.features.trade_flow import add_flow_features
from src.features.volatility import add_volatility_features
from src.features.volume import add_volume_features
from src.features.windows import WINDOWS
from src.utils import to_utc

# Колонки потока сделок; в минуты без сделок они равны 0
FLOW_COLS = ["buy_volume", "sell_volume", "trade_count",
             "avg_trade_size", "max_trade_size", "volume_delta", "tfi"]
# Колонка, разделяющая пулы
POOL_COL = "pool_address"


def build_features(ohlcv, trades, windows=WINDOWS, fill_gaps=True):
    """Строит все признаки, отдельно по каждому пулу.

    windows   - окна в минутах (целые, не меньше 2: std по 1 точке не существует)
    fill_gaps - считать отсутствующую свечу минутой без сделок
    """
    # Проверяем окна до начала расчётов
    if not windows or any(w < 2 for w in windows):
        raise ValueError(f"Окна должны быть >= 2 минут: {windows}")

    df = ohlcv.copy()
    # Ключ объединения: UTC-время, округлённое вниз до минуты
    df["timestamp"] = to_utc(df["timestamp"]).dt.floor("min")

    flow = trades.copy()
    if "bucket" not in flow.columns:
        flow = flow.rename_axis("bucket").reset_index()
    flow["timestamp"] = to_utc(flow["bucket"]).dt.floor("min")

    # Один пул: группировка не нужна
    if POOL_COL not in df.columns or df[POOL_COL].nunique() <= 1:
        return _build_one(df, flow, windows, fill_gaps)

    # Несколько пулов: без адреса пула в trades сделки перемешаются
    if POOL_COL not in flow.columns:
        raise ValueError(f"В trades нет колонки {POOL_COL}")

    parts = [
        _build_one(part, flow[flow[POOL_COL] == pool], windows, fill_gaps)
        for pool, part in df.groupby(POOL_COL, sort=False)
    ]
    return pd.concat(parts, ignore_index=True)


def _fill_minutes(df):
    """Дополняет свечи одного пула до непрерывной минутной сетки."""
    # Все минуты от первой до последней свечи
    grid = pd.date_range(df["timestamp"].min(), df["timestamp"].max(), freq="min")
    # True для минут, которых не было во входных данных
    missing = ~grid.isin(df["timestamp"])

    full = df.set_index("timestamp").reindex(grid).rename_axis("timestamp").reset_index()
    # Цена в пропущенную минуту = последняя известная цена закрытия
    last_close = full["close"].ffill()
    for col in ("open", "high", "low", "close"):
        full.loc[missing, col] = last_close[missing]
    # Сделок не было, значит объём равен 0
    full.loc[missing, "volume"] = 0.0
    if POOL_COL in full.columns:
        full[POOL_COL] = full[POOL_COL].ffill()
    return full


def _build_one(df, flow, windows, fill_gaps):
    """Считает признаки для одного пула."""
    df = df.sort_values("timestamp").drop_duplicates("timestamp")
    # Запоминаем настоящие минуты, чтобы потом убрать добавленные
    real_minutes = df["timestamp"]
    if fill_gaps:
        df = _fill_minutes(df)

    df = add_price_features(df, windows=windows)
    df = add_volume_features(df, windows=windows)
    df = add_time_features(df)
    df = add_volatility_features(df, windows=windows, atr_periods=windows)

    flow = flow[["timestamp"] + [c for c in FLOW_COLS if c in flow.columns]]
    flow = flow.drop_duplicates("timestamp")

    # Период, покрытый trades: от первой до последней минуты со сделками
    cover_start, cover_end = flow["timestamp"].min(), flow["timestamp"].max()
    # Сетка берётся из OHLCV внутри этого периода
    grid = df.loc[df["timestamp"].between(cover_start, cover_end),
                  ["timestamp", "volume"]]
    flow = grid[["timestamp"]].merge(flow, on="timestamp", how="left")
    # reindex добавляет колонки, которых нет на входе (volume_delta, tfi)
    flow = flow.reindex(columns=["timestamp"] + FLOW_COLS)
    flow[FLOW_COLS] = flow[FLOW_COLS].astype(float)

    # Была ли в эту минуту хоть одна сделка
    flow["has_trades"] = flow["trade_count"].notna()
    # Тихая минута: сделок нет и объём свечи равен 0
    quiet = ~flow["has_trades"].to_numpy() & (grid["volume"].to_numpy() == 0)
    flow.loc[quiet, FLOW_COLS] = 0.0
    # Остальные пропуски (volume > 0, сделок нет) - настоящие дыры, остаются NaN

    flow = add_flow_features(flow, windows=windows)

    tfi_cols = [f"tfi_{w}m" for w in windows]
    df = df.merge(flow[["timestamp", "has_trades"] + FLOW_COLS + tfi_cols],
                  on="timestamp", how="left")
    # Вне покрытия trades флаг равен False
    df["has_trades"] = df["has_trades"].eq(True)
    # Минутные признаки потока достоверны, если trade_count известен
    df["flow_ok"] = df["trade_count"].notna()

    # Убираем искусственные минуты: на выходе только исходные свечи
    return df[df["timestamp"].isin(real_minutes)].reset_index(drop=True)