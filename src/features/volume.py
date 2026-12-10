
import numpy as np
import pandas as pd


def add_volume_features(
    df: pd.DataFrame,
    windows: tuple[int, ...] = (5, 15, 30, 60),
) -> pd.DataFrame:
    df = df.copy()

    for window in windows:
        rolling = df["volume"].rolling(
            window=window,
            min_periods=window,
        )

        df[f"volume_sum_{window}m"] = rolling.sum()
        df[f"volume_mean_{window}m"] = rolling.mean()
        df[f"volume_std_{window}m"] = rolling.std()

        mean = df[f"volume_mean_{window}m"]
        std = df[f"volume_std_{window}m"]

        df[f"volume_zscore_{window}m"] = (
            (df["volume"] - mean) / std.replace(0, np.nan)
        )

    # Log volume change: handles zero volume without division by zero.
    df["volume_change"] = (
        np.log1p(df["volume"])
        - np.log1p(df["volume"].shift(1))
    )

    return df
