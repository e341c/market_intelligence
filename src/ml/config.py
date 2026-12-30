"""Single place to edit horizons, features and models. No heavy imports here."""
from dataclasses import dataclass

from src.features.windows import WINDOWS  # rolling windows of the features, minutes

# Forecast horizons in minutes. To add one: add it here AND in DIRECTION_THRESHOLDS.
HORIZONS = (5, 10, 15, 30, 60, 120, 240)

# Move needed to label direction +1 / -1, as a fraction (0.003 = 0.3%).
# 120 and 240 follow roughly sqrt(time) scaling from 60m: 0.01 * sqrt(h / 60).
DIRECTION_THRESHOLDS = {1: 0.002, 3: 0.0025, 5: 0.003, 10: 0.004, 15: 0.005,
                        30: 0.007, 60: 0.01, 120: 0.014, 240: 0.02}

COST_THRESHOLD = 0.0011  # round-trip cost (11 bps) used by the cost_direction target

# Feature groups, in the same column order as your original notebooks
FEATURE_GROUPS = {
    "return": [f"return_{w}m_log" for w in WINDOWS],
    "volatility": [f"volatility_{w}m" for w in WINDOWS]
                  + [f"{kind}_{w}" for w in WINDOWS for kind in ("atr", "natr")]
                  + ["high_low_volatility"]
                  + [f"parkinson_volatility_{w}m" for w in WINDOWS],
    "volume": [f"volume_{stat}_{w}m" for w in WINDOWS for stat in ("sum", "mean", "std", "zscore")]
              + ["volume_change"],
    "trade_flow": ["buy_volume", "sell_volume", "avg_trade_size", "max_trade_size", "volume_delta",
                   "tfi", "tfi_5m", "tfi_15m", "tfi_30m", "tfi_60m"],
    "time": ["hour_sin", "hour_cos", "day_sin", "day_cos", "is_weekend"],
}
FEATURES = [name for group in FEATURE_GROUPS.values() for name in group]  # flat model input list


@dataclass(frozen=True)
class ModelSpec:
    """What one model predicts and how it is trained."""
    target: str                  # target builder name in src/labels/targets.py
    model: str = "linear"        # "linear" or "binary" (tanh output in [-1, 1])
    scale_y: bool = True         # z-score the target with train statistics
    delta: str = "one"           # Huber delta: "one" = 1.0, "target_std" = train std per horizon


# Model name (= checkpoint file name) -> spec. A new model is one new line.
MODELS = {
    "return": ModelSpec("return"),
    "directional": ModelSpec("direction", model="binary", scale_y=False, delta="target_std"),
    "volatility": ModelSpec("future_volatility"),
    "mae": ModelSpec("mae"),
    "mfe": ModelSpec("mfe"),
    "range": ModelSpec("range"),
    "cost_direction": ModelSpec("cost_direction", model="binary", scale_y=False, delta="target_std"),
}

TEST_SIZE = 0.15         # last 15% of rows
VALIDATION_SIZE = 0.15   # 15% before test
GAP = max(*WINDOWS, *HORIZONS)  # rows cut at split edges so targets never reach the next split

EPOCHS = 5000            # full-batch training steps
LR = 0.005               # initial learning rate (cosine decay to 0)
WEIGHT_DECAY = 1e-2      # AdamW weight decay