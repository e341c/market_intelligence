
import numpy as np
import pandas as pd

from src.features.windows import WINDOWS


def add_price_features(
    df: pd.DataFrame,
    group_col: str | None = "pool_address",
    windows: tuple[int, ...] = WINDOWS,
) -> pd.DataFrame:
    df = df.copy()

    df = df.sort_values(
        ["pool_address", "timestamp"]
        if group_col and group_col in df.columns
        else ["timestamp"]
    )

    if group_col and group_col in df.columns:
        grouped = df.groupby(group_col, sort=False)["close"]

        for window in windows:
            previous_close = grouped.shift(window)

            df[f"return_{window}m_log"] = np.log(
                df["close"] / previous_close
            )
    else:
        for window in windows:
            df[f"return_{window}m_log"] = np.log(
                df["close"] / df["close"].shift(window)
            )

    return df.reset_index(drop=True)
