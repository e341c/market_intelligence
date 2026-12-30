import numpy as np
import pandas as pd

from src.features.windows import WINDOWS


def add_volume_features(
    df: pd.DataFrame,
    windows: tuple[int, ...] = WINDOWS,
) -> pd.DataFrame:
    df = df.copy()

    volume = df["volume"].clip(lower=0)
    vol_log = np.log1p(volume)

    for window in windows:
        rolling = volume.rolling(
            window=window,
            min_periods=window,
        )

        # Log-scaled absolute volume features
        df[f"volume_sum_{window}m"] = np.log1p(rolling.sum())
        df[f"volume_mean_{window}m"] = np.log1p(rolling.mean())
        df[f"volume_std_{window}m"] = np.log1p(rolling.std())

        # Скользящее окно по log1p(volume)
        roll_log = vol_log.rolling(window=window, min_periods=window)
        # True, если все объёмы в окне одинаковы (например, все нули)
        flat = roll_log.max() == roll_log.min()
        # z = (x - среднее) / std; в плоском окне отклонения нет, поэтому 0
        df[f"volume_zscore_{window}m"] = (
            (vol_log - roll_log.mean()) / roll_log.std().where(~flat)
        ).mask(flat, 0.0)

    # Log volume change
    df["volume_change"] = vol_log - vol_log.shift(1)

    return df
