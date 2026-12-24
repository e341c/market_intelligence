import torch
from torch import nn


class TorchStandardScaler(nn.Module):
    """Per-feature z-score scaler: z = (x - mean) / std.

    Statistics are stored as buffers, so they follow .to(device) and
    are saved/loaded with state_dict().
    """

    def __init__(self, num_features: int, eps: float = 1e-8):
        super().__init__()
        self.eps = eps  # threshold below which a feature is treated as constant

        # Per-feature mean, shape (num_features,); defaults make an unfitted scaler a no-op
        self.register_buffer("mean", torch.zeros(num_features))
        # Per-feature std, shape (num_features,)
        self.register_buffer("std", torch.ones(num_features))
        # Flag: becomes True after fit(); saved in state_dict so loaded scalers count as fitted
        self.register_buffer("fitted", torch.tensor(False))

    @torch.no_grad()  # statistics are constants, no autograd graph needed
    def fit(self, x: torch.Tensor):
        """Compute mean and std over all dims except the last (feature) dim.

        Works for (n, f) and for (batch, time, f) input.
        """
        flat = x.reshape(-1, x.shape[-1])      # merge leading dims -> (N, f)
        mean = flat.mean(dim=0)                # mean_j = (1/N) * sum_i x_ij
        std = flat.std(dim=0, correction=0)    # std_j = sqrt((1/N) * sum_i (x_ij - mean_j)^2)
        std = torch.where(std < self.eps, torch.ones_like(std), std)  # constant feature -> std = 1, avoids huge values

        self.mean.copy_(mean)                  # copy_ keeps the buffer (dtype/device) intact
        self.std.copy_(std)
        self.fitted.fill_(True)
        return self

    def transform(self, x: torch.Tensor):
        """z_ij = (x_ij - mean_j) / std_j, broadcast over the last dim."""
        if not self.fitted:
            raise RuntimeError("Scaler is not fitted. Call fit() first.")
        return (x - self.mean) / self.std

    def inverse_transform(self, z: torch.Tensor):
        """x_ij = z_ij * std_j + mean_j, undoes transform()."""
        if not self.fitted:
            raise RuntimeError("Scaler is not fitted. Call fit() first.")
        return z * self.std + self.mean

    def forward(self, x: torch.Tensor):
        """Lets the scaler be used as a layer inside nn.Sequential."""
        return self.transform(x)
