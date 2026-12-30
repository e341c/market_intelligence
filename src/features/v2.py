"""Feature set v2 = v1 (cleaned) + short returns, candle shape, trade detail and Binance lead."""
import numpy as np
import pandas as pd

from src.ml import config
from src.utils import to_utc

SHORT_RETURNS = (1, 2, 3)     # minutes
RV_WINDOWS = (5, 15, 60)      # realised volatility windows, minutes
LARGE_WINDOW = "24h"          # history used to decide what a "large" trade is
LARGE_QUANTILE = 0.95         # trades above this past quantile are large

NEW_FEATURES = (
    [f"return_{w}m_log" for w in SHORT_RETURNS]
    + [f"rv_{w}m" for w in RV_WINDOWS]
    + ["close_position", "trade_count", "trade_count_z60", "large_trade_share",
       "flow_to_volume_60m", "last_vs_vwap"]
    + [f"sol_bn_return_{w}m" for w in (1, 3, 5)]
    + [f"btc_bn_return_{w}m" for w in (1, 5)]
    + ["bn_gap", "bn_gap_z60"]
)
# v1 minus atr_* (price units, drifts with SOL price) and volume_sum_* (same information as mean)
FEATURES_V2 = [f for f in config.FEATURES
               if not f.startswith(("atr_", "volume_sum_"))] + NEW_FEATURES


def minute_grid(series: pd.Series) -> pd.Series:
    """Insert missing minutes as NaN, so shift(n) and rolling(n) mean n minutes."""
    return series.reindex(pd.date_range(series.index.min(), series.index.max(), freq="min"))


def log_return(close: pd.Series, w: int) -> pd.Series:
    """log(close[t] / close[t-w])."""
    return np.log(close / close.shift(w))


def zscore(series: pd.Series, w: int = 60) -> pd.Series:
    """(x - rolling mean) / rolling std over the last w minutes."""
    rolling = series.rolling(w, min_periods=w)
    return (series - rolling.mean()) / rolling.std().replace(0, np.nan)


def trade_features(trades: pd.DataFrame) -> pd.DataFrame:
    """Per-minute features from RAW trades (the cleaned CSV)."""
    t = trades.drop_duplicates("tx_hash").copy()
    t["time"] = pd.to_datetime(t["block_timestamp"], utc=True)
    t["usd"] = pd.to_numeric(t["volume_in_usd"], errors="coerce")
    buy = t["kind"].str.lower() == "buy"
    # SOL price: the token received on a buy, the token given on a sell
    t["price"] = pd.to_numeric(t["price_to_in_usd"].where(buy, t["price_from_in_usd"]), errors="coerce")
    t = t.dropna(subset=["time", "usd", "price"]).sort_values("time", kind="stable").set_index("time")
    t["minute"] = t.index.floor("min")

    # Large = above the quantile of EARLIER minutes: computed per minute, then shifted by 1 minute
    limit = t["usd"].rolling(LARGE_WINDOW).quantile(LARGE_QUANTILE).groupby(t["minute"]).last().shift(1)
    t["large_usd"] = t["usd"].where(t["usd"] > t["minute"].map(limit), 0.0)
    t["signed"] = np.where(t["kind"].str.lower() == "buy", t["usd"], -t["usd"])
    t["units"] = t["usd"] / t["price"]                       # SOL amount, for VWAP = usd / units

    g = t.groupby("minute").agg(count=("usd", "size"), usd=("usd", "sum"), large=("large_usd", "sum"),
                                signed=("signed", "sum"), units=("units", "sum"), last=("price", "last"))
    g = g.reindex(pd.date_range(g.index.min(), g.index.max(), freq="min"))
    g[["count", "usd", "large", "signed"]] = g[["count", "usd", "large", "signed"]].fillna(0)  # quiet minute

    out = pd.DataFrame(index=g.index)
    out["trade_count"] = np.log1p(g["count"])
    out["trade_count_z60"] = zscore(out["trade_count"])
    out["large_trade_share"] = (g["large"] / g["usd"].replace(0, np.nan)).fillna(0)
    out["flow_to_volume_60m"] = g["signed"] / g["usd"].rolling(60, min_periods=60).mean().replace(0, np.nan)
    out["last_vs_vwap"] = np.log(g["last"] / (g["usd"] / g["units"])).fillna(0)   # 0 if no trades
    return out


def add_v2_features(df: pd.DataFrame, trades: pd.DataFrame, sol: pd.DataFrame, btc: pd.DataFrame):
    """df = output of v1 build_features; returns it with all NEW_FEATURES."""
    df = df.copy()
    time = pd.DatetimeIndex(to_utc(df["timestamp"]))
    candles = df.set_index(time)
    close = minute_grid(candles["close"])
    new = pd.DataFrame(index=close.index)

    for w in SHORT_RETURNS:
        new[f"return_{w}m_log"] = log_return(close, w)
    one_minute = log_return(close, 1)
    for w in RV_WINDOWS:
        new[f"rv_{w}m"] = one_minute.rolling(w, min_periods=w).std()   # true 1m-return volatility
    span = (candles["high"] - candles["low"]).replace(0, np.nan)
    new["close_position"] = ((candles["close"] - candles["low"]) / span).fillna(0.5).reindex(new.index)

    for name, bars in (("sol", sol), ("btc", btc)):
        bn = bars.set_index(pd.DatetimeIndex(to_utc(bars["timestamp"])))["close"].reindex(new.index)
        for w in ((1, 3, 5) if name == "sol" else (1, 5)):
            new[f"{name}_bn_return_{w}m"] = log_return(bn, w)
        if name == "sol":
            new["bn_gap"] = np.log(bn / close)      # >0: Binance is above the pool
            new["bn_gap_z60"] = zscore(new["bn_gap"])

    new = new.join(trade_features(trades))
    new = new.reindex(time)
    new.index = df.index
    return pd.concat([df.drop(columns=[c for c in new.columns if c in df.columns]), new], axis=1)
