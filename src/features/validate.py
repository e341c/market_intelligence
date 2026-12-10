from __future__ import annotations

from itertools import combinations
from typing import Any

import numpy as np
import pandas as pd

from src.utils import to_utc

TARGET_PREFIXES = ("target_",)

REQUIRED_COLUMNS = [
    "timestamp",
    "open",
    "high",
    "low",
    "close",
    "volume",
]


# def validate_feature_dataset(df: pd.DataFrame) -> dict:
#     report = {}

#     # 1. Dataset dimensions
#     report["shape"] = {
#         "rows": len(df),
#         "columns": len(df.columns),
#     }

#     # 2. Data types
#     report["dtypes"] = df.dtypes.astype(str).to_dict()

#     # 3. Missing values
#     null_counts = df.isna().sum()

#     report["nulls"] = {
#         "total": int(null_counts.sum()),
#         "columns": {
#             col: int(count)
#             for col, count in null_counts.items()
#             if count > 0
#         },
#     }

#     # Separate features and targets
#     target_cols = [
#         col for col in df.columns
#         if col.startswith(TARGET_PREFIXES)
#     ]

#     feature_cols = [
#         col for col in df.columns
#         if col not in target_cols
#     ]

#     report["feature_nulls"] = int(
#         df[feature_cols].isna().sum().sum()
#     )

#     report["target_nulls"] = int(
#         df[target_cols].isna().sum().sum()
#     )

#     # 4. Fully empty rows
#     report["empty_rows"] = int(df.isna().all(axis=1).sum())

#     # 5. Duplicate rows
#     report["duplicate_rows"] = int(df.duplicated().sum())

#     # 6. Timestamp validation
#     if "timestamp" in df.columns:
#         timestamps = pd.to_datetime(
#             df["timestamp"],
#             utc=True,
#             errors="coerce",
#         )

#         valid_ts = timestamps.dropna()

#         report["timestamp"] = {
#             "invalid": int(timestamps.isna().sum()),
#             "min": str(valid_ts.min()) if len(valid_ts) else None,
#             "max": str(valid_ts.max()) if len(valid_ts) else None,
#             "sorted": bool(timestamps.is_monotonic_increasing),
#             "duplicate": int(timestamps.duplicated().sum()),
#         }

#         # Missing 1-minute intervals
#         unique_ts = valid_ts.drop_duplicates().sort_values()

#         if len(unique_ts) > 1:
#             diffs = unique_ts.diff().dropna()

#             report["timestamp"]["gap_count"] = int(
#                 (diffs > pd.Timedelta(minutes=1)).sum()
#             )

#             report["timestamp"]["missing_minutes"] = int(
#                 (diffs / pd.Timedelta(minutes=1) - 1)
#                 .clip(lower=0)
#                 .sum()
#             )
#         else:
#             report["timestamp"]["gap_count"] = 0
#             report["timestamp"]["missing_minutes"] = 0

#     # 7. Infinite values
#     numeric_df = df.select_dtypes(include="number")

#     inf_counts = np.isinf(numeric_df).sum()

#     report["infinite_values"] = {
#         col: int(count)
#         for col, count in inf_counts.items()
#         if count > 0
#     }

#     # 8. OHLCV validation
#     ohlcv_errors = {}

#     for col in ["open", "high", "low", "close"]:
#         if col in df.columns:
#             ohlcv_errors[f"{col}_non_positive"] = int(
#                 (df[col] <= 0).sum()
#             )

#     if all(c in df.columns for c in ["high", "low"]):
#         ohlcv_errors["high_below_low"] = int(
#             (df["high"] < df["low"]).sum()
#         )

#     if all(c in df.columns for c in ["high", "open", "close"]):
#         ohlcv_errors["high_below_open_or_close"] = int(
#             (
#                 (df["high"] < df["open"])
#                 | (df["high"] < df["close"])
#             ).sum()
#         )

#     if all(c in df.columns for c in ["low", "open", "close"]):
#         ohlcv_errors["low_above_open_or_close"] = int(
#             (
#                 (df["low"] > df["open"])
#                 | (df["low"] > df["close"])
#             ).sum()
#         )

#     if "volume" in df.columns:
#         ohlcv_errors["negative_volume"] = int(
#             (df["volume"] < 0).sum()
#         )

#     report["ohlcv_errors"] = ohlcv_errors

#     # 9. Required columns
#     report["missing_required_columns"] = [
#         col for col in REQUIRED_COLUMNS
#         if col not in df.columns
#     ]

#     return report


def print_validation_report(report: dict):
    print("\n========== DATASET VALIDATION ==========\n")

    print(f"Rows:    {report['shape']['rows']:,}")
    print(f"Columns: {report['shape']['columns']}")

    print("\n--- NULL VALUES ---")
    print(f"Total: {report['nulls']['total']:,}")
    print(f"Feature nulls: {report['feature_nulls']:,}")
    print(f"Target nulls:  {report['target_nulls']:,}")

    for col, count in report["nulls"]["columns"].items():
        print(f"  {col}: {count:,}")

    print("\n--- DATA QUALITY ---")
    print(f"Empty rows: {report['empty_rows']:,}")
    print(f"Duplicate rows: {report['duplicate_rows']:,}")

    print("\n--- TIMESTAMP ---")
    for key, value in report.get("timestamp", {}).items():
        print(f"{key}: {value}")

    print("\n--- INFINITE VALUES ---")
    print(report["infinite_values"] or "None")

    print("\n--- OHLCV ERRORS ---")
    for key, value in report["ohlcv_errors"].items():
        print(f"{key}: {value}")

    print("\n--- REQUIRED COLUMNS ---")
    print(
        report["missing_required_columns"]
        or "All required columns present"
    )

    print("\n========================================\n")


def check_timestamp_gaps(
    df: pd.DataFrame,
    interval: str = "1min",
) -> dict:
    timestamps = pd.to_datetime(
        df["timestamp"],
        utc=True,
        errors="coerce",
    ).dropna()

    # timestamps = timestamps.sort_values().reset_index(drop=True)
    
    timestamps = (
		normalize_timestamp(df["timestamp"])
		.dropna()
		.drop_duplicates()
		.sort_values()
		.reset_index(drop=True)
	)

    duplicates = int(timestamps.duplicated().sum())

    unique_ts = (
        timestamps
        .drop_duplicates()
        .reset_index(drop=True)
    )

    if unique_ts.empty:
        return {
            "rows": len(df),
            "unique_timestamps": 0,
            "duplicate_timestamps": duplicates,
            "missing_minutes": 0,
            "gaps": [],
        }

    expected = pd.date_range(
        start=unique_ts.iloc[0],
        end=unique_ts.iloc[-1],
        freq=interval,
    )

    missing = expected.difference(
        pd.DatetimeIndex(unique_ts)
    )

    diffs = unique_ts.diff()
    gap_positions = diffs[
        diffs > pd.Timedelta(interval)
    ]

    gaps = []

    for idx, delta in gap_positions.items():
        gaps.append({
            "after": str(unique_ts.iloc[idx - 1]), # type: ignore
            "before": str(unique_ts.iloc[idx]), # type: ignore
            "missing_minutes": int(
                delta / pd.Timedelta(interval)
            ) - 1,
        })

    # Check whether timestamps align to the expected interval.
    interval_delta = pd.Timedelta(interval)

    misaligned = int(
        (
            (unique_ts - unique_ts.iloc[0])
            % interval_delta # type: ignore
            != pd.Timedelta(0)
        ).sum()
    )

    return {
        "rows": len(df),
        "unique_timestamps": len(unique_ts),
        "duplicate_timestamps": duplicates,
        "expected_minutes": len(expected),
        "missing_minutes": len(missing),
        "misaligned_timestamps": misaligned,
        "first_timestamp": str(unique_ts.iloc[0]),
        "last_timestamp": str(unique_ts.iloc[-1]),
        "gaps": gaps,
        "missing_timestamps_sample": [
            str(ts) for ts in missing[:20]
        ],
    }

def normalize_timestamp(series):
    values = pd.to_numeric(series, errors="coerce")

    median_value = values.dropna().median()

    if median_value > 1e17:
        unit = "ns"
    elif median_value > 1e14:
        unit = "us"
    elif median_value > 1e11:
        unit = "ms"
    else:
        unit = "s"

    return pd.to_datetime(values, unit=unit, utc=True)

def print_gap_report(report: dict):
    print("\n========== TIMESTAMP GAP REPORT ==========\n")

    for key, value in report.items():
        if key == "gaps":
            continue

        print(f"{key}: {value}")

    if report["gaps"]:
        print("\n--- GAPS ---")

        for gap in report["gaps"][:20]:
            print(
                f"{gap['after']} -> {gap['before']} "
                f"| missing: {gap['missing_minutes']} min"
            )

    print("\n==========================================\n")


def clean_feature_dataset(
    df: pd.DataFrame,
) -> tuple[pd.DataFrame, dict]:
    df = df.copy()

    original_rows = len(df)

    # Parse timestamps
    df["timestamp"] = pd.to_datetime(
        df["timestamp"],
        utc=True,
        errors="coerce",
    )

    # Replace infinite values with NaN
    numeric_cols = df.select_dtypes(include="number").columns

    df[numeric_cols] = df[numeric_cols].replace(
        [np.inf, -np.inf],
        np.nan,
    )

    # Exclude timestamp from null filtering.
    # Targets are included: incomplete target rows must not enter training.
    columns_to_check = [
        col for col in df.columns
        if col != "timestamp"
    ]

    # Remove rows containing any missing values
    df = df.dropna(subset=columns_to_check)

    # Remove invalid timestamps
    df = df.dropna(subset=["timestamp"])

    # Sort chronologically
    df = df.sort_values("timestamp").reset_index(drop=True)

    report = {
        "original_rows": original_rows,
        "cleaned_rows": len(df),
        "removed_rows": original_rows - len(df),
        "removed_percentage": round(
            (original_rows - len(df)) / original_rows * 100,
            4,
        ) if original_rows else 0,
        "remaining_nulls": int(df.isna().sum().sum()),
    }

    return df, report


def analyze_gap_distribution(df):
    timestamps = (
        pd.to_datetime(df["timestamp"], utc=True)
        .dropna()
        .drop_duplicates()
        .sort_values()
        .reset_index(drop=True)
    )

    diffs = timestamps.diff()

    gaps = diffs[diffs > pd.Timedelta("1min")]

    missing_counts = (
        gaps / pd.Timedelta("1min") - 1
    ).astype(int)

    print("Total gaps:", len(gaps))
    print("Total missing minutes:", missing_counts.sum())

    print("\nGap length distribution:")
    print(missing_counts.value_counts().sort_index().head(20))

    print("\nLargest gaps:")
    print(missing_counts.nlargest(20))

    return missing_counts


def export_missing_intervals(
    df: pd.DataFrame,
    output_path: str,
) -> pd.DataFrame:

    timestamps = (
        pd.to_datetime(df["timestamp"], utc=True)
        .dropna()
        .drop_duplicates()
        .sort_values()
        .reset_index(drop=True)
    )

    diffs = timestamps.diff()
    gap_indices = diffs[
        diffs > pd.Timedelta("1min")
    ].index

    intervals = []

    for idx in gap_indices:
        previous_ts = timestamps.iloc[idx - 1]
        next_ts = timestamps.iloc[idx]

        missing_start = previous_ts + pd.Timedelta("1min")
        missing_end = next_ts - pd.Timedelta("1min")

        intervals.append({
            "start": missing_start,
            "end": missing_end,
            "missing_minutes": int(
                (missing_end - missing_start)
                / pd.Timedelta("1min")
            ) + 1,
        })

    result = pd.DataFrame(intervals)

    result.to_csv(output_path, index=False)

    print(f"Missing intervals: {len(result)}")
    print(f"Missing minutes: {result['missing_minutes'].sum()}")
    print(f"Saved to: {output_path}")

    return result

import numpy as np
import pandas as pd

# Колонка со временем сделки в CSV trades (GeckoTerminal: block_timestamp)
TRADE_TS_COLUMN = "block_timestamp"

# Колонка с объёмом сделки в USD (нужна только для суммарного объёма в интервале)
TRADE_VOLUME_COLUMN = "volume_in_usd"

# Длина одной свечи: минутный таймфрейм
ONE_MINUTE = pd.Timedelta(minutes=1)


def check_trades_in_missing_intervals(
    trades_csv: str,
    missing_intervals_csv: str,
    ts_column: str = TRADE_TS_COLUMN,
    volume_column: str = TRADE_VOLUME_COLUMN,
) -> tuple[pd.DataFrame, dict]:
    """Для каждого интервала пропущенных минут посчитать сделки внутри него.

    Если сделки в «пустых» минутах есть, то проблема не в отсутствии торгов,
    а в источнике OHLCV (или в его загрузке).
    """

    # --- Загрузка сделок: читаем только нужные колонки, чтобы не держать весь файл ---
    wanted = {ts_column, volume_column}
    trades = pd.read_csv(trades_csv, usecols=lambda c: c in wanted)

    # Время сделки -> datetime64, строки с битым временем отбрасываем
    trades["ts"] = to_utc(trades[ts_column])
    trades = trades.dropna(subset=["ts"]).sort_values("ts").reset_index(drop=True)

    # Объём может отсутствовать в файле; тогда суммарный объём будет нулевым
    if volume_column in trades.columns:
        volumes = pd.to_numeric(trades[volume_column], errors="coerce").fillna(0.0)
    else:
        volumes = pd.Series(0.0, index=trades.index)

    # Массив времён сделок (отсортирован): нужен для бинарного поиска
    trade_times = trades["ts"].to_numpy(dtype="datetime64[ns]")

    # Префиксные суммы объёма: сумма на отрезке [l, r) = cum[r] - cum[l]
    cum_volume = np.concatenate([[0.0], np.cumsum(volumes.to_numpy())])

    # --- Загрузка интервалов пропусков ---
    gaps = pd.read_csv(missing_intervals_csv)

    # start и end включительно: это первая и последняя пропущенная минута
    gap_start = to_utc(gaps["start"])
    # Свеча end покрывает [end, end + 1 мин), поэтому правая граница = end + 1 мин
    gap_end_exclusive = to_utc(gaps["end"]) + ONE_MINUTE

    left_bounds = gap_start.to_numpy(dtype="datetime64[ns]")
    right_bounds = gap_end_exclusive.to_numpy(dtype="datetime64[ns]")

    # --- Подсчёт сделок в каждом интервале ---
    # Индекс первой сделки с ts >= start
    left_idx = np.searchsorted(trade_times, left_bounds, side="left")
    # Индекс первой сделки с ts >= end + 1 мин (правая граница исключена)
    right_idx = np.searchsorted(trade_times, right_bounds, side="left")

    # Число сделок в интервале = разность индексов
    gaps["trades"] = right_idx - left_idx
    # Объём в интервале через префиксные суммы
    gaps["volume_usd"] = cum_volume[right_idx] - cum_volume[left_idx]

    # --- Покрытие: интервал проверяем только внутри периода, за который есть trades ---
    trades_first = trade_times[0]
    trades_last = trade_times[-1]
    gaps["covered"] = (left_bounds >= trades_first) & (right_bounds <= trades_last)

    # Интервалы с найденными сделками: это и есть «проблема в другом»
    suspicious = gaps[gaps["covered"] & (gaps["trades"] > 0)]

    covered = gaps[gaps["covered"]]
    summary = {
        "trades_total": len(trades),
        "trades_first": str(trades_first),
        "trades_last": str(trades_last),
        "intervals_total": len(gaps),
        "intervals_covered": int(len(covered)),
        "intervals_outside_trades_range": int((~gaps["covered"]).sum()),
        "intervals_with_trades": int(len(suspicious)),
        "trades_inside_gaps": int(suspicious["trades"].sum()),
        "volume_usd_inside_gaps": float(suspicious["volume_usd"].sum()),
        # Доля проверенных интервалов, где сделок нет (ожидаем ~100%, если пропусков торгов)
        "share_confirmed_empty": (
            float((covered["trades"] == 0).mean()) if len(covered) else float("nan")
        ),
    }

    return gaps, summary


def print_trades_gap_report(gaps: pd.DataFrame, summary: dict) -> None:
    """Напечатать сводку и первые интервалы, где сделки всё же нашлись."""

    print("\n===== TRADES vs MISSING INTERVALS =====\n")
    for key, value in summary.items():
        print(f"{key}: {value}")

    suspicious = gaps[gaps["covered"] & (gaps["trades"] > 0)]
    if suspicious.empty:
        print("\nВ проверенных интервалах сделок нет: пропуски = минуты без торгов.")
    else:
        print("\n--- Интервалы, где сделки есть (проблема не в отсутствии торгов) ---")
        print(suspicious.head(20).to_string(index=False))

    print("\n=======================================\n")


# ======================================= Second part of file


METADATA_COLUMNS = {
    "timestamp",
    "datetime",
    "source",
    "pool_address",
    "pool",
    "symbol",
    "token_address",
}

TARGET_PREFIXES = (
    "target_",
)

SUSPICIOUS_FEATURE_TOKENS = (
    "future",
    "forward",
    "target",
    "label",
    "next_",
    "lead_",
    "ahead",
)


def validate_feature_dataset(
    df: pd.DataFrame,
    *,
    timestamp_col: str = "timestamp",
    feature_columns: list[str] | None = None,
    target_prefixes: tuple[str, ...] = TARGET_PREFIXES,
    correlation_threshold: float = 0.98,
    missing_warning_threshold: float = 0.01,
    missing_error_threshold: float = 0.20,
    near_constant_threshold: float = 0.001,
    iqr_multiplier: float = 3.0,
    mad_threshold: float = 8.0,
    expected_frequency: str | None = "1min",
) -> dict[str, Any]:

    report: dict[str, Any] = {}

    # --------------------------------------------------
    # 1. BASIC INFORMATION
    # --------------------------------------------------

    total_rows = len(df)
    total_columns = len(df.columns)

    report["summary"] = {
        "rows": total_rows,
        "columns": total_columns,
        "memory_mb": round(
            df.memory_usage(deep=True).sum() / 1024**2, 2
        ),
    }

    # --------------------------------------------------
    # 2. SCHEMA VALIDATION
    # --------------------------------------------------

    duplicated_columns = (
        df.columns[df.columns.duplicated()].tolist()
    )

    report["schema"] = {
        "duplicated_columns": duplicated_columns,
        "empty_column_names": [
            col for col in df.columns
            if not str(col).strip()
        ],
    }

    # --------------------------------------------------
    # 3. DETERMINE FEATURE COLUMNS
    # --------------------------------------------------

    target_columns = [
        col for col in df.columns
        if any(str(col).startswith(p) for p in target_prefixes)
    ]

    if feature_columns is None:
        feature_columns = [
            col for col in df.select_dtypes(
                include=[np.number]
            ).columns
            if col not in METADATA_COLUMNS
            and col not in target_columns
        ]

    missing_requested_columns = [
        col for col in feature_columns
        if col not in df.columns
    ]

    feature_columns = [
        col for col in feature_columns
        if col in df.columns
    ]

    non_numeric_features = [
        col for col in feature_columns
        if not pd.api.types.is_numeric_dtype(df[col])
    ]

    numeric_features = [
        col for col in feature_columns
        if pd.api.types.is_numeric_dtype(df[col])
    ]

    report["columns"] = {
        "features": feature_columns,
        "numeric_features": numeric_features,
        "target_columns": target_columns,
        "non_numeric_features": non_numeric_features,
        "missing_requested_columns": missing_requested_columns,
    }

    if not numeric_features:
        report["error"] = "No numeric features found."
        return report

    features = df[numeric_features]

    # --------------------------------------------------
    # 4. MISSING VALUES
    # --------------------------------------------------

    missing_count = features.isna().sum()

    missing_report = pd.DataFrame({
        "missing_count": missing_count,
        "missing_pct": (
            missing_count / max(total_rows, 1) * 100
        ),
    })

    missing_report["status"] = np.select(
        [
            missing_report["missing_pct"] >=
            missing_error_threshold * 100,

            missing_report["missing_pct"] >=
            missing_warning_threshold * 100,
        ],
        ["ERROR", "WARNING"],
        default="OK",
    )

    report["missing"] = missing_report.sort_values(
        "missing_pct", ascending=False
    )

    # --------------------------------------------------
    # 5. INFINITE VALUES
    # --------------------------------------------------

    infinite_count = pd.Series(
        {
            col: np.isinf(
                features[col].to_numpy(dtype=float, na_value=np.nan)
            ).sum()
            for col in numeric_features
        }
    )

    report["infinite"] = pd.DataFrame({
        "infinite_count": infinite_count,
        "status": np.where(infinite_count > 0, "ERROR", "OK"), # type: ignore
    }).sort_values("infinite_count", ascending=False)

    # --------------------------------------------------
    # 6. STATISTICAL PROFILE
    # --------------------------------------------------

    profile = features.describe(
        percentiles=[
            0.001,
            0.01,
            0.05,
            0.25,
            0.50,
            0.75,
            0.95,
            0.99,
            0.999,
        ]
    ).T

    profile["skewness"] = features.skew()
    profile["kurtosis"] = features.kurtosis()
    profile["unique_count"] = features.nunique(dropna=True)

    report["statistics"] = profile

    # --------------------------------------------------
    # 7. CONSTANT / NEAR-CONSTANT FEATURES
    # --------------------------------------------------

    constant_features = []
    near_constant_features = []

    for col in numeric_features:
        series = features[col].replace(
            [np.inf, -np.inf], np.nan
        ).dropna()

        if len(series) == 0:
            continue

        unique_ratio = series.nunique() / len(series)

        if series.nunique() <= 1:
            constant_features.append(col)

        elif unique_ratio <= near_constant_threshold:
            near_constant_features.append({
                "feature": col,
                "unique_count": series.nunique(),
                "unique_ratio": unique_ratio,
            })

    report["constant_features"] = constant_features

    report["near_constant_features"] = pd.DataFrame(
        near_constant_features,
        columns=["feature", "unique_count", "unique_ratio"],
    )

    # --------------------------------------------------
    # 8. OUTLIER DETECTION
    # --------------------------------------------------

    outlier_rows = []

    for col in numeric_features:
        series = features[col].replace(
            [np.inf, -np.inf], np.nan
        ).dropna()

        if len(series) < 10:
            continue

        q1 = series.quantile(0.25)
        q3 = series.quantile(0.75)
        iqr = q3 - q1

        lower_bound = q1 - iqr_multiplier * iqr
        upper_bound = q3 + iqr_multiplier * iqr

        iqr_outliers = (
            (series < lower_bound) |
            (series > upper_bound)
        )

        median = series.median()
        mad = (series - median).abs().median()

        if mad > 0:
            robust_zscore = (
                0.6745 * (series - median) / mad
            )

            mad_outliers = robust_zscore.abs() > mad_threshold
            mad_outlier_count = int(mad_outliers.sum())
        else:
            mad_outlier_count = 0

        outlier_rows.append({
            "feature": col,
            "iqr_outliers": int(iqr_outliers.sum()),
            "iqr_outlier_pct": (
                iqr_outliers.mean() * 100
            ),
            "mad_outliers": mad_outlier_count,
            "lower_bound": lower_bound,
            "upper_bound": upper_bound,
            "min": series.min(),
            "max": series.max(),
        })

    report["outliers"] = pd.DataFrame(outlier_rows)

    # --------------------------------------------------
    # 9. DUPLICATED FEATURES
    # --------------------------------------------------

    duplicated_features = []

    for col_a, col_b in combinations(numeric_features, 2):
        if features[col_a].equals(features[col_b]):
            duplicated_features.append({
                "feature_1": col_a,
                "feature_2": col_b,
            })

    report["duplicated_features"] = pd.DataFrame(
        duplicated_features,
        columns=["feature_1", "feature_2"],
    )

    # --------------------------------------------------
    # 10. CORRELATION
    # --------------------------------------------------

    clean_features = features.replace(
        [np.inf, -np.inf], np.nan
    )

    correlation = clean_features.corr(
        method="pearson",
        min_periods=30,
    )

    high_correlations = []

    for col_a, col_b in combinations(numeric_features, 2):
        corr = correlation.loc[col_a, col_b]

        if pd.notna(corr) and abs(corr) >= correlation_threshold: # type: ignore
            high_correlations.append({
                "feature_1": col_a,
                "feature_2": col_b,
                "correlation": corr,
            })

    report["correlation_matrix"] = correlation

    report["high_correlations"] = pd.DataFrame(
        high_correlations,
        columns=["feature_1", "feature_2", "correlation"],
    )

    # --------------------------------------------------
    # 11. TEMPORAL VALIDATION
    # --------------------------------------------------

    temporal = {}

    if timestamp_col in df.columns:
        timestamps = pd.to_datetime(
            df[timestamp_col],
            utc=True,
            errors="coerce",
        )

        temporal["invalid_timestamps"] = int(
            timestamps.isna().sum()
        )

        temporal["sorted"] = bool(
            timestamps.is_monotonic_increasing
        )

        temporal["duplicate_timestamps"] = int(
            timestamps.duplicated().sum()
        )

        temporal["min_timestamp"] = timestamps.min()
        temporal["max_timestamp"] = timestamps.max()

        if expected_frequency and timestamps.notna().all():
            ordered = timestamps.sort_values().drop_duplicates()

            expected_delta = pd.Timedelta(
                expected_frequency
            )

            deltas = ordered.diff().dropna()

            temporal["unexpected_intervals"] = int(
                (deltas != expected_delta).sum()
            )

            temporal["missing_intervals"] = int(
                (deltas > expected_delta).sum()
            )

            temporal["duplicate_or_reversed_intervals"] = int(
                (deltas < expected_delta).sum()
            )

    report["temporal"] = temporal

    # --------------------------------------------------
    # 12. POTENTIAL TARGET LEAKAGE
    # --------------------------------------------------

    suspicious_features = []

    for col in numeric_features:
        name = col.lower()

        if any(token in name for token in SUSPICIOUS_FEATURE_TOKENS):
            suspicious_features.append({
                "feature": col,
                "reason": "Suspicious name; inspect for future information.",
            })

    report["potential_leakage"] = pd.DataFrame(
        suspicious_features,
        columns=["feature", "reason"],
    )

    # --------------------------------------------------
    # 13. DOMAIN-SPECIFIC CHECKS
    # --------------------------------------------------

    domain_issues = []

    def add_issue(feature, condition, message):
        if feature not in df.columns:
            return

        count = int(condition.sum())

        if count > 0:
            domain_issues.append({
                "feature": feature,
                "issue": message,
                "count": count,
            })

    # Volume must not be negative.
    if "volume" in df.columns:
        add_issue(
            "volume",
            df["volume"] < 0,
            "Negative volume",
        )

    # Volatility should not be negative.
    volatility_columns = [
        col for col in numeric_features
        if "volatility" in col.lower()
    ]

    for col in volatility_columns:
        add_issue(
            col,
            df[col] < 0,
            "Negative volatility",
        )

    # ATR should not be negative.
    for col in ("atr_14", "natr_14"):
        if col in df.columns:
            add_issue(
                col,
                df[col] < 0,
                "Negative ATR/NATR",
            )

    # Volume z-scores should be finite.
    for col in numeric_features:
        if "zscore" in col.lower():
            add_issue(
                col,
                ~np.isfinite(
                    pd.to_numeric(df[col], errors="coerce")
                ) & df[col].notna(),
                "Non-finite z-score",
            )

    # Trade volume must not be negative.
    for col in (
        "buy_volume",
        "sell_volume",
        "trade_count",
        "avg_trade_size",
        "max_trade_size",
    ):
        if col in df.columns:
            add_issue(
                col,
                df[col] < 0,
                "Negative trade metric",
            )

    report["domain_issues"] = pd.DataFrame(
        domain_issues,
        columns=["feature", "issue", "count"],
    )

    # --------------------------------------------------
    # 14. OVERALL SUMMARY
    # --------------------------------------------------

    report["summary"].update({
        "feature_count": len(numeric_features),
        "target_count": len(target_columns),
        "features_with_missing": int(
            (missing_count > 0).sum()
        ),
        "features_with_infinite": int(
            (infinite_count > 0).sum() # type: ignore
        ),
        "constant_features": len(constant_features),
        "near_constant_features": len(near_constant_features),
        "high_correlations": len(high_correlations),
        "duplicated_features": len(duplicated_features),
        "potential_leakage": len(suspicious_features),
        "domain_issues": len(domain_issues),
    })

    return report



def print_feature_report(report: dict[str, Any]) -> None:

    def section(title: str):
        print(f"\n{'=' * 20} {title} {'=' * 20}")

    def show_table(key: str, limit: int = 30):
        table = report.get(key)

        if isinstance(table, pd.DataFrame):
            if table.empty:
                print("No issues found.")
            else:
                print(table.head(limit).to_string())

        elif isinstance(table, list):
            if not table:
                print("No issues found.")
            else:
                print(table[:limit])

        elif isinstance(table, dict):
            print(pd.Series(table).to_string())

    section("DATASET SUMMARY")
    show_table("summary")

    section("SCHEMA")
    show_table("schema")

    section("FEATURE COLUMNS")
    show_table("columns")

    section("MISSING VALUES")
    show_table("missing")

    section("INFINITE VALUES")
    show_table("infinite")

    section("STATISTICAL PROFILE")
    show_table("statistics")

    section("CONSTANT FEATURES")
    show_table("constant_features")

    section("NEAR-CONSTANT FEATURES")
    show_table("near_constant_features")

    section("OUTLIERS")
    show_table("outliers")

    section("DUPLICATED FEATURES")
    show_table("duplicated_features")

    section("HIGH CORRELATIONS")
    show_table("high_correlations")

    section("TEMPORAL VALIDATION")
    show_table("temporal")

    section("POTENTIAL TARGET LEAKAGE")
    show_table("potential_leakage")

    section("DOMAIN-SPECIFIC ISSUES")
    show_table("domain_issues")

    print("\n" + "=" * 65)
    print("FEATURE VALIDATION COMPLETED")
    print("=" * 65)
