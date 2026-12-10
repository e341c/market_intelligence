import re
from datetime import datetime

# Visualization
import altair  # Interactive plotting library
import matplotlib.pyplot as plt
import numpy as np
import pandas as pd


def sharpe_annualization_factor(interval: str,
                                trading_days_per_year: int = 365,
                                trading_hours_per_day: float = 24) -> float:
    """
    Compute annualization factor (sqrt of periods per year) given a return interval.
    
    interval : str
        Frequency string like '1d', '1h', '30m', '15s'.
    trading_days_per_year : int
        Number of trading days in a year (default 252).
    trading_hours_per_day : float
        Number of trading hours in a trading day (default 6.5).
        
    Returns
    -------
    float : annualization factor
    """
    match = re.match(r"(\d+)([dhms])", interval.lower())
    if not match:
        raise ValueError("Interval must be like '1d', '2h', '15m', '30s'")
    
    value, unit = int(match.group(1)), match.group(2)
    
    # periods per year
    if unit == 'd':
        periods = trading_days_per_year / value
    elif unit == 'h':
        periods = trading_days_per_year * (trading_hours_per_day / value)
    elif unit == 'm':
        periods = trading_days_per_year * (trading_hours_per_day * 60 / value)
    elif unit == 's':
        periods = trading_days_per_year * (trading_hours_per_day * 3600 / value)
    else:
        raise ValueError(f"Unsupported unit: {unit}")
    
    return np.sqrt(periods)


def plot_dyn_timeseries(ts: pd.DataFrame, sym: str, col: str, time_interval: str ):
    return altair.Chart(ts).mark_line(tooltip=True).encode(
        x="timestamp",
        y=col
    ).properties(
        width=800,
        height=400,
        title=f"{sym} {time_interval} {col}"
    ).configure_scale(zero=False).add_selection(
        altair.selection_interval(bind='scales', encodings=['x']),  # Only zoom x-axis
        altair.selection_interval(bind='scales', encodings=['y'])   # Only zoom y-axis
    )    


def to_utc(values):
    """
    Привести время к UTC.

    Поддерживает:
    - datetime / pd.Timestamp
    - ISO-строки
    - pd.Series
    - pd.DatetimeIndex
    - Unix timestamps: seconds / milliseconds / microseconds / nanoseconds

    Naive datetime интерпретируется как UTC.

    Возвращаемый тип:
    - scalar -> pd.Timestamp
    - Series -> datetime64[ns, UTC] Series
    - DatetimeIndex -> DatetimeIndex с UTC
    """

    def detect_unit(values: pd.Series) -> str:
        numeric = pd.to_numeric(values, errors="coerce").dropna()

        if numeric.empty:
            raise ValueError("Cannot detect Unix timestamp unit")

        magnitude = numeric.abs().median()

        if magnitude < 1e11:
            return "s"
        elif magnitude < 1e14:
            return "ms"
        elif magnitude < 1e17:
            return "us"
        else:
            return "ns"

    # --- Scalar ---
    if isinstance(values, (datetime, pd.Timestamp)):
        return pd.Timestamp(values).tz_localize(None).tz_localize("UTC") \
            if pd.Timestamp(values).tzinfo is None \
            else pd.Timestamp(values).tz_convert("UTC")

    if isinstance(values, str):
        return pd.to_datetime(values, utc=True, errors="raise")

    if np.isscalar(values):
        if isinstance(values, (int, float, np.integer, np.floating)):
            numeric = pd.Series([values])
            unit = detect_unit(numeric)
            return pd.to_datetime(values, unit=unit, utc=True)

        return pd.to_datetime(values, utc=True, errors="raise")

    # --- DatetimeIndex ---
    if isinstance(values, pd.DatetimeIndex):
        return pd.to_datetime(values, utc=True)

    # --- Series ---
    is_series = isinstance(values, pd.Series)
    series = values if is_series else pd.Series(values)

    if pd.api.types.is_datetime64_any_dtype(series.dtype):
        result = pd.to_datetime(series, utc=True, errors="coerce")

    else:
        numeric = pd.to_numeric(series, errors="coerce")

        if numeric.notna().mean() > 0.9:
            unit = detect_unit(numeric)

            result = pd.to_datetime(
                numeric,
                unit=unit,
                utc=True,
                errors="coerce",
            )
        else:
            result = pd.to_datetime(
                series,
                utc=True,
                errors="coerce",
            )

    if is_series:
        result.index = series.index
        result.name = series.name
        return result

    return pd.DatetimeIndex(result)



def to_unix_seconds(values) -> pd.Series:
    """
    Преобразовать datetime Series или DatetimeIndex
    в Unix timestamp (целые секунды).
    """
    if isinstance(values, pd.Series):
        timestamps = pd.to_datetime(values, utc=True)
        return timestamps.astype("int64") // 10**9

    timestamps = pd.DatetimeIndex(
        pd.to_datetime(values, utc=True)
    )

    return pd.Series(
        timestamps.astype("int64") // 10**9,
        index=getattr(values, "index", None),
    )


def plot_column(df: pd.DataFrame, col_name: str, figsize=(15, 6),
                title=None, xlabel='Index', ylabel=None):
    """
    Рисует линейный график одного столбца pandas DataFrame через matplotlib.

    df       - pandas DataFrame с данными
    col_name - имя столбца, который нужно отобразить
    figsize  - размер фигуры (ширина, высота) в дюймах
    title    - заголовок графика (по умолчанию имя столбца)
    xlabel   - подпись оси X
    ylabel   - подпись оси Y (по умолчанию имя столбца)
    """
    # Если заголовок не задан, используем имя столбца
    if title is None:
        title = col_name
    # Если подпись оси Y не задана, тоже используем имя столбца
    if ylabel is None:
        ylabel = col_name

    # Создаём фигуру и оси заданного размера
    fig, ax = plt.subplots(figsize=figsize)

    # Линия значений столбца; по оси X идёт индекс DataFrame
    ax.plot(df.index, df[col_name])

    # Оформление: заголовок, подписи осей, сетка
    ax.set_title(title)
    ax.set_xlabel(xlabel)
    ax.set_ylabel(ylabel)
    ax.grid(True, alpha=0.3)

    # Подгоняем отступы, чтобы подписи не обрезались
    fig.tight_layout()
    return fig, ax