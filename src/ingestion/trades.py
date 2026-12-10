"""Единый модуль: загрузка сделок пула (CoinGecko onchain) параллельно в CSV,
возобновление с чекпоинтов, склейка файлов, нормализация и агрегация сделок.

Требуется Python 3.11+ (ExceptionGroup, fromisoformat с 'Z').
"""

import asyncio
import csv
import json
from datetime import datetime, timedelta
from pathlib import Path

import numpy as np
import pandas as pd
from coingecko_sdk import AsyncCoingecko

from src.utils import to_unix_seconds, to_utc

# from src.ingestion.ohlcv import to_unix_seconds, to_utc

# ---------------------------------------------------------------------------
# Константы
# ---------------------------------------------------------------------------

# Колонки CSV сделок (порядок совпадает с заголовком файла).
TRADE_COLUMNS = [
    "block_number",
    "block_timestamp",
    "from_token_address",
    "from_token_amount",
    "is_anomalous",
    "kind",
    "price_from_in_currency_token",
    "price_from_in_usd",
    "price_to_in_currency_token",
    "price_to_in_usd",
    "to_token_address",
    "to_token_amount",
    "tx_from_address",
    "tx_hash",
    "volume_in_usd",
]

# Колонка CSV со временем сделки (ISO-строка вида 2026-06-30T23:59:31Z).
TIMESTAMP_COLUMN = "block_timestamp"

# Длина одного окна загрузки: 1 день в секундах (24 ч * 60 мин * 60 с).
# Чекпоинт (state.json) сохраняется после каждого такого окна.
CHUNK_SECONDS = 24 * 60 * 60

# Размер окна (в днях), которым писались старые CSV без state.json.
# Старая версия качала окнами по 30 дней, а страницы идут от новых сделок
# к старым, поэтому пробел в прерванном окне мог остаться в его начале.
# Для безопасного возобновления откатываемся к началу такого окна.
# Поставьте 1, чтобы продолжать строго с дня последней записанной сделки.
LEGACY_WINDOW_DAYS = 30

# Количество параллельных загрузчиков (по умолчанию 4).
DEFAULT_WORKERS = 4

# Параметры запуска из __main__ (ПОДСТАВЬТЕ СВОИ).
POOL_ADDRESS = ""  # адрес пула, например адрес пула SOL/USDC
NETWORK = "solana"  # сеть пула
START_DATE = "2026-06-01T00:00:00Z"  # начало периода (UTC)
END_DATE = "2026-07-01T00:00:00Z"  # конец периода (UTC, включительно)
OUTPUT_DIR = Path("data/trades")  # папка для CSV и state-файлов
AGG_FREQ = "1min"  # шаг агрегации сделок


# ---------------------------------------------------------------------------
# Вспомогательные функции для чекпоинтов и чтения CSV
# ---------------------------------------------------------------------------

def parse_unix_ts(raw_ts: str) -> int:
    """Преобразовать ISO-строку времени (…Z) в unix-время в секундах (UTC)."""
    # 'Z' заменяем на '+00:00', чтобы получить timezone-aware datetime;
    # .timestamp() у такого объекта возвращает корректные секунды от эпохи UTC.
    return int(datetime.fromisoformat(raw_ts.replace("Z", "+00:00")).timestamp())


def save_state(state_path: Path, csv_path: Path, next_chunk_start_ts: int) -> None:
    """Атомарно записать checkpoint: с какой секунды продолжать загрузку."""
    # Пишем во временный файл рядом, затем заменяем — state не повредится
    # при падении процесса посреди записи.
    tmp_path = state_path.with_name(state_path.name + ".tmp")

    with tmp_path.open("w", encoding="utf-8") as state_file:
        json.dump(
            {
                "csv_path": str(csv_path),
                "next_chunk_start_ts": next_chunk_start_ts,
            },
            state_file,
        )

    tmp_path.replace(state_path)


def read_existing_csv(csv_path: Path) -> tuple[set, int | None]:
    """Прочитать CSV: ключи уже записанных строк и максимальное время сделки.

    Возвращает (множество ключей строк, unix-время последней сделки или None).
    """
    existing_rows: set = set()
    max_ts: int | None = None

    if not csv_path.exists():
        return existing_rows, max_ts

    with csv_path.open("r", newline="", encoding="utf-8") as csv_file:
        for row in csv.DictReader(csv_file):
            # Ключ строки для дедупликации (формат совпадает с ключом при записи).
            existing_rows.add(
                tuple(row.get(column, "") or "" for column in TRADE_COLUMNS)
            )

            # Ищем максимальное время сделки (порядок строк в файле не важен).
            raw_ts = row.get(TIMESTAMP_COLUMN)
            if raw_ts:
                ts = parse_unix_ts(raw_ts)
                if max_ts is None or ts > max_ts:
                    max_ts = ts

    return existing_rows, max_ts


# ---------------------------------------------------------------------------
# Загрузка одного поддиапазона
# ---------------------------------------------------------------------------

async def fetch_trades_to_csv(
    client: AsyncCoingecko,
    pool_address: str,
    start_date: datetime | str,
    end_date: datetime | str,
    network: str = "solana",
    output_dir: str | Path = "data/trades",
    per_page: int = 300,
    legacy_window_days: int = LEGACY_WINDOW_DAYS,
) -> tuple[Path, int]:
    """Загрузить сделки за период в CSV; checkpoint сохраняется после каждого дня."""
    start = to_utc(start_date)
    end = to_utc(end_date)

    if start >= end:
        raise ValueError("start_date должен быть раньше end_date")

    if not 1 <= per_page <= 300:
        raise ValueError("per_page должен быть от 1 до 300")

    output_path = Path(output_dir)
    output_path.mkdir(parents=True, exist_ok=True)

    # Имя файла содержит границы периода — по нему находятся CSV и state
    # при перезапуске с теми же параметрами.
    start_label = start.strftime("%Y%m%dT%H%M%SZ")
    end_label = end.strftime("%Y%m%dT%H%M%SZ")
    csv_path = output_path / (
        f"{pool_address}_{start_label}_{end_label}_trades.csv"
    )
    state_path = csv_path.with_suffix(".state.json")

    total_trades = 0  # сколько НОВЫХ сделок записано в этом запуске
    start_ts = int(start.timestamp())
    end_ts = int(end.timestamp())

    # Индексируем существующие строки (пропуск дублей) и находим
    # время последней записанной сделки (точка продолжения).
    existing_rows, max_ts = read_existing_csv(csv_path)

    # 1) Пробуем взять точку продолжения из state.json.
    state_ts: int | None = None
    if state_path.exists():
        with state_path.open("r", encoding="utf-8") as state_file:
            state = json.load(state_file)

        if state.get("csv_path") == str(csv_path):
            state_ts = int(state["next_chunk_start_ts"])

    if state_ts is not None:
        # Не раньше начала периода.
        chunk_start_ts = max(start_ts, state_ts)
    elif max_ts is not None:
        # 2) State нет, но CSV уже есть: продолжаем с конца файла.
        # Длина окна в секундах: дни * 86400.
        window_seconds = legacy_window_days * CHUNK_SECONDS
        # Сколько полных окон (от start) прошло до последней сделки;
        # max(0, ...) защищает от сделок раньше start.
        windows_done = max(0, (max_ts - start_ts) // window_seconds)
        # Начало окна, в котором лежит последняя сделка. Часть этого окна
        # может быть уже записана — дубли отсеет existing_rows.
        chunk_start_ts = start_ts + windows_done * window_seconds
    else:
        # 3) Ничего нет — качаем с начала периода.
        chunk_start_ts = start_ts

    # Сразу создаём state.json, чтобы он существовал даже до завершения
    # первого дня.
    save_state(state_path, csv_path, chunk_start_ts)

    # Заголовок пишем только в новый/пустой файл, иначе дописываем в конец.
    write_header = not csv_path.exists() or csv_path.stat().st_size == 0
    mode = "a" if not write_header else "w"

    with csv_path.open(mode, newline="", encoding="utf-8") as csv_file:
        writer = csv.DictWriter(csv_file, fieldnames=TRADE_COLUMNS)

        if write_header:
            writer.writeheader()

        while chunk_start_ts <= end_ts:
            # Конец окна: начало + 1 день - 1 секунда (границы включительно),
            # но не позже конца периода.
            chunk_end_ts = min(
                chunk_start_ts + CHUNK_SECONDS - 1,
                end_ts,
            )
            cursor = None  # курсор пагинации внутри окна

            while True:
                params = {
                    "from_": str(chunk_start_ts),
                    "to": str(chunk_end_ts),
                    "per_page": per_page,
                }
                if cursor:
                    params["cursor"] = cursor

                response = await client.onchain.networks.pools.trades.get_range(
                    pool_address,
                    network=network,
                    **params,
                )

                for trade in response.data:
                    attributes = trade.attributes.model_dump()
                    row = {
                        column: attributes.get(column)
                        for column in TRADE_COLUMNS
                    }
                    # Ключ строки для дедупликации (None -> пустая строка).
                    row_key = tuple(
                        "" if row.get(column) is None else str(row[column])
                        for column in TRADE_COLUMNS
                    )

                    if row_key in existing_rows:
                        continue

                    writer.writerow(row)
                    existing_rows.add(row_key)
                    total_trades += 1

                # Сохраняем страницу перед запросом следующей.
                csv_file.flush()

                assert response.meta is not None
                cursor = response.meta.next_cursor
                if not cursor:
                    break

            # День обработан целиком: следующее окно начинается через секунду
            # после конца текущего. Сначала данные на диск, затем state.
            chunk_start_ts = chunk_end_ts + 1
            csv_file.flush()
            save_state(state_path, csv_path, chunk_start_ts)

    return csv_path, total_trades


# ---------------------------------------------------------------------------
# Параллельная загрузка
# ---------------------------------------------------------------------------

def split_period(
    start_date: datetime | str,
    end_date: datetime | str,
    parts: int = DEFAULT_WORKERS,
) -> list[tuple[datetime, datetime]]:
    """Разбить период [start, end] на `parts` непересекающихся поддиапазонов."""
    start = to_utc(start_date)
    end = to_utc(end_date)

    if start >= end:
        raise ValueError("start_date должен быть раньше end_date")
    if parts < 1:
        raise ValueError("parts должен быть >= 1")

    # Общая длительность периода в целых секундах.
    total_seconds = int((end - start).total_seconds())

    # Расчёт границ: i-я граница = start + total_seconds * i / parts
    # (целочисленное деление, чтобы границы были ровно в секундах).
    boundaries = [
        start + timedelta(seconds=total_seconds * i // parts)
        for i in range(parts + 1)
    ]
    # Последняя граница всегда равна точному end (без потерь округления).
    boundaries[-1] = end

    ranges = []
    for i in range(parts):
        part_start = boundaries[i]
        # fetch_trades_to_csv включает конец периода (<= end_ts), поэтому
        # у всех частей, кроме последней, отнимаем 1 секунду, чтобы
        # соседние диапазоны не пересекались и сделки не дублировались.
        part_end = boundaries[i + 1] - (
            timedelta(seconds=1) if i < parts - 1 else timedelta(0)
        )
        # Пропускаем вырожденные диапазоны (если период короче числа частей).
        if part_start < part_end:
            ranges.append((part_start, part_end))

    return ranges


async def fetch_trades_parallel(
    client: AsyncCoingecko,
    pool_address: str,
    start_date: datetime | str,
    end_date: datetime | str,
    network: str = "solana",
    output_dir: str | Path = "data/trades",
    per_page: int = 300,
    workers: int = DEFAULT_WORKERS,
    legacy_window_days: int = LEGACY_WINDOW_DAYS,
) -> tuple[list[Path], int]:
    """Запустить `workers` загрузчиков, каждый качает свой кусок периода.

    Каждый загрузчик пишет в собственный CSV + state-файл (имя содержит
    границы его поддиапазона), поэтому возобновление работает независимо.
    Возвращает список CSV-файлов и суммарное число новых сделок.
    """
    ranges = split_period(start_date, end_date, workers)

    # Одна корутина-загрузчик на каждый поддиапазон.
    tasks = [
        fetch_trades_to_csv(
            client,
            pool_address,
            part_start,
            part_end,
            network=network,
            output_dir=output_dir,
            per_page=per_page,
            legacy_window_days=legacy_window_days,
        )
        for part_start, part_end in ranges
    ]

    # return_exceptions=True: ошибка одного загрузчика не отменяет остальные;
    # сохранённый прогресс упавшего восстановится при повторном запуске.
    results = await asyncio.gather(*tasks, return_exceptions=True)

    csv_paths: list[Path] = []
    total_trades = 0
    errors: list[BaseException] = []

    for result in results:
        if isinstance(result, BaseException):
            errors.append(result)
            continue
        path, count = result
        csv_paths.append(path)
        total_trades += count  # суммируем новые сделки по всем загрузчикам

    if errors:
        # Сообщаем об ошибках после того, как остальные загрузчики доработали.
        raise ExceptionGroup("Часть загрузчиков завершилась с ошибкой", errors) # type: ignore

    return csv_paths, total_trades


def merge_csv_files(csv_paths: list[Path], merged_path: str | Path) -> Path:
    """Склеить CSV частей в один файл (заголовок пишется один раз)."""
    merged_path = Path(merged_path)

    with merged_path.open("w", newline="", encoding="utf-8") as out_file:
        writer = csv.DictWriter(out_file, fieldnames=TRADE_COLUMNS)
        writer.writeheader()

        # Имя файла начинается с адреса пула и метки начала периода,
        # поэтому сортировка по пути даёт хронологический порядок частей.
        for path in sorted(csv_paths):
            with path.open("r", newline="", encoding="utf-8") as in_file:
                for row in csv.DictReader(in_file):
                    writer.writerow(row)

    return merged_path


# ---------------------------------------------------------------------------
# Загрузка в pandas, нормализация и агрегация
# ---------------------------------------------------------------------------

def load_trades_csv(csv_paths: list[Path] | Path | str) -> pd.DataFrame:
    """Прочитать один или несколько CSV сделок в один DataFrame."""
    if isinstance(csv_paths, (str, Path)):
        csv_paths = [Path(csv_paths)]

    # Пустые файлы (без строк) пропускаем, чтобы concat не падал.
    frames = [
        pd.read_csv(path, dtype={"tx_hash": str, "block_number": "int64"})
        for path in csv_paths
        if Path(path).stat().st_size > 0
    ]
    if not frames:
        raise ValueError("Нет данных для чтения: все CSV пусты")

    return pd.concat(frames, ignore_index=True)


def normalize_trades(df: pd.DataFrame) -> pd.DataFrame:
    """Привести типы, отфильтровать мусор, убрать дубли и отсортировать по времени."""
    df = df.copy()

    # Время сделки как UTC datetime; невалидные значения -> NaT.
    df["timestamp"] = pd.to_datetime(
        df["block_timestamp"],
        utc=True,
        errors="coerce",
    )
    # Объём сделки в USD (число).
    df["amount_usd"] = pd.to_numeric(
        df["volume_in_usd"],
        errors="coerce",
    )
    # Цена в USD (цена токена, который получает покупатель).
    df["price_usd"] = pd.to_numeric(
        df["price_to_in_usd"],
        errors="coerce",
    )
    # Сторона сделки: buy / sell.
    df["side"] = df["kind"].str.lower()

    # Убираем строки с пропусками в ключевых полях и неизвестной стороной.
    df = df.dropna(subset=["timestamp", "amount_usd", "price_usd"])
    df = df[df["side"].isin(["buy", "sell"])]
    # Одна сделка = один tx_hash.
    df = df.drop_duplicates(subset=["tx_hash"])
    df = df.sort_values("timestamp")

    return df


def aggregate_trades(trades: pd.DataFrame, freq: str = AGG_FREQ) -> pd.DataFrame:
    """Агрегировать сделки по интервалам времени (по умолчанию 1 минута)."""
    df = trades.copy()

    # Начало интервала, в который попала сделка (округление времени вниз).
    df["bucket"] = df["timestamp"].dt.floor(freq)
    # Объём покупок: amount_usd для buy, иначе 0.
    df["buy_volume"] = np.where(df["side"] == "buy", df["amount_usd"], 0.0)
    # Объём продаж: amount_usd для sell, иначе 0.
    df["sell_volume"] = np.where(df["side"] == "sell", df["amount_usd"], 0.0)

    grouped = df.groupby("bucket").agg(
        buy_volume=("buy_volume", "sum"),  # суммарный объём покупок
        sell_volume=("sell_volume", "sum"),  # суммарный объём продаж
        trade_count=("amount_usd", "count"),  # число сделок
        avg_trade_size=("amount_usd", "mean"),  # средний размер сделки
        max_trade_size=("amount_usd", "max"),  # максимальная сделка
        high=("price_usd", "max"),  # максимальная цена интервала
        low=("price_usd", "min"),  # минимальная цена интервала
    )

    # Дельта объёма: buy - sell (перекос в сторону покупателей > 0).
    grouped["volume_delta"] = grouped["buy_volume"] - grouped["sell_volume"]
    # Общий объём интервала.
    total_volume = grouped["buy_volume"] + grouped["sell_volume"]
    # TFI (trade flow imbalance) = delta / total, в диапазоне [-1, 1];
    # нулевой объём заменяем на NaN, чтобы избежать деления на 0.
    grouped["tfi"] = grouped["volume_delta"] / total_volume.replace(0, np.nan)

    return grouped



def validate_merged_trades(
    csv_path: str | Path,
    expected_start: str | None = None,
    expected_end: str | None = None,
    strict: bool = False,
) -> dict:
    """
    Validate merged trades CSV.

    Checks:
        - File and schema integrity
        - Missing required values
        - Invalid timestamps
        - Invalid numeric values
        - Invalid trade sides
        - Duplicate rows and transaction hashes
        - Timestamp range

    Returns a validation report.
    """

    csv_path = Path(csv_path)

    errors = []
    warnings = []

    if not csv_path.exists():
        raise FileNotFoundError(csv_path)

    if csv_path.stat().st_size == 0:
        raise ValueError("Merged CSV is empty")

    # 1. Check CSV schema
    header = pd.read_csv(csv_path, nrows=0).columns.tolist()

    missing_columns = [
        col for col in TRADE_COLUMNS
        if col not in header
    ]

    extra_columns = [
        col for col in header
        if col not in TRADE_COLUMNS
    ]

    if missing_columns:
        errors.append(f"Missing columns: {missing_columns}")

    if extra_columns:
        warnings.append(f"Unexpected columns: {extra_columns}")

    if missing_columns:
        report = {
            "valid": False,
            "errors": errors,
            "warnings": warnings,
        }

        if strict:
            raise ValueError(str(report))

        return report

    # 2. Load data
    df = pd.read_csv(csv_path)

    total_rows = len(df)

    if total_rows == 0:
        raise ValueError("Merged CSV contains no trade records")

    # 3. Required fields
    required_columns = [
        "block_timestamp",
        "tx_hash",
        "kind",
        "volume_in_usd",
        "price_to_in_usd",
    ]

    missing_values = (
        df[required_columns]
        .isna()
        .any(axis=1)
    )

    missing_values_count = int(missing_values.sum())

    if missing_values_count:
        errors.append(
            f"Rows with missing required values: "
            f"{missing_values_count}"
        )

    # 4. Timestamp validation
    timestamps = pd.to_datetime(
        df["block_timestamp"],
        utc=True,
        errors="coerce",
    )

    invalid_timestamps = timestamps.isna()
    invalid_timestamp_count = int(invalid_timestamps.sum())

    if invalid_timestamp_count:
        errors.append(
            f"Invalid timestamps: {invalid_timestamp_count}"
        )

    valid_timestamps = timestamps.dropna()

    min_timestamp = (
        valid_timestamps.min().isoformat()
        if not valid_timestamps.empty
        else None
    )

    max_timestamp = (
        valid_timestamps.max().isoformat()
        if not valid_timestamps.empty
        else None
    )

    # 5. Expected period validation
    out_of_range_count = 0

    if expected_start is not None:
        start = pd.Timestamp(expected_start)

        if start.tzinfo is None:
            start = start.tz_localize("UTC")
        else:
            start = start.tz_convert("UTC")

        out_of_range_count += int(
            (timestamps.notna() & (timestamps < start)).sum()
        )

    if expected_end is not None:
        end = pd.Timestamp(expected_end)

        if end.tzinfo is None:
            end = end.tz_localize("UTC")
        else:
            end = end.tz_convert("UTC")

        out_of_range_count += int(
            (timestamps.notna() & (timestamps > end)).sum()
        )

    if out_of_range_count:
        errors.append(
            f"Trades outside expected period: {out_of_range_count}"
        )

    # 6. Numeric validation
    numeric_columns = [
        "from_token_amount",
        "to_token_amount",
        "volume_in_usd",
        "price_from_in_usd",
        "price_to_in_usd",
    ]

    numeric_issues = {}

    for column in numeric_columns:
        values = pd.to_numeric(
            df[column],
            errors="coerce",
        )

        invalid = (
            values.isna()
            | ~np.isfinite(values)
            | (values <= 0)
        )

        count = int(invalid.sum())

        if count:
            numeric_issues[column] = count

    if numeric_issues:
        errors.append(
            f"Invalid numeric values: {numeric_issues}"
        )

    # 7. Trade side validation
    valid_sides = {"buy", "sell"}

    invalid_sides = ~(
        df["kind"]
        .astype("string")
        .str.lower()
        .isin(valid_sides)
    )

    invalid_sides_count = int(invalid_sides.sum())

    if invalid_sides_count:
        errors.append(
            f"Invalid trade sides: {invalid_sides_count}"
        )

    # 8. Duplicate rows
    exact_duplicates = int(
        df.duplicated(subset=TRADE_COLUMNS).sum()
    )

    if exact_duplicates:
        warnings.append(
            f"Exact duplicate rows: {exact_duplicates}"
        )

    # 9. Duplicate transaction hashes
    duplicate_tx_hashes = int(
        df.duplicated(subset=["tx_hash"]).sum()
    )

    if duplicate_tx_hashes:
        warnings.append(
            f"Duplicate transaction hashes: {duplicate_tx_hashes}"
        )

    # 10. Build report
    report = {
        "valid": len(errors) == 0,
        "file": str(csv_path),
        "total_rows": total_rows,
        "columns_count": len(header),
        "missing_columns": missing_columns,
        "extra_columns": extra_columns,
        "missing_required_rows": missing_values_count,
        "invalid_timestamps": invalid_timestamp_count,
        "out_of_range_rows": out_of_range_count,
        "numeric_issues": numeric_issues,
        "invalid_sides": invalid_sides_count,
        "exact_duplicates": exact_duplicates,
        "duplicate_tx_hashes": duplicate_tx_hashes,
        "min_timestamp": min_timestamp,
        "max_timestamp": max_timestamp,
        "errors": errors,
        "warnings": warnings,
    }

    if strict and not report["valid"]:
        raise ValueError(
            f"CSV validation failed: {report}"
        )

    return report



def deduplicate_and_sort_trades(
    csv_path: str | Path,
    output_path: str | Path | None = None,
    keep: str = "first",
) -> tuple[Path, dict]:
    """
    Remove exact duplicate trade records and sort by timestamp.

    Duplicate detection uses all TRADE_COLUMNS.
    Records sharing tx_hash are preserved if their other fields differ.
    """

    csv_path = Path(csv_path)

    if output_path is None:
        output_path = csv_path.with_name(
            f"{csv_path.stem}_cleaned.csv"
        )
    else:
        output_path = Path(output_path)

    if keep not in {"first", "last"}:
        raise ValueError("keep must be 'first' or 'last'")

    df = pd.read_csv(csv_path)

    original_count = len(df)

    # Remove exact duplicates only.
    df = df.drop_duplicates(
        subset=TRADE_COLUMNS,
        keep=keep, # type: ignore
    )

    duplicates_removed = original_count - len(df)

    # Parse timestamps.
    df["timestamp"] = pd.to_datetime(
        df["block_timestamp"],
        utc=True,
        errors="raise",
    )

    # Sort chronologically.
    df = df.sort_values(
        "timestamp",
        ascending=True,
        kind="stable",
    ).reset_index(drop=True)

    # Remove temporary column.
    df = df.drop(columns=["timestamp"])

    # Save cleaned dataset.
    df.to_csv(
        output_path,
        index=False,
    )

    report = {
        "original_rows": original_count,
        "cleaned_rows": len(df),
        "duplicates_removed": duplicates_removed,
        "duplicate_percentage": round(
            duplicates_removed / original_count * 100,
            2,
        ),
        "output_path": str(output_path),
        "is_sorted": df["block_timestamp"].is_monotonic_increasing,
    }

    return output_path, report



# ---------------------------------------------------------------------------
# Точка входа
# ---------------------------------------------------------------------------

async def main() -> None:
    """Скачать сделки параллельно, склеить, нормализовать и агрегировать."""
    if not POOL_ADDRESS:
        raise SystemExit("Укажите POOL_ADDRESS в начале файла")

    # Ключ API клиент берёт из переменных окружения SDK;
    # при необходимости передайте его явно в AsyncCoingecko(...).
    async with AsyncCoingecko() as client:
        csv_paths, new_trades = await fetch_trades_parallel(
            client,
            POOL_ADDRESS,
            START_DATE,
            END_DATE,
            network=NETWORK,
            output_dir=OUTPUT_DIR,
            workers=DEFAULT_WORKERS,
        )

    print(f"Загружено новых сделок: {new_trades}")

    # Склеиваем части в один CSV.
    merged_path = merge_csv_files(csv_paths, OUTPUT_DIR / f"{POOL_ADDRESS}_all_trades.csv")

    # Читаем, нормализуем и агрегируем.
    trades = normalize_trades(load_trades_csv(merged_path))
    aggregated = aggregate_trades(trades, AGG_FREQ)

    aggregated_path = OUTPUT_DIR / f"{POOL_ADDRESS}_aggregated_{AGG_FREQ}.csv"
    aggregated.to_csv(aggregated_path)

    print(f"Сделок после нормализации: {len(trades)}")
    print(f"Интервалов в агрегате: {len(aggregated)}")
    print(f"Агрегат сохранён: {aggregated_path}")


if __name__ == "__main__":
    asyncio.run(main())



# Колонки CSV сделок, нужные для сборки свечей
TRADE_TS_COLUMN = "block_timestamp"      # время сделки
TRADE_BLOCK_COLUMN = "block_number"      # номер блока: порядок сделок внутри одной секунды
TRADE_KIND_COLUMN = "kind"               # "buy" / "sell"
TRADE_PRICE_FROM = "price_from_in_usd"   # цена токена «from» в USD
TRADE_PRICE_TO = "price_to_in_usd"       # цена токена «to» в USD
TRADE_VOLUME_COLUMN = "volume_in_usd"    # объём сделки в USD


def load_trades_for_minutes(
    trades_csv: str,
    minutes: pd.DatetimeIndex,
    chunksize: int = 1_000_000,
) -> pd.DataFrame:
    """Прочитать из большого CSV только сделки, попавшие в заданные минуты (по чанкам)."""

    # Только нужные колонки: 12M строк целиком держать в памяти незачем
    wanted = {
        TRADE_TS_COLUMN, TRADE_BLOCK_COLUMN, TRADE_KIND_COLUMN,
        TRADE_PRICE_FROM, TRADE_PRICE_TO, TRADE_VOLUME_COLUMN,
    }
    parts = []

    for chunk in pd.read_csv(
        trades_csv, usecols=lambda c: c in wanted, chunksize=chunksize
    ):
        # Время сделки -> datetime (используем to_naive_utc из предыдущей функции)
        chunk["ts"] = to_naive_utc(chunk[TRADE_TS_COLUMN]) # type: ignore
        # Минута свечи, в которую попала сделка: округление вниз до минуты
        chunk["minute"] = chunk["ts"].dt.floor("1min")
        # Оставляем только сделки из интересующих нас минут
        parts.append(chunk[chunk["minute"].isin(minutes)])

    return pd.concat(parts, ignore_index=True)


def trades_to_candles(trades: pd.DataFrame) -> pd.DataFrame:
    """Собрать минутные свечи из сделок: open/close по порядку сделок, high/low по экстремумам."""

    t = trades.copy()

    # Цена базового токена пула:
    #   buy  -> пользователь покупает base, он в поле «to»   -> price_to
    #   sell -> пользователь продаёт base, он в поле «from»  -> price_from
    # Если на проверке расхождение большое, поменяйте ветки местами.
    t["price"] = np.where(
        t[TRADE_KIND_COLUMN] == "buy",
        t[TRADE_PRICE_TO],
        t[TRADE_PRICE_FROM],
    ).astype(float)

    # Порядок сделок: время, затем номер блока (внутри одной секунды порядок иначе неизвестен)
    sort_cols = ["ts"] + ([TRADE_BLOCK_COLUMN] if TRADE_BLOCK_COLUMN in t.columns else [])
    t = t.sort_values(sort_cols, kind="stable")

    # Агрегация по минуте:
    #   open  = цена первой сделки минуты, close = цена последней,
    #   high  = максимум цены, low = минимум цены,
    #   volume = сумма USD-объёмов всех сделок минуты
    candles = t.groupby("minute").agg(
        open=("price", "first"),
        high=("price", "max"),
        low=("price", "min"),
        close=("price", "last"),
        volume=(TRADE_VOLUME_COLUMN, "sum"),
        n_trades=("price", "size"),
    )
    return candles


def validate_candle_building(
    ohlcv: pd.DataFrame,
    trades_csv: str,
    sample_size: int = 3000,
    seed: int = 0,
) -> pd.DataFrame:
    """Сравнить свечи из trades с настоящими свечами OHLCV на случайной выборке минут."""

    # Индекс настоящих свечей по минуте (timestamp в unix-секундах)
    real = ohlcv.copy()
    real["minute"] = pd.to_datetime(real["timestamp"].astype("int64"), unit="s")
    real = real.set_index("minute")

    # Случайная выборка минут, где настоящая свеча существует
    sample_minutes = real.sample(min(sample_size, len(real)), random_state=seed).index

    built = trades_to_candles(
        load_trades_for_minutes(trades_csv, pd.DatetimeIndex(sample_minutes))
    )

    # Сопоставляем по минуте; суффиксы: _r = real, _t = built from trades
    cmp = real.join(built, how="inner", lsuffix="_r", rsuffix="_t")

    # Относительная ошибка: |trades - real| / real
    for col in ["open", "high", "low", "close", "volume"]:
        cmp[f"err_{col}"] = (cmp[f"{col}_t"] - cmp[f"{col}_r"]).abs() / cmp[f"{col}_r"]

    # Квантили ошибок: close и volume должны быть почти точными
    print(cmp[[c for c in cmp.columns if c.startswith("err_")]].describe(
        percentiles=[0.5, 0.9, 0.99]
    ).round(6))
    return cmp


def patch_ohlcv_with_trades(
    ohlcv: pd.DataFrame,
    gaps: pd.DataFrame,
    trades_csv: str,
) -> pd.DataFrame:
    """Добавить в OHLCV свечи, собранные из trades, для минут, где сделки есть."""

    # Минуты пропусков: каждый интервал [start, end] разворачиваем в отдельные минуты
    gap_minutes = pd.DatetimeIndex(
        np.concatenate([
            pd.date_range(
                to_utc(pd.Series([r.start]))[0],
                to_utc(pd.Series([r.end]))[0], # type: ignore
                freq="1min",
            ).values
            for r in gaps.itertuples(index=False)
        ])
    )

    # Свечи из сделок; минуты без сделок в результат не попадут
    built = trades_to_candles(load_trades_for_minutes(trades_csv, gap_minutes))

    # Приводим к формату OHLCV: timestamp в unix-секундах
    built = built.reset_index()
    # Было: built["timestamp"] = built["minute"].astype("int64") // 10**9
    # Стало: не зависит от разрешения datetime
    built["timestamp"] = to_unix_seconds(built["minute"])
    built = built[["timestamp", "open", "high", "low", "close", "volume"]]
    built["source"] = "trades"

    base = ohlcv.copy()
    base["source"] = "ohlcv"

    # Объединяем; на случай совпадения минут приоритет у настоящей свечи
    out = (
        pd.concat([base, built])
        .drop_duplicates(subset="timestamp", keep="first")
        .sort_values("timestamp")
        .reset_index(drop=True)
    )
    return out