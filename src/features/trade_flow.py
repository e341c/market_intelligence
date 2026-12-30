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
    

    # Минуты с ненулевым объёмом сделок; NaN сохраняется для дыр
    active = (total > 0).astype(float).where(total.notna())

    for window in windows:
        # Суммы покупок и продаж за окно
        rolling_buy = buy.rolling(window).sum()
        rolling_sell = sell.rolling(window).sum()
        # tfi = (buy - sell) / (buy + sell)
        tfi = (rolling_buy - rolling_sell) / (rolling_buy + rolling_sell)
        # Окно без единой сделки: нейтральное значение 0
        df[f"tfi_{window}m"] = tfi.mask(active.rolling(window).sum() == 0, 0.0)

    return df

