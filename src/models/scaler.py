
import torch
from torch import nn


class TorchStandardScaler(nn.Module):
    def __init__(self, eps: float = 1e-8):
        super().__init__()
        self.eps = eps

        self.register_buffer("mean", torch.empty(0))
        self.register_buffer("std", torch.empty(0))

    def fit(self, x: torch.Tensor):
        self.mean = x.mean(dim=0)
        self.std = x.std(dim=0, unbiased=False).clamp(min=self.eps)
        return self

    def transform(self, x: torch.Tensor):
        return (x - self.mean) / self.std

    def inverse_transform(self, x: torch.Tensor):
        return x * self.std + self.mean

    def forward(self, x: torch.Tensor):
        return self.transform(x)
