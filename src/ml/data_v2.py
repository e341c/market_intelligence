"""Build and load the v2 dataset."""
from pathlib import Path

import pandas as pd

from src.features.pipeline import build_features
from src.features.v2 import FEATURES_V2, add_v2_features
from src.ingestion.binance import load_binance_klines
from src.ingestion.trades import aggregate_trades, normalize_trades
from src.labels.targets_v2 import add_targets_v2
from src.ml.data import ROOT
from src.utils import to_utc

DATASET_V2 = ROOT / "data/features/dataset_features_v2.parquet"
TARGET_PRICE = "pool"  # "pool" or "binance": whose candles the targets (and PnL) use


def build_dataset_v2(ohlcv_csv, trades_csv, out_path=DATASET_V2) -> pd.DataFrame:
    """Candles + raw trades + Binance candles -> v1 features -> v2 features -> targets."""
    ohlcv, trades = pd.read_csv(ohlcv_csv), pd.read_csv(trades_csv)
    df = build_features(ohlcv, aggregate_trades(normalize_trades(trades)))
    sol = load_binance_klines("SOLUSDT", df)
    print(sol)
    btc = load_binance_klines("BTCUSDT", df)
    print(btc)
    df = add_v2_features(df, trades, sol, btc)
    df = add_targets_v2(df, sol if TARGET_PRICE == "binance" else None)
    Path(out_path).parent.mkdir(parents=True, exist_ok=True)
    df.to_parquet(out_path, index=False)
    return df


def load_v2(path=DATASET_V2) -> pd.DataFrame:
    """Rows with all features present, sorted by time. Targets may be NaN (dropped per horizon)."""
    df = pd.read_parquet(path)
    df["timestamp"] = to_utc(df["timestamp"])
    return df.dropna(subset=FEATURES_V2).sort_values("timestamp").reset_index(drop=True)
