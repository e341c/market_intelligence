"""Model v2: LightGBM regression of the volatility-scaled return."""
import lightgbm as lgb

from src.features.v2 import FEATURES_V2
from src.labels.targets_v2 import expected_move

PARAMS = {
    "objective": "huber", "learning_rate": 0.02, "num_leaves": 15, "max_depth": 4,  # shallow trees
    "min_data_in_leaf": 1000, "feature_fraction": 0.7, "bagging_fraction": 0.7,
    "bagging_freq": 1, "lambda_l2": 10.0, "verbosity": -1, "seed": 42,
}
ROUNDS, PATIENCE = 1500, 100  # max trees; stop after this many without validation improvement


def fit_booster(params, train, validation, y_train, y_validation):
    """Train LightGBM with early stopping on the validation block."""
    train_set = lgb.Dataset(train[FEATURES_V2], y_train)
    valid_set = lgb.Dataset(validation[FEATURES_V2], y_validation, reference=train_set)
    return lgb.train(params, train_set, ROUNDS, valid_sets=[valid_set],
                     callbacks=[lgb.early_stopping(PATIENCE, verbose=False)])


def fit_predict(train, validation, test, h):
    """Return (validation score, test score) as expected simple returns."""
    column = f"target_volret_{h}m"
    model = fit_booster(PARAMS, train, validation, train[column], validation[column])
    return tuple(model.predict(part[FEATURES_V2]) * expected_move(part, h) for part in (validation, test))
