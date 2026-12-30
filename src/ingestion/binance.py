"""Real Binance spot 1m candles (public API, no key). The file name is kept so imports don't change."""
import json
import time
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path

import pandas as pd

from src.utils import to_utc

IS_MOCK = False  # real data

BASE_URL = "https://data-api.binance.vision/api/v3/klines"            # market-data-only endpoint
CACHE_DIR = Path(__file__).resolve().parents[2] / "data" / "binance"  # one CSV per symbol
COLUMNS = ["timestamp", "open", "high", "low", "close", "volume"]     # output columns
LIMIT = 1000        # candles per request (API maximum)
MINUTE_MS = 60_000  # one minute in milliseconds
PAUSE = 0.1         # seconds between requests, to stay under the rate limit
RETRIES = 5         # attempts per request


def _request(params: dict) -> list:
    """GET one page; wait and retry on rate limit (429), server errors and network errors."""
    url = f"{BASE_URL}?{urllib.parse.urlencode(params)}"
    for attempt in range(RETRIES):
        try:
            with urllib.request.urlopen(url, timeout=30) as response:
                return json.load(response)
        except urllib.error.HTTPError as error:
            # Other 4xx codes (bad symbol, IP ban 418, blocked region) will not fix themselves
            if (error.code != 429 and error.code < 500) or attempt == RETRIES - 1:
                raise
            wait = int(error.headers.get("Retry-After") or 2**attempt)  # server says how long
        except (urllib.error.URLError, TimeoutError):
            if attempt == RETRIES - 1:
                raise
            wait = 2**attempt                                            # 1, 2, 4, 8 seconds
        time.sleep(wait)


def _download(symbol: str, start_ms: int, end_ms: int) -> pd.DataFrame:
    """All CLOSED candles with open time in [start_ms, end_ms], page by page."""
    rows = []
    while start_ms <= end_ms:
        page = _request({"symbol": symbol, "interval": "1m", "startTime": start_ms,
                         "endTime": end_ms, "limit": LIMIT})
        if not page:
            break
        now_ms = int(time.time() * 1000)
        # k[0] = open time, k[1..5] = O, H, L, C, V, k[6] = close time
        rows += [k[:6] for k in page if k[6] < now_ms]   # skip the candle still forming
        start_ms = page[-1][0] + MINUTE_MS               # next page starts after the last candle
        time.sleep(PAUSE)
    frame = pd.DataFrame(rows, columns=COLUMNS).astype(float)  # API sends prices as strings
    frame["timestamp"] = frame["timestamp"].astype("int64")    # open time, ms
    return frame


def load_binance_klines(symbol: str, pool_candles: pd.DataFrame) -> pd.DataFrame:
    """1m candles of `symbol` covering the pool candles' period.

    timestamp is the UTC candle OPEN time. Minutes Binance does not have stay missing.
    Downloads are cached in data/binance/, so later runs fetch only what is new.
    """
    times = to_utc(pool_candles["timestamp"])
    epoch = pd.Timestamp("1970-01-01", tz="UTC")
    start = (times.min() - epoch) // pd.Timedelta(milliseconds=1)  # ms since 1970
    end = (times.max() - epoch) // pd.Timedelta(milliseconds=1)

    path = CACHE_DIR / f"{symbol}_1m.csv"
    if path.exists():
        cache = pd.read_csv(path)
        parts = [cache]
        first, last = int(cache["timestamp"].min()), int(cache["timestamp"].max())
        if start < first:   # older history is missing
            parts.append(_download(symbol, start, first - MINUTE_MS))
        if end > last:      # newer history is missing (also closes any hole up to `start`)
            parts.append(_download(symbol, last + MINUTE_MS, end))
    else:
        parts = [_download(symbol, start, end)]

    data = pd.concat([p for p in parts if len(p)] or parts[:1], ignore_index=True)
    if data.empty:
        raise ValueError(f"Binance returned no candles for {symbol}")
    data = data.drop_duplicates("timestamp").sort_values("timestamp")
    CACHE_DIR.mkdir(parents=True, exist_ok=True)
    data.to_csv(path, index=False)

    data = data[data["timestamp"].between(start, end)].reset_index(drop=True)
    data["timestamp"] = pd.to_datetime(data["timestamp"], unit="ms", utc=True)
    return data[COLUMNS]
