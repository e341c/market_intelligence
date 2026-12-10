import csv
from datetime import datetime
from pathlib import Path
from typing import Literal

import pandas as pd
from coingecko_sdk import AsyncCoingecko

from src.utils import to_unix_seconds, to_utc

headers = ["timestamp", "open", "high", "low", "close", "volume"]
Timeframe = Literal["second", "minute", "hour", "day"]
Currency = Literal["usd", "token"]

VALID_AGGREGATES = {
    "second": {1, 15, 30},
    "minute": {1, 5, 15},
    "hour": {1, 4, 12},
    "day": {1},
}

async def fetch_pool_ohlcv(
    client: AsyncCoingecko,
    pool_address: str,
    start_date: datetime | str,
    end_date: datetime | str,
    network: str = "solana",
    timeframe: Timeframe = "minute",
    aggregate: int = 1,
    currency: Currency = "usd",
    output_dir: str | Path = "data/ohlcv",
) -> list[list[float]]:
    """Загрузить OHLCV, используя кэш и восстанавливая пропущенные интервалы."""

    if timeframe not in VALID_AGGREGATES:
        raise ValueError(f"Неизвестный timeframe: {timeframe}")

    if aggregate not in VALID_AGGREGATES[timeframe]:
        raise ValueError(
            f"Для timeframe={timeframe!r} допустимы aggregate: "
            f"{sorted(VALID_AGGREGATES[timeframe])}"
        )

    # Duration of one candle in seconds.
    timeframe_seconds = {
        "minute": 60,
        "hour": 3600,
        "day": 86400,
    }

    if timeframe not in timeframe_seconds:
        raise ValueError(f"Неизвестная длительность timeframe: {timeframe}")

    step_seconds = timeframe_seconds[timeframe] * aggregate

    start = to_utc(start_date)
    end = to_utc(end_date)

    if start >= end:
        raise ValueError("start_date должен быть раньше end_date")

    start_ts = int(start.timestamp())
    end_ts = int(end.timestamp())

    output_path = Path(output_dir)
    output_path.mkdir(parents=True, exist_ok=True)

    cache_pattern = (
        f"{pool_address}_{timeframe}_{aggregate}_*.csv"
    )

    cached_files = list(output_path.glob(cache_pattern))

    candles_by_timestamp: dict[int, list[float]] = {}

    # Load cached candles only within the requested range.
    for csv_path in cached_files:
        with csv_path.open("r", newline="", encoding="utf-8") as csv_file:
            for row in csv.DictReader(csv_file):
                timestamp = int(row["timestamp"])

                if not start_ts <= timestamp <= end_ts:
                    continue

                candles_by_timestamp[timestamp] = [
                    timestamp,
                    float(row["open"]),
                    float(row["high"]),
                    float(row["low"]),
                    float(row["close"]),
                    float(row["volume"]),
                ]

    cached_timestamps = sorted(candles_by_timestamp)

    # Detect all missing intervals.
    missing_ranges = []

    if not cached_timestamps:
        missing_ranges.append((start_ts, end_ts))

    else:
        # Internal gaps.
        previous_ts = cached_timestamps[0]

        for current_ts in cached_timestamps[1:]:
            expected_ts = previous_ts + step_seconds

            if current_ts > expected_ts:
                missing_ranges.append(
                    (expected_ts, current_ts - step_seconds)
                )

            previous_ts = current_ts

        # Missing interval before the oldest cached candle.
        if start_ts < cached_timestamps[0]:
            missing_ranges.append(
                (start_ts, cached_timestamps[0] - step_seconds)
            )

        # Missing interval after the newest cached candle.
        if end_ts > cached_timestamps[-1]:
            missing_ranges.append(
                (cached_timestamps[-1] + step_seconds, end_ts)
            )

    # Fetch missing intervals.
    for range_start, range_end in missing_ranges:

        # Add one-candle overlap to avoid boundary issues.
        range_start = max(start_ts, range_start - step_seconds)
        range_end = min(end_ts, range_end + step_seconds)

        before_timestamp = range_end + 1

        while before_timestamp > range_start:

            response = await client.onchain.networks.pools.ohlcv.get_timeframe(
                timeframe,
                network=network,
                pool_address=pool_address,
                aggregate=str(aggregate),
                before_timestamp=before_timestamp,
                limit=100,
                currency=currency,
            )

            page = response.data.attributes.ohlcv_list

            if not page:
                break

            page_candles = [
                [
                    int(candle[0]),
                    float(candle[1]),
                    float(candle[2]),
                    float(candle[3]),
                    float(candle[4]),
                    float(candle[5]),
                ]
                for candle in page
                if range_start <= int(candle[0]) <= range_end
            ]

            if page_candles:
                page_timestamps = [
                    int(candle[0]) for candle in page_candles
                ]

                oldest_page_ts = min(page_timestamps)
                newest_page_ts = max(page_timestamps)

                csv_path = output_path / (
                    f"{pool_address}_{timeframe}_{aggregate}_"
                    f"{oldest_page_ts}_{newest_page_ts}.csv"
                )

                with csv_path.open(
                    "w", newline="", encoding="utf-8"
                ) as csv_file:
                    writer = csv.writer(csv_file)
                    writer.writerow(headers)
                    writer.writerows(page_candles)

                for candle in page_candles:
                    candles_by_timestamp[int(candle[0])] = candle

            # Use the entire API page to advance pagination,
            # even when it contains no candles inside the requested range.
            oldest_timestamp = min(int(candle[0]) for candle in page)

            if oldest_timestamp <= range_start:
                break

            if oldest_timestamp >= before_timestamp:
                break

            before_timestamp = oldest_timestamp - 1

    return [
        candles_by_timestamp[timestamp]
        for timestamp in sorted(candles_by_timestamp)
        if start_ts <= timestamp <= end_ts
    ]



def merge_pool_csvs(
    folder: str | Path,
    pool_address: str,
    timeframe: Timeframe = "minute",
    aggregate: int = 1,
) -> Path:
    """Объединить CSV-страницы одного пула с проверкой дубликатов."""

    folder = Path(folder)

    output_file = folder / (
        f"{pool_address}_{timeframe}_{aggregate}_combined.csv"
    )

    pattern = f"{pool_address}_{timeframe}_{aggregate}_*.csv"

    candles_by_timestamp: dict[int, list[float]] = {}

    total_rows = 0
    duplicate_timestamps = 0
    conflicting_timestamps = 0

    for csv_path in folder.glob(pattern):
        if csv_path == output_file:
            continue

        with csv_path.open(
            "r", newline="", encoding="utf-8"
        ) as csv_file:

            for row in csv.DictReader(csv_file):
                total_rows += 1

                timestamp = int(float(row["timestamp"]))

                candle = [
                    timestamp,
                    float(row["open"]),
                    float(row["high"]),
                    float(row["low"]),
                    float(row["close"]),
                    float(row["volume"]),
                ]

                if timestamp in candles_by_timestamp:
                    duplicate_timestamps += 1

                    if candle != candles_by_timestamp[timestamp]:
                        conflicting_timestamps += 1
                        print(
                            f"Conflicting candle at timestamp {timestamp}"
                        )

                    continue

                candles_by_timestamp[timestamp] = candle

    sorted_candles = [
        candles_by_timestamp[ts]
        for ts in sorted(candles_by_timestamp)
    ]

    with output_file.open(
        "w", newline="", encoding="utf-8"
    ) as csv_file:
        writer = csv.writer(csv_file)
        writer.writerow(headers)
        writer.writerows(sorted_candles)

    print("\n========== MERGE REPORT ==========")
    print(f"Source rows: {total_rows}")
    print(f"Unique candles: {len(sorted_candles)}")
    print(f"Duplicate timestamps: {duplicate_timestamps}")
    print(f"Conflicting timestamps: {conflicting_timestamps}")
    print(f"Output: {output_file}")
    print("==================================")

    return output_file


def fill_missing_candles(df: pd.DataFrame, interval: str = "1min") -> pd.DataFrame:
    """Достроить непрерывную минутную сетку; пустые минуты = flat-свечи с volume=0."""

    out = df.copy()

    # unix-секунды -> datetime UTC; as_unit("ns") делает разрешение одинаковым у индекса и сетки
    out["dt"] = pd.to_datetime(out["timestamp"].astype("int64"), unit="s", utc=True).dt.as_unit("ns")
    out = out.set_index("dt").sort_index()

    # Полная сетка минут от первой до последней свечи (тоже в наносекундах)
    full_index = pd.date_range(out.index[0], out.index[-1], freq=interval).as_unit("ns")

    # Вставляем недостающие минуты (значения NaN)
    out = out.reindex(full_index)

    # Источник пустых минут помечаем явно, чтобы не зависеть от fillna снаружи
    out["source"] = out["source"].fillna("ffill")

    # Цена закрытия предыдущей свечи протягивается вперёд; open/high/low пустых минут = close
    out["close"] = out["close"].ffill()
    for col in ["open", "high", "low"]:
        out[col] = out[col].fillna(out["close"])

    # В минуты без сделок объём равен нулю
    out["volume"] = out["volume"].fillna(0.0)

    # timestamp пересчитываем через helper, а не через astype("int64") // 10**9
    out["timestamp"] = to_unix_seconds(out.index)

    return out.reset_index(drop=True)