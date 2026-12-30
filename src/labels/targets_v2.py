"""Volatility-scaled target: y = return_h / (rv_60m * sqrt(h)). v1 targets are not changed."""
import numpy as np
import pandas as pd

from src.utils import to_utc

HORIZONS_V2 = (5, 15, 30, 60, 240)  # minutes
CLIP = 10.0                         # limit of the scaled target, in "sigmas"


def expected_move(df: pd.DataFrame, h: int) -> np.ndarray:
    """Typical h-minute move: 1m volatility * sqrt(h). Uses past data only."""
    return df["rv_60m"].to_numpy(float) * np.sqrt(h)


def add_targets_v2(df: pd.DataFrame, price: pd.DataFrame | None = None) -> pd.DataFrame:
    """Add target_ret2_{h}m (simple return) and target_volret_{h}m.

    price: candles the trade will be executed on (timestamp, close). None = pool candles.
    Pass Binance candles if you trade on Binance.
    """
    df = df.copy()
    time = pd.DatetimeIndex(to_utc(df["timestamp"]))
    source = df if price is None else price
    close = source.set_index(pd.DatetimeIndex(to_utc(source["timestamp"])))["close"]
    close = close.reindex(pd.date_range(time.min(), time.max(), freq="min"))  # gaps stay NaN
    for h in HORIZONS_V2:
        future = (close.shift(-h) / close - 1).reindex(time).to_numpy()       # close[t+h]/close[t]-1
        move = expected_move(df, h)
        move = np.where(move > 0, move, np.nan)
        df[f"target_ret2_{h}m"] = future
        df[f"target_volret_{h}m"] = np.clip(future / move, -CLIP, CLIP)
    return df
