from src.features.price import add_price_features
from src.features.time import add_time_features
from src.features.trade_flow import add_flow_features
from src.features.volatility import add_volatility_features
from src.features.volume import add_volume_features
from src.utils import to_utc

# Признаки, которые в минуту без сделок равны 0
FLOW_COLS = ["buy_volume", "sell_volume", "trade_count",
            "avg_trade_size", "max_trade_size", "volume_delta", "tfi"]


def build_features(ohlcv, trades):
    df = ohlcv.copy()

    # Единый ключ слияния: UTC-время, округлённое вниз до минуты
    df["timestamp"] = to_utc(df["timestamp"]).dt.floor("min")
    df = df.sort_values("timestamp").drop_duplicates("timestamp")

    df = add_price_features(df)
    df = add_volume_features(df)
    df = add_time_features(df)
    df = add_volatility_features(df)

    flow = trades.copy()
    if "bucket" not in flow.columns:
        flow = flow.rename_axis("bucket").reset_index()
    flow["timestamp"] = to_utc(flow["bucket"]).dt.floor("min")
    flow = flow.drop(columns=["bucket"]).drop_duplicates("timestamp")

    # --- Шаг 1: полная минутная сетка внутри периода, покрытого trades ---
    # Границы покрытия: первая и последняя минута, где есть сделки
    cover_start, cover_end = flow["timestamp"].min(), flow["timestamp"].max()

    # Сетка берётся из OHLCV, ограниченная периодом покрытия
    grid = df.loc[df["timestamp"].between(cover_start, cover_end),
                  ["timestamp", "volume"]]

    # Приводим flow к сетке; отсутствующие минуты получают NaN во всех колонках
    flow = grid[["timestamp"]].merge(flow, on="timestamp", how="left")

    # Флаг: была ли в эту минуту хоть одна сделка в trades
    flow["has_trades"] = flow["trade_count"].notna()

    # --- Шаг 2: "тихие" минуты (volume == 0) заполняем нулями ---
    quiet = (~flow["has_trades"]) & (grid["volume"].to_numpy() == 0)
    # Для отсутствующих сделок суммы и счётчики равны 0;
    # tfi = (buy - sell) / (buy + sell) даёт 0/0, поэтому берём нейтральное 0
    flow.loc[quiet, FLOW_COLS] = 0.0

    # Остальные пропуски (volume > 0, сделок нет) - настоящие дыры, остаются NaN.
    # Колонки rolling-признаков считаются уже на полной сетке (шаг 1)
    flow = add_flow_features(flow)

    df = df.merge(
        flow[["timestamp", "has_trades"] + FLOW_COLS +
             ["tfi_5m", "tfi_15m", "tfi_30m", "tfi_60m"]],
        on="timestamp",
        how="left",
    )

    # --- Шаг 3: флаг качества потока ---
    # flow_ok = True, если trade-flow признаки в этой строке достоверны:
    # минута внутри покрытия и значения не NaN
    df["flow_ok"] = df["trade_count"].notna()

    return df


# def build_features(ohlcv, trades):
#     df = ohlcv.copy()

#     # Parse timestamps with unit detection and floor to the minute,
#     # so both sides of the merge use the same key
#     df["timestamp"] = to_utc_timestamp(df["timestamp"]).dt.floor("min")
#     df = df.sort_values("timestamp").drop_duplicates("timestamp")

#     df = add_price_features(df)
#     df = add_volume_features(df)
#     df = add_time_features(df)
#     df = add_volatility_features(df)

#     flow = trades.copy()

#     # aggregate_trades returns the minute as the index -> move it into a column
#     if "bucket" not in flow.columns:
#         flow = flow.rename_axis("bucket").reset_index()

#     # Use the same parser and the same minute flooring as the OHLCV side
#     flow["timestamp"] = to_utc_timestamp(flow["bucket"]).dt.floor("min")
#     flow = flow.drop(columns=["bucket"])

#     flow = add_flow_features(flow)

#     df = df.merge(
#         flow[
#             [
#                 "timestamp", "buy_volume", "sell_volume", "trade_count",
#                 "avg_trade_size", "max_trade_size", "volume_delta",
#                 "tfi", "tfi_5m", "tfi_15m", "tfi_30m", "tfi_60m",
#             ]
#         ],
#         on="timestamp",
#         how="left",
#     )

#     return df

