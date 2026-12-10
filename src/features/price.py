
import numpy as np
import pandas as pd


def add_price_features(
    df: pd.DataFrame,
    group_col: str | None = "pool_address",
) -> pd.DataFrame:
    df = df.copy()

    df = df.sort_values(
        ["pool_address", "timestamp"]
        if group_col and group_col in df.columns
        else ["timestamp"]
    )

    if group_col and group_col in df.columns:
        grouped = df.groupby(group_col, sort=False)["close"]

        for window in (1, 5, 15):
            previous_close = grouped.shift(window)

            df[f"return_{window}m_log"] = np.log(
                df["close"] / previous_close
            )
    else:
        for window in (1, 5, 15):
            df[f"return_{window}m_log"] = np.log(
                df["close"] / df["close"].shift(window)
            )

    return df.reset_index(drop=True)
