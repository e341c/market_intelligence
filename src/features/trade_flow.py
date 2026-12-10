import numpy as np


def add_flow_features(
        df,
        windows: tuple[int, ...] = (5, 15, 30, 60)):
    df = df.copy()

    df["volume_delta"] = (
        df["buy_volume"] - df["sell_volume"]
    )

    total = (
        df["buy_volume"] + df["sell_volume"]
    )

    df["tfi"] = (
        df["volume_delta"] /
        total.replace(0, np.nan)
    )

    for window in windows:
        buy = df["buy_volume"].rolling(window).sum()
        sell = df["sell_volume"].rolling(window).sum()

        total = buy + sell

        df[f"tfi_{window}m"] = (
            (buy - sell) / total.replace(0, np.nan)
        )

    return df