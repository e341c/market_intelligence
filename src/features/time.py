import numpy as np


def add_time_features(df):
    df = df.copy()

    hour = df["timestamp"].dt.hour
    day = df["timestamp"].dt.dayofweek

    df["hour_sin"] = np.sin(2 * np.pi * hour / 24)
    df["hour_cos"] = np.cos(2 * np.pi * hour / 24)

    df["day_sin"] = np.sin(2 * np.pi * day / 7)
    df["day_cos"] = np.cos(2 * np.pi * day / 7)

    df["is_weekend"] = (day >= 5).astype(int)

    return df