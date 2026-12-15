import torch
from torch import nn


class BinaryModel(nn.Module):
    def __init__(self, input_features, output_features):
        super(BinaryModel, self).__init__()
        self.linear = nn.Linear(input_features, output_features)

    def forward(self, x):
        return torch.tanh(self.linear(x))
