import numpy as np


def add_flow_features(
    df,
    windows: tuple[int, ...] = (5, 15, 30, 60),
    eps: float = 1e-8,
):
    df = df.copy()

    buy = df["buy_volume"].clip(lower=0)
    sell = df["sell_volume"].clip(lower=0)

    # Log-scaled absolute volumes
    df["buy_volume"] = np.log1p(buy)
    df["sell_volume"] = np.log1p(sell)

    # Relative trade flow
    total = buy + sell
    delta = buy - sell

    df["volume_delta"] = np.arcsinh(delta)

    df["tfi"] = (
        delta / total.replace(0, np.nan)
    )

    # Relative buy/sell proportions
    df["buy_volume_ratio"] = buy / (total + eps)
    df["sell_volume_ratio"] = sell / (total + eps)
    
    df["trade_count"] = np.log1p(
        df["trade_count"].clip(lower=0)
    )

    df["avg_trade_size"] = np.log1p(
        df["avg_trade_size"].clip(lower=0)
    )

    df["max_trade_size"] = np.log1p(
        df["max_trade_size"].clip(lower=0)
    )

    # Rolling trade flow
    for window in windows:
        rolling_buy = buy.rolling(window).sum()
        rolling_sell = sell.rolling(window).sum()

        rolling_total = rolling_buy + rolling_sell

        df[f"tfi_{window}m"] = (
            (rolling_buy - rolling_sell)
            / rolling_total.replace(0, np.nan)
        )

    return df


# def add_flow_features(
#         df,
#         windows: tuple[int, ...] = (5, 15, 30, 60)):
#     df = df.copy()

#     df["volume_delta"] = (
#         df["buy_volume"] - df["sell_volume"]
#     )

#     total = (
#         df["buy_volume"] + df["sell_volume"]
#     )

#     df["tfi"] = (
#         df["volume_delta"] /
#         total.replace(0, np.nan)
#     )

#     for window in windows:
#         buy = df["buy_volume"].rolling(window).sum()
#         sell = df["sell_volume"].rolling(window).sum()

#         total = buy + sell

#         df[f"tfi_{window}m"] = (
#             (buy - sell) / total.replace(0, np.nan)
#         )

#     return df
