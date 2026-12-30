"""Train all folds outside Jupyter and save the results."""
from pathlib import Path

from src.ml.data_v2 import load_v2                  # load the saved v2 dataset
from src.ml.walk_forward import run, summarise      # training loop and report

OUT = Path(__file__).parent / "artifacts" / "walk_forward.csv"  # results file

results = run(load_v2())                            # retrain every model on every fold
OUT.parent.mkdir(exist_ok=True)                     # create artifacts/ if missing
results.to_csv(OUT, index=False)                    # one row per fold, model, horizon, split
print(summarise(results).round(3).to_string())      # pooled bps per trade = total bps / trades