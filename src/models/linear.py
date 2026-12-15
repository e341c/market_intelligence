from torch import nn


class LinearModel(nn.Module):
    def __init__(self, input_features, output_features):
        super(LinearModel, self).__init__()
        self.linear = nn.Linear(input_features, output_features)

    def forward(self, x):
        return self.linear(x)
