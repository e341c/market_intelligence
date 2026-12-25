import numpy as np

from src.features.windows import WINDOWS


def add_flow_features(
    df,
    windows: tuple[int, ...] = WINDOWS,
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

    # Handle dead bars later
    df["is_dead_bar"] = (total == 0).astype("int8")
    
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

