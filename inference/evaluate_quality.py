"""Recompute per-target holdout metrics for the deployed inference checkpoints.

Run from the repository root with the training environment, for example:
    PYTHONPATH=. .venv/bin/python inference/evaluate_quality.py

The split mirrors notebooks/05_models_training.ipynb: chronological 70/15/15
with a 60-row purge before validation and test. The test split is only used for
final metric calculations; regression baselines are fitted on the train split.
"""
from __future__ import annotations

import argparse
import hashlib
import importlib
import json
from datetime import datetime, timezone
from pathlib import Path

import numpy as np
import pandas as pd
import torch

# LoadedModel: same checkpoint loading, column order, x/y scalers and activation as serving.
# Importing inference.server also loads all models, so run from the repository root.
from inference.server import LoadedModel, horizon_of

ROOT = Path(__file__).resolve().parents[1]
CONFIG_PATH = ROOT / "inference" / "models.json"
DEFAULT_DATASET = ROOT / "data" / "features" / "training_dataset_new.parquet"
DEFAULT_OUTPUT = ROOT / "web" / "model-quality.json"
TRAIN_FRACTION = 0.70
VALIDATION_FRACTION = 0.15
PURGE_GAP_ROWS = 60


def sha256_file(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as source:
        for block in iter(lambda: source.read(1024 * 1024), b""):
            digest.update(block)
    return digest.hexdigest()


def iso_utc(value) -> str:
    stamp = pd.Timestamp(value)
    if stamp.tzinfo is None:
        stamp = stamp.tz_localize("UTC")
    else:
        stamp = stamp.tz_convert("UTC")
    return stamp.isoformat().replace("+00:00", "Z")


def model_from_spec(spec: dict) -> torch.nn.Module:
    module_name, class_name = spec["class"].split(":", 1)
    cls = getattr(importlib.import_module(module_name), class_name)
    args = spec.get("init_args", [len(spec["features"]), len(spec["targets"])])
    model = cls(*args, **spec.get("init_kwargs", {}))
    weights_path = ROOT / spec["weights"]
    model.load_state_dict(torch.load(weights_path, map_location="cpu", weights_only=True))
    model.eval()
    return model


def regression_metrics(y_true: np.ndarray, y_pred: np.ndarray, y_train: np.ndarray) -> dict:
    """Report errors in bp and compare with a train-mean-only baseline."""
    scale = 10_000.0
    true_bp, pred_bp = y_true * scale, y_pred * scale
    baseline_bp = np.full_like(true_bp, float(np.mean(y_train)) * scale)
    mae = float(np.mean(np.abs(pred_bp - true_bp)))
    rmse = float(np.sqrt(np.mean(np.square(pred_bp - true_bp))))
    baseline_mae = float(np.mean(np.abs(baseline_bp - true_bp)))
    baseline_rmse = float(np.sqrt(np.mean(np.square(baseline_bp - true_bp))))
    return {
        "mae_bp": mae,
        "rmse_bp": rmse,
        "baseline_mae_bp": baseline_mae,
        "baseline_rmse_bp": baseline_rmse,
        "mae_skill_vs_baseline": (1.0 - mae / baseline_mae) if baseline_mae > 0 else None,
        "rmse_skill_vs_baseline": (1.0 - rmse / baseline_rmse) if baseline_rmse > 0 else None,
        "bias_bp": float(np.mean(pred_bp - true_bp)),
    }


def binary_metrics(actual_up: np.ndarray, predicted_up: np.ndarray) -> dict:
    tp = int(np.count_nonzero(actual_up & predicted_up))
    tn = int(np.count_nonzero(~actual_up & ~predicted_up))
    fp = int(np.count_nonzero(~actual_up & predicted_up))
    fn = int(np.count_nonzero(actual_up & ~predicted_up))
    n = tp + tn + fp + fn
    precision = tp / (tp + fp) if tp + fp else 0.0
    recall = tp / (tp + fn) if tp + fn else 0.0
    return {
        "accuracy": (tp + tn) / n if n else None,
        "precision_up": precision,
        "recall_up": recall,
        "f1_up": 2 * precision * recall / (precision + recall) if precision + recall else 0.0,
        "true_positive": tp,
        "true_negative": tn,
        "false_positive": fp,
        "false_negative": fn,
    }


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--dataset", type=Path, default=DEFAULT_DATASET)
    parser.add_argument("--output", type=Path, default=DEFAULT_OUTPUT)
    args = parser.parse_args()

    frame = pd.read_parquet(args.dataset)
    if "timestamp" not in frame:
        raise ValueError("Dataset must contain timestamp")
    frame = frame.sort_values("timestamp").dropna().reset_index(drop=True)
    n_rows = len(frame)
    split_train = int(n_rows * TRAIN_FRACTION)
    split_validation = int(n_rows * (1 - 0.15))
    train_end = split_train - PURGE_GAP_ROWS
    validation_end = split_validation - PURGE_GAP_ROWS
    train = frame.iloc[:train_end]
    validation = frame.iloc[split_train:validation_end]
    test = frame.iloc[split_validation:]
    if min(len(train), len(validation), len(test)) <= 0:
        raise ValueError("Dataset is too small for the configured chronological split")
    if not (train.timestamp.max() < validation.timestamp.min() < validation.timestamp.max() < test.timestamp.min()):
        raise ValueError("Chronological split boundaries are not strictly ordered")

    specs = json.loads(CONFIG_PATH.read_text(encoding="utf-8"))
    rows: list[dict] = []
    scalers: dict[str, dict] = {}  # model name -> which scalers were applied
    for spec in specs:
        spec["weights"] = str(ROOT / spec["weights"])  # absolute path to the checkpoint
        model = LoadedModel(spec)  # also reorders spec features/targets to training order
        name = model.name
        feature_names, target_names = model.spec["features"], model.spec["targets"]
        scalers[name] = {"x": model.x_scaler is not None, "y": model.y_scaler is not None}

        missing = (set(feature_names) | set(target_names)) - set(frame.columns)
        if missing:
            raise ValueError(f"{name}: dataset is missing columns: {', '.join(sorted(missing))}")
        if any(column.startswith("target_") for column in feature_names):
            raise ValueError(f"{name}: a target column is included as an input feature")

        x_test = torch.as_tensor(test[feature_names].to_numpy(dtype=np.float32, copy=True))
        # x scaling -> network -> inverse y scaling -> activation
        predictions = model.predict(x_test)

        for index, target_name in enumerate(target_names):
            y_test = test[target_name].to_numpy(dtype=np.float64)
            y_train = train[target_name].to_numpy(dtype=np.float64)
            y_hat = predictions[:, index].astype(np.float64)
            finite = np.isfinite(y_test) & np.isfinite(y_hat)
            y_test, y_hat = y_test[finite], y_hat[finite]
            row = {"model": name, "kind": model.kind, "target": target_name,
                   "horizon_min": horizon_of(target_name)}

            if model.kind == "direction":
                # negative labels mean signed targets (up > 0), otherwise 0/1 labels (up > 0.5)
                signed = bool(np.nanmin(y_train) < 0)
                # if signed and model.spec.get("activation") == "sigmoid":
                #     raise ValueError(f"{name}: sigmoid output does not match signed labels")
                threshold = 0.0 if signed else 0.5
                # signed labels: 0 is neutral and excluded
                keep = y_test != 0 if signed else np.ones(len(y_test), dtype=bool)
                actual_up = y_test[keep] > threshold
                # predicted_up = y_hat[keep] > threshold
                # predictions mapped to 0..1 split at 0.5; raw outputs split like the labels
                unit_output = model.spec.get("activation") in ("sigmoid", "tanh_to_unit")
                predicted_up = y_hat[keep] > (0.5 if unit_output else threshold)
                train_labels = y_train[y_train != 0] if signed else y_train
                # baseline: always predict the majority direction of the train split
                majority_up = bool(np.mean(train_labels > threshold) >= 0.5)
                row.update({
                    "n_test": int(len(actual_up)),
                    "n_test_neutral_excluded": int(len(y_test) - len(actual_up)),
                    "metrics": binary_metrics(actual_up, predicted_up),
                    "baseline": binary_metrics(actual_up, np.full(len(actual_up), majority_up)),
                })
            else:
                # return / volatility / mfe / mae: errors in bp against the train mean
                row.update({"n_test": int(len(y_test)), "unit": "bp",
                            "metrics": regression_metrics(y_test, y_hat, y_train)})
            rows.append(row)

    report = {
        "report_version": 1,
        "generated_at_utc": datetime.now(timezone.utc).isoformat().replace("+00:00", "Z"),
        "dataset": {
            "name": args.dataset.name,
            "sha256": sha256_file(args.dataset),
            "rows_after_dropna": n_rows,
        },
        "protocol": {
            "split": "chronological 70% train / 15% validation / 15% test",
            "purge_gap_rows": PURGE_GAP_ROWS,
            "train": {"n": len(train), "start_utc": iso_utc(train.timestamp.min()), "end_utc": iso_utc(train.timestamp.max())},
            "validation": {"n": len(validation), "start_utc": iso_utc(validation.timestamp.min()), "end_utc": iso_utc(validation.timestamp.max())},
            "test": {"n": len(test), "start_utc": iso_utc(test.timestamp.min()), "end_utc": iso_utc(test.timestamp.max())},
            "feature_transform": scalers,  # actual x/y scaler use per model
            "feature_target_separation": "verified; no target_* columns are configured as model inputs",
            "regression_baseline": "constant mean of each target computed on the train split only",
            "direction_baseline": "majority non-neutral direction computed on the train split only",
            "test_used_for_gradient_updates": False,
            "test_used_for_normalization": False,
            "test_selection_caveat": "Training notebook contains logged test metrics while comparing configurations/thresholds. Treat this as a retrospective holdout report, not a fully untouched confirmatory test; use a later locked period for that claim.",
        },
        "models": [
            {"name": spec["name"], "kind": spec["kind"], "targets": spec["targets"],
             "weights_sha256": sha256_file(ROOT / spec["weights"])}
            for spec in specs
        ],
        "results": rows,
    }
    args.output.parent.mkdir(parents=True, exist_ok=True)
    args.output.write_text(json.dumps(report, indent=2, allow_nan=False) + "\n", encoding="utf-8")
    print(f"Wrote {len(rows)} target-horizon metric rows to {args.output}")
    print(f"Test period: {report['protocol']['test']['start_utc']} .. {report['protocol']['test']['end_utc']} ({len(test)} rows)")


if __name__ == "__main__":
    main()
