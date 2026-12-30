import numpy as np
import pandas as pd

from src.features.windows import WINDOWS

HORIZONS = WINDOWS

MIN_VOL_HORIZON = 2

VOL_LOOKBACK = 1440   # past minutes used to estimate volatility (24 hours)
THRESHOLD_K = 0.5     # larger k = fewer +1/-1 labels, more 0
MIN_THRESHOLD = 0.0011  # never label a move smaller than the trading cost (11 bps)


def auto_threshold(close: pd.Series, horizon: int) -> pd.Series:
    """Per-row direction threshold: max(k * sigma_1m * sqrt(horizon), cost)."""
    returns_1m = np.log(close / close.shift(1))            # log(close[t] / close[t-1])
    sigma = returns_1m.rolling(VOL_LOOKBACK, min_periods=VOL_LOOKBACK).std()  # past only
    threshold = THRESHOLD_K * sigma * np.sqrt(horizon)     # volatility grows with sqrt(time)
    return threshold.clip(lower=MIN_THRESHOLD)             # NaN during the first 24 hours


def _future_rolling(
    series: pd.Series,
    window: int,
    operation: str,
) -> pd.Series:
    """
    Calculate a rolling statistic over the NEXT `window` rows.
    The current row is excluded.
    """

    future = series.shift(-1).iloc[::-1]

    rolling = future.rolling(
        window=window,
        min_periods=window,
    )

    if operation == "max":
        result = rolling.max()
    elif operation == "min":
        result = rolling.min()
    elif operation == "std":
        if window < MIN_VOL_HORIZON:
            raise ValueError("std требует window >= 2")
        result = rolling.std()
    else:
        raise ValueError(f"Unsupported operation: {operation}")

    return result.iloc[::-1]


def add_targets(
    df: pd.DataFrame,
    horizons: tuple[int, ...] = HORIZONS,
    pool_col: str = "pool_address",
) -> pd.DataFrame:

    df = df.copy()

    # If multiple pools are in the same dataset,
    # calculations must be isolated per pool.
    if pool_col in df.columns:
        df = df.sort_values(
            [pool_col, "timestamp"]
        ).reset_index(drop=True)

        groups = df.groupby(pool_col, sort=False).groups.values()
    else:
        df = df.sort_values("timestamp").reset_index(drop=True)
        groups = [df.index]

    for horizon in horizons:

        returns = pd.Series(
            np.nan,
            index=df.index,
            dtype=float,
        )

        mfe = pd.Series(
            np.nan,
            index=df.index,
            dtype=float,
        )

        mae = pd.Series(
            np.nan,
            index=df.index,
            dtype=float,
        )

        future_vol = pd.Series(
            np.nan,
            index=df.index,
            dtype=float,
        )

        for indices in groups:
            group = df.loc[indices]

            close = group["close"]
            high = group["high"]
            low = group["low"]

            # 1. Future return
            future_close = close.shift(-horizon)

            returns.loc[indices] = (
                future_close / close - 1
            )

            # 2. Maximum Favorable Excursion
            future_high = _future_rolling(
                high,
                horizon,
                "max",
            )

            mfe.loc[indices] = (
                future_high / close - 1
            ).to_numpy()

            # 3. Maximum Adverse Excursion
            future_low = _future_rolling(
                low,
                horizon,
                "min",
            )

            mae.loc[indices] = (
                future_low / close - 1
            ).to_numpy()

            # 4. Future realized volatility
            if horizon >= MIN_VOL_HORIZON:
                future_returns = np.log(
                    close / close.shift(1)
                )

                future_vol.loc[indices] = (
                    _future_rolling(
                        future_returns, # type: ignore
                        horizon,
                        "std",
                    ).to_numpy()
                )

        # Save continuous targets
        df[f"target_return_{horizon}m"] = returns
        df[f"target_mfe_{horizon}m"] = mfe
        df[f"target_mae_{horizon}m"] = mae
        if horizon >= MIN_VOL_HORIZON:
            df[f"target_future_volatility_{horizon}m"] = future_vol

        # 5. Direction classification with an automatic threshold, separately per pool
        threshold = pd.Series(np.nan, index=df.index, dtype=float)
        for indices in groups:
            threshold.loc[indices] = auto_threshold(df.loc[indices, "close"], horizon)

        direction = np.select([returns > threshold, returns < -threshold], [1.0, -1.0], default=0.0)

        # Unknown future or unknown volatility must stay NaN, not Neutral
        known = returns.notna() & threshold.notna()
        df[f"target_direction_{horizon}m"] = pd.Series(direction, index=df.index).where(known)

    return df
