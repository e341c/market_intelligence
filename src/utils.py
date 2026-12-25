import re
from datetime import datetime

# Visualization
import altair  # Interactive plotting library
import matplotlib.pyplot as plt
import numpy as np
import pandas as pd


def sharpe_annualization_factor(interval: str,
                                trading_days_per_year: int = 365,
                                trading_hours_per_day: float = 24) -> float:
    """
    Compute annualization factor (sqrt of periods per year) given a return interval.
    
    interval : str
        Frequency string like '1d', '1h', '30m', '15s'.
    trading_days_per_year : int
        Number of trading days in a year (default 252).
    trading_hours_per_day : float
        Number of trading hours in a trading day (default 6.5).
        
    Returns
    -------
    float : annualization factor
    """
    match = re.match(r"(\d+)([dhms])", interval.lower())
    if not match:
        raise ValueError("Interval must be like '1d', '2h', '15m', '30s'")
    
    value, unit = int(match.group(1)), match.group(2)
    
    # periods per year
    if unit == 'd':
        periods = trading_days_per_year / value
    elif unit == 'h':
        periods = trading_days_per_year * (trading_hours_per_day / value)
    elif unit == 'm':
        periods = trading_days_per_year * (trading_hours_per_day * 60 / value)
    elif unit == 's':
        periods = trading_days_per_year * (trading_hours_per_day * 3600 / value)
    else:
        raise ValueError(f"Unsupported unit: {unit}")
    
    return np.sqrt(periods)


def plot_dyn_timeseries(ts: pd.DataFrame, sym: str, col: str, time_interval: str ):
    return altair.Chart(ts).mark_line(tooltip=True).encode(
        x="timestamp",
        y=col
    ).properties(
        width=800,
        height=400,
        title=f"{sym} {time_interval} {col}"
    ).configure_scale(zero=False).add_selection(
        altair.selection_interval(bind='scales', encodings=['x']),  # Only zoom x-axis
        altair.selection_interval(bind='scales', encodings=['y'])   # Only zoom y-axis
    )    


def to_utc(values):
    """
    Привести время к UTC.

    Поддерживает:
    - datetime / pd.Timestamp
    - ISO-строки
    - pd.Series
    - pd.DatetimeIndex
    - Unix timestamps: seconds / milliseconds / microseconds / nanoseconds

    Naive datetime интерпретируется как UTC.

    Возвращаемый тип:
    - scalar -> pd.Timestamp
    - Series -> datetime64[ns, UTC] Series
    - DatetimeIndex -> DatetimeIndex с UTC
    """

    def detect_unit(values: pd.Series) -> str:
        numeric = pd.to_numeric(values, errors="coerce").dropna()

        if numeric.empty:
            raise ValueError("Cannot detect Unix timestamp unit")

        magnitude = numeric.abs().median()

        if magnitude < 1e11:
            return "s"
        elif magnitude < 1e14:
            return "ms"
        elif magnitude < 1e17:
            return "us"
        else:
            return "ns"

    # --- Scalar ---
    if isinstance(values, (datetime, pd.Timestamp)):
        return pd.Timestamp(values).tz_localize(None).tz_localize("UTC") \
            if pd.Timestamp(values).tzinfo is None \
            else pd.Timestamp(values).tz_convert("UTC")

    if isinstance(values, str):
        return pd.to_datetime(values, utc=True, errors="raise")

    if np.isscalar(values):
        if isinstance(values, (int, float, np.integer, np.floating)):
            numeric = pd.Series([values])
            unit = detect_unit(numeric)
            return pd.to_datetime(values, unit=unit, utc=True)

        return pd.to_datetime(values, utc=True, errors="raise")

    # --- DatetimeIndex ---
    if isinstance(values, pd.DatetimeIndex):
        return pd.to_datetime(values, utc=True)

    # --- Series ---
    is_series = isinstance(values, pd.Series)
    series = values if is_series else pd.Series(values)

    if pd.api.types.is_datetime64_any_dtype(series.dtype):
        result = pd.to_datetime(series, utc=True, errors="coerce")

    else:
        numeric = pd.to_numeric(series, errors="coerce")

        if numeric.notna().mean() > 0.9:
            unit = detect_unit(numeric)

            result = pd.to_datetime(
                numeric,
                unit=unit,
                utc=True,
                errors="coerce",
            )
        else:
            result = pd.to_datetime(
                series,
                utc=True,
                errors="coerce",
            )

    if is_series:
        result.index = series.index
        result.name = series.name
        return result

    return pd.DatetimeIndex(result)



def to_unix_seconds(values) -> pd.Series:
    """
    Преобразовать datetime Series или DatetimeIndex
    в Unix timestamp (целые секунды).
    """
    if isinstance(values, pd.Series):
        timestamps = pd.to_datetime(values, utc=True)
        return timestamps.astype("int64") // 10**9

    timestamps = pd.DatetimeIndex(
        pd.to_datetime(values, utc=True)
    )

    return pd.Series(
        timestamps.astype("int64") // 10**9,
        index=getattr(values, "index", None),
    )


def plot_column(df: pd.DataFrame, col_name: str, figsize=(15, 6),
                title=None, xlabel='Index', ylabel=None):
    """
    Рисует линейный график одного столбца pandas DataFrame через matplotlib.

    df       - pandas DataFrame с данными
    col_name - имя столбца, который нужно отобразить
    figsize  - размер фигуры (ширина, высота) в дюймах
    title    - заголовок графика (по умолчанию имя столбца)
    xlabel   - подпись оси X
    ylabel   - подпись оси Y (по умолчанию имя столбца)
    """
    # Если заголовок не задан, используем имя столбца
    if title is None:
        title = col_name
    # Если подпись оси Y не задана, тоже используем имя столбца
    if ylabel is None:
        ylabel = col_name

    # Создаём фигуру и оси заданного размера
    fig, ax = plt.subplots(figsize=figsize)

    # Линия значений столбца; по оси X идёт индекс DataFrame
    ax.plot(df.index, df[col_name])

    # Оформление: заголовок, подписи осей, сетка
    ax.set_title(title)
    ax.set_xlabel(xlabel)
    ax.set_ylabel(ylabel)
    ax.grid(True, alpha=0.3)

    # Подгоняем отступы, чтобы подписи не обрезались
    fig.tight_layout()
    return fig, ax


import numpy as np
import pandas as pd
import torch
import matplotlib.pyplot as plt

# ============================================================
# КОНСТАНТЫ
# ============================================================

# Малая константа, чтобы не делить на ноль и не брать log(0)
EPS = 1e-12

# Размер батча при инференсе (ограничивает память GPU)
BATCH_SIZE = 8192

# Устройство, на котором считается модель
DEVICE = torch.device('cuda' if torch.cuda.is_available() else 'cpu')

# Порог "попадания": прогноз считается верным, если min(y_hat, y) / max(y_hat, y) >= THRESHOLD
# 0.5 значит "прогноз отличается от факта не более чем в 2 раза"
THRESHOLD = 0.7

# Шаг equity за промах: -THRESHOLD / (1 - THRESHOLD)
# Для порога p кривая в среднем плоская при hit rate = p: p * (+1) + (1 - p) * MISS_PENALTY = 0
HIT_REWARD = 1.0
MISS_PENALTY = -THRESHOLD / (1.0 - THRESHOLD)

# Окно (в строках) для скользящих величин на графиках
WINDOW = 200

# На сколько равных частей делить выборку, чтобы увидеть деградацию во времени
N_CHUNKS = 5

# Нижняя граница значений волатильности: защита от log(0) и log(отрицательного)
FLOOR = 1e-8

# ============================================================
# ФУНКЦИИ
# ============================================================

# Lower bound for forecasts: ratio/log metrics break on values <= 0; targets are ~1e-3, so 1e-6 is far below the real range
Y_FLOOR = 1e-6


def predict(model, X, batch_size=BATCH_SIZE, y_scaler=None):
    """Computes model forecasts in batches and returns a numpy array of shape (N, n_targets).
    If y_scaler is given (the scaler fit on y_train), the output is converted back to
    ORIGINAL volatility units; otherwise the raw model output is returned."""
    # Switch off dropout / batchnorm updates
    model.eval()
    outputs = []
    # no_grad: no gradient graph, saves memory and time
    with torch.no_grad():
        for i in range(0, len(X), batch_size):
            xb = X[i:i + batch_size].to(DEVICE)
            outputs.append(model(xb).detach().cpu())
    z = torch.cat(outputs)                              # model output, (N, n_targets), scaled y

    if y_scaler is not None:
        # The scaler is affine: z = a*y + b, so b = transform(0) and a = transform(1) - transform(0)
        zeros = torch.zeros(1, z.shape[-1])
        b = y_scaler.transform(zeros)                   # offset: -mean_train / std_train
        a = y_scaler.transform(zeros + 1.0) - b         # slope: 1 / std_train
        z = (z - b) / a                                 # inverse: y = (z - b) / a, original units
        # Clamp so log/ratio metrics stay defined (a linear model can output values <= 0)
        z = z.clamp(min=Y_FLOOR)
    return z.numpy()


def ratio_score(y_hat, y):
    """Score в [0, 1]: min(y_hat, y) / max(y_hat, y). 1 = точное попадание, 0.5 = ошибка в 2 раза."""
    y_hat = np.asarray(y_hat, dtype=np.float64)
    y = np.asarray(y, dtype=np.float64)
    return np.minimum(y_hat, y) / (np.maximum(y_hat, y) + EPS)


def log_ratio(y_hat, y):
    """Знаковая лог-ошибка log(y_hat / y). Отрицательные и нулевые прогнозы обрезаются до FLOOR,
    поэтому они дают большой, но конечный штраф вместо NaN."""
    y_hat = np.asarray(y_hat, dtype=np.float64)
    y = np.asarray(y, dtype=np.float64)
    # Обрезка снизу: log определён только для положительных значений
    return np.log(np.maximum(y_hat, FLOOR) / np.maximum(y, FLOOR))


def equity_curve(hit):
    """Кривая score equity: накопленная сумма шагов (+1 за попадание, MISS_PENALTY за промах)."""
    # Шаг по каждой строке
    step = np.where(hit == 1, HIT_REWARD, MISS_PENALTY)
    # Накопленная сумма шагов
    return np.cumsum(step)


def hit_rate_ci(hit, step):
    """Hit rate на неперекрывающихся строках и 95% доверительный интервал.
    step = горизонт таргета: берём каждую step-ю строку, чтобы окна таргета не пересекались."""
    # Прореженная выборка (почти независимые наблюдения)
    sub = np.asarray(hit)[::step]
    n = len(sub)
    # Доля попаданий p
    p = sub.mean()
    # Стандартная ошибка доли: sqrt(p * (1 - p) / n); 95% интервал = ± 1.96 * se
    se = np.sqrt(p * (1 - p) / max(n, 1))
    return p * 100, 1.96 * se * 100, n


def regression_metrics(y_hat, y):
    """Набор метрик для одного прогноза против факта. Возвращает словарь."""
    y_hat = np.asarray(y_hat, dtype=np.float64)
    y = np.asarray(y, dtype=np.float64)

    # MAE = mean(|y_hat - y|): средняя абсолютная ошибка в единицах волатильности
    mae = np.mean(np.abs(y_hat - y))
    # RMSE = sqrt(mean((y_hat - y)^2)): сильнее штрафует большие промахи
    rmse = np.sqrt(np.mean((y_hat - y) ** 2))
    # R^2 = 1 - SS_res / SS_tot: доля объяснённой дисперсии (< 0 значит хуже, чем константа-среднее)
    ss_res = np.sum((y - y_hat) ** 2)
    ss_tot = np.sum((y - y.mean()) ** 2)
    r2 = 1.0 - ss_res / (ss_tot + EPS)

    # Лог-ошибка по строкам: log(y_hat / y)
    lr = log_ratio(y_hat, y)
    # LogMAE = mean(|log(y_hat / y)|): средняя ошибка в "разах" (0.3 ≈ ошибка в e^0.3 ≈ 1.35 раза)
    log_mae = np.mean(np.abs(lr))
    # Смещение = median(log(y_hat / y)): < 0 систематическое занижение, > 0 завышение
    log_bias = np.median(lr)

    # Hit = score >= THRESHOLD
    hit = (ratio_score(y_hat, y) >= THRESHOLD).astype(int)

    # Spearman = корреляция рангов y_hat и y: умеет ли модель хотя бы упорядочивать периоды по волатильности
    # Spearman = корреляция Пирсона по рангам; если прогноз константа, корреляция не определена -> NaN без предупреждения
    if np.ptp(y_hat) == 0 or np.ptp(y) == 0:
        spearman = np.nan
    else:
        spearman = np.corrcoef(pd.Series(y_hat).rank(), pd.Series(y).rank())[0, 1]

    # Доля прогнозов <= 0: для волатильности это невозможные значения (признак сломанной модели)
    neg_share = np.mean(y_hat <= 0) * 100

    return {
        'MAE': mae, 'RMSE': rmse, 'R2': r2,
        'LogMAE': log_mae, 'LogBias': log_bias,
        'Spearman': spearman, 'Hit%': hit.mean() * 100,
    }


def evaluate_split(model, X, y, df, split_name, train_median, target, baseline_feature, horizon, y_scaler):
    """Оценка модели на одной выборке (val или test).
    Возвращает: summary - таблицу метрик, details - словарь {таргет: DataFrame для графиков}."""
    # Предсказания и факт: (N, 4) numpy
    y_hat_all = predict(model, X, y_scaler=y_scaler)
    y_all = y.detach().cpu().numpy()

    rows = []       # строки итоговой таблицы
    details = {}    # данные для графиков по каждому таргету

    for j, t in enumerate(target):
        y_hat = y_hat_all[:, j]                          # прогноз модели по таргету j
        y_true = y_all[:, j]                             # факт по таргету j
        base = df[baseline_feature[t]].to_numpy()        # бейзлайн: прошлая волатильность за тот же горизонт
        const = np.full_like(y_true, train_median[j])    # бейзлайн: константа = медиана y на train

        # Метрики для трёх "прогнозистов" на одних и тех же строках
        preds = {'model': y_hat, 'persist': base, 'const': const}
        metrics = {name: regression_metrics(p, y_true) for name, p in preds.items()}

        # Spearman для постоянного прогноза не определён (std = 0, все ранги равны).
        # Ставим 0.0: у константы нет ранговой информации о таргете, т.е. связь нулевая
        for name, p in preds.items():
            # Константный прогноз: Spearman не определён, проверяем размах значений вместо точного std == 0
            if np.ptp(p) < 1e-12:
                metrics[name]['Spearman'] = 0.0
            # if np.std(p) == 0:
            #     metrics[name]['Spearman'] = 0.0

        # Hit-флаги для каждого прогнозиста
        hits = {name: (ratio_score(p, y_true) >= THRESHOLD).astype(int) for name, p in preds.items()}

        # LogMAE каждого прогнозиста (чем меньше, тем лучше)
        lm = {name: metrics[name]['LogMAE'] for name in preds}

        # Skill каждого прогнозиста относительно каждого бейзлайна:
        # skill = 1 - LogMAE_who / LogMAE_baseline; > 0 лучше бейзлайна, <= 0 не лучше
        skill_persist = {name: 1.0 - lm[name] / (lm['persist'] + EPS) for name in preds}
        skill_const = {name: 1.0 - lm[name] / (lm['const'] + EPS) for name in preds}
        # Бейзлайн относительно самого себя равен 0 по определению (EPS даёт лишь шум)
        skill_persist['persist'] = 0.0
        skill_const['const'] = 0.0

        for name in preds:
            # Hit rate на неперекрывающихся строках с доверительным интервалом
            p, ci, n_ind = hit_rate_ci(hits[name], horizon[t])
            row = {'split': split_name, 'target': t, 'who': name, **metrics[name],
                    'Hit_indep%': p, 'CI95±': ci, 'N_indep': n_ind}
            # Skill теперь заполнен для всех строк, NaN не остаётся
            row['Skill_vs_persist'] = skill_persist[name]
            row['Skill_vs_const'] = skill_const[name]
            rows.append(row)

        # Данные для графиков
        d = pd.DataFrame({'y': y_true, 'y_hat': y_hat, 'persist': base})
        d['hit_model'] = hits['model']
        d['hit_persist'] = hits['persist']
        d['equity_model'] = equity_curve(hits['model'])
        d['equity_persist'] = equity_curve(hits['persist'])
        # Знаковая лог-ошибка модели и её скользящая медиана (смещение во времени)
        d['log_ratio'] = log_ratio(y_hat, y_true)
        d['bias_roll'] = d['log_ratio'].rolling(WINDOW, min_periods=1).median()
        # Скользящий hit rate в %: mean(hit за WINDOW строк) * 100
        d['hit_roll'] = d['hit_model'].rolling(WINDOW, min_periods=1).mean() * 100
        # Номер части выборки (0..N_CHUNKS-1) для анализа деградации
        d['chunk'] = np.arange(len(d)) * N_CHUNKS // len(d)
        details[t] = d

    return pd.DataFrame(rows), details


def chunk_report(details):
    """Hit rate модели и бейзлайна по частям выборки: показывает, где именно деградация."""
    out = {}
    for t, d in details.items():
        # Среднее hit-флагов в каждой части * 100
        out[t + ' model'] = d.groupby('chunk')['hit_model'].mean() * 100
        out[t + ' persist'] = d.groupby('chunk')['hit_persist'].mean() * 100
    return pd.DataFrame(out).T.round(1)


def plot_details(details, split_name):
    """Графики по каждому таргету: (1) y / y_hat / бейзлайн, (2) score equity, (3) смещение и hit rate."""
    for t, d in details.items():
        fig, axes = plt.subplots(3, 1, figsize=(13, 9), sharex=True)
        fig.suptitle(f'{split_name}: {t}')

        # (1) Факт, прогноз и бейзлайн; лог-шкала, т.к. волатильность положительна и ошибка мультипликативна
        axes[0].plot(d['y'].values, label='y (факт)', lw=0.8)
        axes[0].plot(d['y_hat'].values, label='y_hat (модель)', lw=0.8)
        axes[0].plot(d['persist'].values, label='persist (прошлая vol)', lw=0.8, alpha=0.6)
        axes[0].set_yscale('log')
        axes[0].legend(loc='upper right')
        axes[0].set_ylabel('volatility (log)')

        # (2) Score equity: рост = hit rate выше порога, падение = ниже; линия 0 = старт
        axes[1].plot(d['equity_model'].values, label='модель')
        axes[1].plot(d['equity_persist'].values, label='persist')
        axes[1].axhline(0, color='gray', lw=0.8)
        axes[1].legend(loc='upper left')
        axes[1].set_ylabel('score equity')

        # (3) Смещение модели: median(log(y_hat / y)) за WINDOW строк; 0 = без смещения, < 0 занижение
        axes[2].plot(d['bias_roll'].values, color='tab:red', label='median log(y_hat / y)')
        axes[2].axhline(0, color='gray', lw=0.8)
        axes[2].set_ylabel('log bias')
        # Вторая ось: скользящий hit rate модели в %, пунктир = порог целевого hit rate (50%)
        ax2 = axes[2].twinx()
        ax2.plot(d['hit_roll'].values, color='tab:green', alpha=0.5, label='hit rate %')
        ax2.axhline(50, color='green', ls='--', lw=0.8)
        ax2.set_ylabel('hit rate %')
        axes[2].set_xlabel('row')

        plt.tight_layout()
        plt.show()


import numpy as np
import pandas as pd


def feature_target_correlation(df, features: list[str], target: str, n_chunks: int = 5) -> pd.DataFrame:
    """
    Ranks features by their correlation with one target.

    df       - TRAIN dataframe, rows sorted by time
    features - names of the feature columns
    target   - name of the target column
    n_chunks - number of consecutive time blocks for the stability check

    Returns a table indexed by feature name, strongest |spearman| first.
    """
    # Feature matrix, shape (N, num_features)
    x = pd.DataFrame(df[features].to_numpy(), columns=features, dtype=float)
    # Target vector, shape (N,)
    y = pd.Series(df[[target]].to_numpy().ravel(), dtype=float)

    # Pearson (linear relation): r = cov(x, y) / (std(x) * std(y))
    pearson = x.corrwith(y)

    # Spearman (monotonic relation, robust to outliers): Pearson of the ranks
    spearman = x.rank().corrwith(y.rank())

    # Spearman of |x|: finds "large move in either direction" relations, typical for volatility
    abs_spearman = x.abs().rank().corrwith(y.rank())

    # Row indices of n_chunks consecutive time blocks
    chunks = np.array_split(np.arange(len(x)), n_chunks)

    # Spearman inside every block, shape (num_features, n_chunks)
    by_chunk = pd.DataFrame(
        {i: x.iloc[idx].rank().corrwith(y.iloc[idx].rank()) for i, idx in enumerate(chunks)}
    )

    # Share of blocks whose sign matches the sign on the whole data: count(match) / n_chunks
    same_sign = np.sign(by_chunk).eq(np.sign(spearman), axis=0).mean(axis=1)

    # Weakest block: min_i |spearman_i|
    weakest = by_chunk.abs().min(axis=1)

    table = pd.DataFrame(
        {
            "pearson": pearson,
            "spearman": spearman,
            "abs_spearman": abs_spearman,
            "same_sign": same_sign,
            "weakest_chunk": weakest,
        }
    )

    # Strongest first; constant features give NaN and go to the bottom
    return table.sort_values("spearman", key=np.abs, ascending=False, na_position="last")