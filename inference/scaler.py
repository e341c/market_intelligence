import importlib

import numpy as np
import torch


def import_class(path: str):
    """Returns a class by its "module.path:ClassName" string, as written in model.json."""
    module_name, class_name = path.split(":")
    return getattr(importlib.import_module(module_name), class_name)


def load_scaler(spec: dict, ckpt: dict, key: str, num_features: int):
    """
    Builds the scaler "x_scaler" or "y_scaler".
    Returns None if this model was trained without it.
    model.json and the checkpoint must agree, otherwise predictions would be silently wrong.
    """
    class_path = spec.get(key)   # "module:Class", null or absent
    state = ckpt.get(key)        # train mean/std saved with the model

    if class_path is None:
        if state is not None:
            raise ValueError(f"{spec['name']}: checkpoint has {key}, but model.json does not declare it")
        return None
    if state is None:
        raise ValueError(f"{spec['name']}: model.json declares {key}, but checkpoint has none")

    scaler = import_class(class_path)(num_features=num_features)  # empty object of the right shape
    scaler.load_state_dict(state)                                 # restore train statistics
    return scaler.eval()


def load_artifacts(spec: dict):
    """Loads the network and its optional scalers for one model.json entry. Returns (net, x_scaler, y_scaler)."""
    ckpt = torch.load(spec["weights"], map_location="cpu", weights_only=True)
    if "model" not in ckpt:
        ckpt = {"model": ckpt}  # old format: the file is a bare state_dict without scalers

    # column order must be the same as in training
    for key in ("features", "targets"):
        if key in ckpt and list(ckpt[key]) != list(spec[key]):
            raise ValueError(f"{spec['name']}: {key} in model.json differ from the checkpoint")

    n_in = len(spec["features"])   # number of input columns
    n_out = len(spec["targets"])   # number of predicted horizons

    net = import_class(spec["class"])(n_in, n_out)
    net.load_state_dict(ckpt["model"])
    net.eval()

    x_scaler = load_scaler(spec, ckpt, "x_scaler", n_in)
    y_scaler = load_scaler(spec, ckpt, "y_scaler", n_out)
    return net, x_scaler, y_scaler


@torch.no_grad()
def forward(model, X_raw: torch.Tensor) -> np.ndarray:
    """
    Raw features (N, n_features) -> predictions (N, n_targets).
    Each scaling step runs only if the model has that scaler.
    """
    # x_s = (x - x_mean) / x_std, or x unchanged
    X = model.x_scaler.transform(X_raw) if model.x_scaler is not None else X_raw
    y_hat = model.net(X)
    # y = y_hat * y_std + y_mean, or y_hat unchanged
    if model.y_scaler is not None:
        y_hat = model.y_scaler.inverse_transform(y_hat)
    # model-specific post-processing, applied in target units
    return model.activate(y_hat.cpu().numpy())
