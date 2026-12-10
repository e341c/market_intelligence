
import numpy as np
import pandas as pd


def add_volatility_features(
    df: pd.DataFrame,
    windows: tuple[int, ...] = (5, 15, 30, 60),
    atr_period: int = 14,
    group_col: str | None = "pool_address",
) -> pd.DataFrame:
    df = df.copy()

    sort_columns = (
        [group_col, "timestamp"]
        if group_col and group_col in df.columns
        else ["timestamp"]
    )

    df = df.sort_values(sort_columns).reset_index(drop=True)

    if group_col and group_col in df.columns:
        groups = df.groupby(group_col, sort=False)
    else:
        groups = None

    # 1. Log returns
    if groups is not None:
        df["log_return_1m"] = groups["close"].transform(
            lambda s: np.log(s / s.shift(1))
        )
    else:
        df["log_return_1m"] = np.log(
            df["close"] / df["close"].shift(1)
        )

    # 2. Rolling volatility
    for window in windows:
        if groups is not None:
            df[f"volatility_{window}m"] = (
                df.groupby(group_col, sort=False)["log_return_1m"]
                .transform(
                    lambda s: s.rolling(
                        window=window,
                        min_periods=window,
                    ).std()
                )
            )
        else:
            df[f"volatility_{window}m"] = (
                df["log_return_1m"].rolling(
                    window=window,
                    min_periods=window,
                ).std()
            )

    # 3. Previous close
    if groups is not None:
        prev_close = groups["close"].shift(1)
    else:
        prev_close = df["close"].shift(1)

    # 4. True Range
    tr_components = pd.concat(
        [
            df["high"] - df["low"],
            (df["high"] - prev_close).abs(),
            (df["low"] - prev_close).abs(),
        ],
        axis=1,
    )

    true_range = tr_components.max(axis=1)

    # 5. ATR
    if groups is not None:
        df["atr_14"] = (
            true_range.groupby(df[group_col], sort=False)
            .transform(
                lambda s: s.rolling(
                    window=atr_period,
                    min_periods=atr_period,
                ).mean()
            )
        )
    else:
        df["atr_14"] = true_range.rolling(
            window=atr_period,
            min_periods=atr_period,
        ).mean()

    # 6. NATR
    df["natr_14"] = df["atr_14"] / df["close"] * 100

    # 7. High-Low volatility
    squared_range = np.log(
        df["high"] / df["low"]
    ) ** 2

    df["high_low_volatility"] = np.sqrt(squared_range)

    # 8. Parkinson volatility
    for window in windows:
        if groups is not None:
            rolling_sum = (
                squared_range.groupby(df[group_col], sort=False) # type: ignore
                .transform(
                    lambda s: s.rolling(
                        window=window,
                        min_periods=window,
                    ).sum()
                )
            )
        else:
            rolling_sum = squared_range.rolling( # type: ignore
                window=window,
                min_periods=window,
            ).sum()

        df[f"parkinson_volatility_{window}m"] = np.sqrt(
            rolling_sum / (4 * window * np.log(2))
        )

    return df.reset_index(drop=True)
