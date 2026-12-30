import numpy as np
import pandas as pd

from src.features.windows import WINDOWS


def add_volatility_features(
    df: pd.DataFrame,
    windows: tuple[int, ...] = WINDOWS,
    atr_periods: tuple[int, ...] = WINDOWS,
    group_col: str | None = "pool_address",
) -> pd.DataFrame:
    """Считает volatility, ATR, NATR, high-low и Parkinson volatility."""
    use_groups = bool(group_col and group_col in df.columns)
    # Сортируем внутри пула по времени
    df = df.sort_values([group_col, "timestamp"] if use_groups else ["timestamp"])
    df = df.reset_index(drop=True)
    # Ключ группировки: пул или одна общая группа
    key = df[group_col] if use_groups else pd.Series(0, index=df.index)

    def rolling(series, window, func):
        """Скользящая функция func (mean, std, sum) внутри каждого пула."""
        return series.groupby(key, sort=False).transform(
            lambda s: getattr(s.rolling(window, min_periods=window), func)()
        )

    # Предыдущая цена закрытия
    prev_close = df.groupby(key, sort=False)["close"].shift(1)
    # 1-минутная лог-доходность: ln(close_t / close_{t-1}), не зависит от windows
    df["return_1m_log"] = np.log(df["close"] / prev_close)

    # True Range = max(high-low, |high-prev_close|, |low-prev_close|)
    true_range = pd.concat(
        [df["high"] - df["low"],
         (df["high"] - prev_close).abs(),
         (df["low"] - prev_close).abs()],
        axis=1,
    ).max(axis=1)

    # Квадрат лог-диапазона свечи: ln(high/low)^2
    squared_range = np.log(df["high"] / df["low"]) ** 2
    # High-low volatility = |ln(high/low)|
    df["high_low_volatility"] = np.sqrt(squared_range)

    for window in windows:
        # Волатильность = std 1-минутных доходностей за окно
        df[f"volatility_{window}m"] = rolling(df["return_1m_log"], window, "std")
        # Parkinson = sqrt(сумма ln(H/L)^2 / (4 * N * ln 2))
        df[f"parkinson_volatility_{window}m"] = np.sqrt(
            rolling(squared_range, window, "sum").clip(lower=0)
            / (4 * window * np.log(2))
        )

    for period in atr_periods:
        # ATR = среднее True Range за period минут
        df[f"atr_{period}"] = rolling(true_range, period, "mean")
        # NATR = ln(1 + ATR / close)
        df[f"natr_{period}"] = np.log1p(df[f"atr_{period}"] / df["close"])

    return df