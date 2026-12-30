"""Rolling retrain: train -> validation (stop + threshold) -> test on the next block, repeated."""
import numpy as np
import pandas as pd

from src.features.v2 import FEATURES_V2
from src.labels.targets_v2 import HORIZONS_V2
from src.ml import config, models_v1_baseline, models_v2, models_v3

MODELS = {"ridge": models_v1_baseline, "v2_lgbm": models_v2, "v3_classifier": models_v3}
TRAIN_DAYS, VALID_DAYS, TEST_DAYS = 90, 14, 14
HOLDOUT_DAYS = 27        # newest days are never touched here: keep them for the final check
QUANTILE = 0.95          # trade only scores above this quantile of validation |score|


def folds(df: pd.DataFrame, train_days=TRAIN_DAYS, valid_days=VALID_DAYS, test_days=TEST_DAYS,
          holdout_days=HOLDOUT_DAYS):
    """Yield (number, train, validation, test) by calendar time with a gap of max horizon."""
    time = df["timestamp"]
    day, gap = pd.Timedelta("1D"), pd.Timedelta(minutes=max(HORIZONS_V2))
    end = time.max() - holdout_days * day
    start, number = time.min(), 0
    while start + (train_days + valid_days + test_days) * day <= end:
        a = start + train_days * day     # train end
        b = a + valid_days * day         # validation end
        c = b + test_days * day          # test end
        yield (number, df[(time >= start) & (time < a - gap)],
               df[(time >= a) & (time < b - gap)], df[(time >= b) & (time < c - gap)])
        start, number = start + test_days * day, number + 1   # slide forward


def trade_returns(part: pd.DataFrame, score, threshold, h) -> np.ndarray:
    """Gross returns of non-overlapping trades, filled one minute after the signal."""
    minutes = part["timestamp"].dt.tz_localize(None).to_numpy().astype("datetime64[m]").astype(np.int64)
    future = part[f"target_ret2_{h}m"].to_numpy(float)
    gross, free_at = [], -1
    for i in np.flatnonzero((np.abs(score) >= threshold) & (score != 0)):
        j = i + 1                                             # fill row
        if j >= len(part) or minutes[j] != minutes[i] + 1 or minutes[j] < free_at:
            continue
        if np.isfinite(future[j]):
            gross.append(np.sign(score[i]) * future[j])
            free_at = minutes[j] + h                          # position closes h minutes later
    return np.array(gross)


def run(df: pd.DataFrame, horizons=HORIZONS_V2, models=MODELS, cost=config.COST_THRESHOLD, **fold_args):
    """One row per fold, model, horizon and split."""
    rows = []
    for number, train, validation, test in folds(df, **fold_args):
        for h in horizons:
            need = FEATURES_V2 + [f"target_ret2_{h}m", f"target_volret_{h}m"]
            tr, va, te = (p.dropna(subset=need) for p in (train, validation, test))
            if min(len(tr), len(va), len(te)) < 500:
                continue
            for name, module in models.items():
                score_va, score_te = module.fit_predict(tr, va, te, h)
                threshold = np.quantile(np.abs(score_va), QUANTILE)   # fixed on validation
                for split, part, score in (("validation", va, score_va), ("test", te, score_te)):
                    gross = trade_returns(part, score, threshold, h)
                    y = part[f"target_ret2_{h}m"]
                    rows.append({"fold": number, "model": name, "h": h, "split": split,
                                 "ic": np.corrcoef(score, y)[0, 1], "trades": len(gross),
                                 "gross_sum_bps": gross.sum() * 1e4,
                                 "net_sum_bps": (gross - cost).sum() * 1e4})
        print(f"fold {number} done")
    if not rows:
        raise ValueError("not enough history for one fold: lower TRAIN_DAYS / VALID_DAYS / TEST_DAYS")
    return pd.DataFrame(rows)


def summarise(results: pd.DataFrame) -> pd.DataFrame:
    """Pool all folds: bps per trade = total bps / total trades."""
    g = results.groupby(["model", "h", "split"])
    out = g[["trades", "gross_sum_bps", "net_sum_bps"]].sum()
    out["gross_bps"] = out["gross_sum_bps"] / out["trades"].replace(0, np.nan)
    out["net_bps"] = out["net_sum_bps"] / out["trades"].replace(0, np.nan)
    out["mean_ic"] = g["ic"].mean()
    out["folds_positive"] = g["net_sum_bps"].apply(lambda s: f"{(s > 0).sum()}/{len(s)}")  # stability
    return out[["trades", "gross_bps", "net_bps", "mean_ic", "folds_positive"]]
