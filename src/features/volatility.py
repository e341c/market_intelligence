import numpy as np
import pandas as pd

from src.features.windows import WINDOWS

# Имя колонки с логарифмической доходностью за 1 минуту (считается в add_price_features)
RETURN_COL = "return_5m_log"
ATR_PERIODS = (5, 10, 15, 30, 60)

def add_volatility_features(
    df: pd.DataFrame,
    windows: tuple[int, ...] = WINDOWS,
    atr_periods: tuple[int, ...] = ATR_PERIODS,
    group_col: str | None = "pool_address",
) -> pd.DataFrame:
    """Добавляет volatility_Xm, atr_14, natr_14, high_low_volatility, parkinson_volatility_Xm.
    Требует, чтобы return_1m_log уже был посчитан в add_price_features."""
    df = df.copy()

    # Защита: без готовой доходности функция не может работать
    if RETURN_COL not in df.columns:
        raise ValueError(f"{RETURN_COL} не найден: сначала вызовите add_price_features")

    # Есть ли группировка по пулам (расчёты нужно изолировать внутри каждого пула)
    use_groups = bool(group_col and group_col in df.columns)

    # Сортировка та же, что в add_price_features, поэтому строки совпадают с уже посчитанной доходностью
    sort_columns = [group_col, "timestamp"] if use_groups else ["timestamp"]
    df = df.sort_values(sort_columns).reset_index(drop=True)

    # Ключ группировки: колонка пула или None (одна группа на весь датафрейм)
    key = df[group_col] if use_groups else pd.Series(0, index=df.index)

    # 1. Rolling volatility = std готовых 1-минутных лог-доходностей за window строк
    for window in windows:
        df[f"volatility_{window}m"] = (
            df.groupby(key, sort=False)[RETURN_COL]
            .transform(lambda s: s.rolling(window=window, min_periods=window).std())
        )

    # 2. Предыдущая цена закрытия внутри пула (для True Range)
    prev_close = df.groupby(key, sort=False)["close"].shift(1)

    # 3. True Range = max(high - low, |high - prev_close|, |low - prev_close|)
    true_range = pd.concat(
        [
            df["high"] - df["low"],
            (df["high"] - prev_close).abs(),
            (df["low"] - prev_close).abs(),
        ],
        axis=1,
    ).max(axis=1)
    
    for atr_period in atr_periods:
        # 4. ATR = скользящее среднее True Range за atr_period строк (в единицах цены)
        df[f"atr_{atr_period}"] = true_range.groupby(key, sort=False).transform(
            lambda s: s.rolling(window=atr_period, min_periods=atr_period).mean()
        )

        # 5. NATR = log(ATR / close)
        df[f"natr_{atr_period}"] = np.log1p(df[f"atr_{atr_period}"] / df["close"])



    # 6. High-Low volatility = sqrt(log(high / low)^2) = |log(high / low)|
    squared_range = np.log(df["high"] / df["low"]) ** 2
    df["high_low_volatility"] = np.sqrt(squared_range)

    # 7. Parkinson volatility = sqrt( sum(log(H/L)^2) / (4 * window * ln 2) )
    for window in windows:
        # Скользящая сумма квадратов лог-диапазона внутри пула
        rolling_sum = squared_range.groupby(key, sort=False).transform( # type: ignore
            lambda s: s.rolling(window=window, min_periods=window).sum()
        )
        df[f"parkinson_volatility_{window}m"] = np.sqrt(
            rolling_sum / (4 * window * np.log(2))
        )

    return df.reset_index(drop=True)