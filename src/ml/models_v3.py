"""Model v3: trade what you train on. Two classifiers: P(move > cost) and P(move < -cost)."""
from src.features.v2 import FEATURES_V2
from src.ml import config
from src.ml.models_v2 import PARAMS, fit_booster

CLASS_PARAMS = {**PARAMS, "objective": "binary"}


def fit_predict(train, validation, test, h):
    """Score = P(up beyond cost) - P(down beyond cost), in [-1, 1]."""
    column = f"target_ret2_{h}m"
    scores = [0.0, 0.0]
    for sign in (1, -1):  # +1: long opportunity, -1: short opportunity
        y_train = (sign * train[column] > config.COST_THRESHOLD).astype(int)
        y_valid = (sign * validation[column] > config.COST_THRESHOLD).astype(int)
        model = fit_booster(CLASS_PARAMS, train, validation, y_train, y_valid)
        for i, part in enumerate((validation, test)):
            scores[i] = scores[i] + sign * model.predict(part[FEATURES_V2])
    return tuple(scores)
