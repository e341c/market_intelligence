"""Linear baseline (ridge regression) on the v2 features and target, for a fair comparison."""
import numpy as np

from src.features.v2 import FEATURES_V2
from src.labels.targets_v2 import expected_move

RIDGE = 10.0  # L2 penalty on standardised weights


def fit_predict(train, validation, test, h):
    """Return (validation score, test score) as expected simple returns."""
    x = train[FEATURES_V2].to_numpy(float)
    mean, std = x.mean(0), x.std(0)
    std[std < 1e-12] = 1.0
    z = (x - mean) / std
    y = train[f"target_volret_{h}m"].to_numpy(float)
    # w = (Z'Z + lambda*I)^-1 Z'(y - mean(y)); intercept = mean(y)
    w = np.linalg.solve(z.T @ z + RIDGE * np.eye(z.shape[1]), z.T @ (y - y.mean()))
    out = []
    for part in (validation, test):
        pred = (part[FEATURES_V2].to_numpy(float) - mean) / std @ w + y.mean()
        out.append(pred * expected_move(part, h))     # scaled units -> return
    return tuple(out)
