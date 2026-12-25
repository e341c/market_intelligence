"""Inference adapter that uses the training feature pipeline."""

import numpy as np
import pandas as pd

from src.features.pipeline import build_features

MINUTE = 60


def _minute_timestamp(values):
    return pd.to_datetime(values, unit="s", utc=True).dt.floor("min")


def _prepare_ohlcv(candles, as_of):
    """Convert API candle fields to the training OHLCV schema and fill gaps."""
    frame = pd.DataFrame(candles)
    if frame.empty:
        return frame

    frame["timestamp"] = _minute_timestamp(frame["t"])
    frame = frame.rename(
        columns={"o": "open", "h": "high", "l": "low", "c": "close", "v": "volume"}
    )
    frame = (
        frame.sort_values("timestamp")
        .drop_duplicates("timestamp", keep="last")
        .set_index("timestamp")[["open", "high", "low", "close", "volume"]]
    )

    as_of_minute = pd.to_datetime((as_of // MINUTE) * MINUTE, unit="s", utc=True)
    minute_index = pd.date_range(frame.index[0], as_of_minute, freq="min")
    frame = frame.reindex(minute_index)
    frame.index.name = "timestamp"
    frame["close"] = frame["close"].ffill()
    for column in ("open", "high", "low"):
        frame[column] = frame[column].fillna(frame["close"])
    frame["volume"] = frame["volume"].fillna(0.0)
    return frame.reset_index()


def _prepare_trades(flow, flow_from, candles, as_of):
    """Build the minute-indexed aggregate shape expected by the training pipeline.

    The current inference API provides per-minute buy/sell USD totals. Other
    aggregate columns are carried so add_flow_features can run; values that
    cannot be recovered from those totals stay missing.
    """
    candle_times = pd.to_datetime(candles["timestamp"], utc=True)
    if candle_times.empty:
        return pd.DataFrame()

    end = pd.to_datetime((as_of // MINUTE) * MINUTE, unit="s", utc=True)
    # Build the full candle-aligned minute grid even when flow_from is after
    # as_of (the Go backend uses that sentinel for unknown coverage). Missing
    # flow stays NaN; the shared training pipeline only fills quiet candle
    # minutes with zero and will reject model rows whose requested features
    # are still unavailable.
    start = candle_times.min()
    if start > end:
        return pd.DataFrame()

    buckets = pd.date_range(start, end, freq="min")
    trades = pd.DataFrame(index=buckets)
    trades.index.name = "bucket"
    for column in (
        "buy_volume", "sell_volume", "trade_count", "avg_trade_size",
        "max_trade_size", "volume_delta", "tfi",
    ):
        trades[column] = np.nan

    for item in flow or []:
        bucket = _minute_timestamp(pd.Series([item["t"]])).iloc[0]
        if bucket not in trades.index:
            continue
        buy = float(item.get("buy_volume", item.get("buy", 0.0)))
        sell = float(item.get("sell_volume", item.get("sell", 0.0)))
        trades.at[bucket, "buy_volume"] = buy
        trades.at[bucket, "sell_volume"] = sell
        # These fields are not recoverable from buy/sell totals.
        # trades.at[bucket, "trade_count"] = item.get("trade_count", 1.0)
        # trade_count — number of trades in the minute; NaN (not 1) if the backend did not send it
        trades.at[bucket, "trade_count"] = item.get("trade_count", np.nan)
        trades.at[bucket, "avg_trade_size"] = item.get("avg_trade_size", np.nan)
        trades.at[bucket, "max_trade_size"] = item.get("max_trade_size", np.nan)
        trades.at[bucket, "volume_delta"] = buy - sell
        total = buy + sell
        trades.at[bucket, "tfi"] = (buy - sell) / total if total else np.nan

    return trades


def last_feature_row(candles, as_of, names, flow=None, flow_from=None):
    """Return model inputs in training feature order and missing feature names."""
    ohlcv = _prepare_ohlcv(candles, as_of)
    if ohlcv.empty:
        return None, ["no candles"]

    trades = _prepare_trades(flow, flow_from, ohlcv, as_of)
    if trades.empty:
        return None, ["no flow coverage"]

    # Use the exact builder that produced the training dataset.
    featured = build_features(ohlcv, trades)
    missing_columns = [name for name in names if name not in featured.columns]
    if missing_columns:
        return None, [f"feature not produced: {name}" for name in missing_columns]

    as_of_time = ohlcv["timestamp"].iloc[-1]
    last = featured.loc[featured["timestamp"] == as_of_time, names].iloc[-1]
    missing_values = [name for name, value in last.items() if not np.isfinite(value)]
    if missing_values:
        return None, missing_values
    return last.to_numpy(dtype="float64"), []
