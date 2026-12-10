import numpy as np
import pandas as pd

HORIZONS = (1, 3, 5, 10, 15, 30, 60)

CLASSIFICATION_THRESHOLDS = {
    1: 0.002,
    3: 0.0025,
    5: 0.003,
    10: 0.004,
    15: 0.005,
    30: 0.007,
    60: 0.01,
}

MIN_VOL_HORIZON = 2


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
    thresholds: dict[int, float] = CLASSIFICATION_THRESHOLDS,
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

        # 5. Direction classification
        threshold = thresholds[horizon]

        df[f"target_direction_{horizon}m"] = np.select(
            [
                returns > threshold,
                returns < -threshold,
            ],
            [
                1,
                -1,
            ],
            default=0,
        )

        # Incomplete future windows must not become Neutral.
        df.loc[
            returns.isna(),
            f"target_direction_{horizon}m"
        ] = np.nan

    return df
