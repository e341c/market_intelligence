// Страница FAQ: пояснения к метрикам, моделям, consensus-скору, симулятору и ограничениям.
// Контент перенесён из faq.html без изменения текста.
import type { Metadata } from 'next';
import Link from 'next/link';
import { Header } from '@/components/Header';
import './faq.css';

export const metadata: Metadata = {
  title: 'FAQ — qMeridian',
  description: 'qMeridian guide to market metrics, model forecasts, consensus scores, live accuracy and position simulations.',
};

export default function FaqPage() {
  return (
    <>
      {/* Шапка без выбора пула и статуса API: FAQ не зависит от данных бэкенда */}
      <Header controls={false} />
      <main className="page faq-page">
          <section className="faq-intro panel">
            <span className="eyebrow">GUIDE</span>
            <h1>How qMeridian works</h1>
            <p>This guide explains what the dashboard measures, how model forecasts are combined, what the simulator does, and what each reported metric means.</p>
            <p className="faq-caveat">Forecasts, flow estimates, and simulated fills are decision-support estimates. They are not guaranteed outcomes or financial advice.</p>
          </section>

          <nav className="faq-index panel" aria-label="FAQ contents">
            <b>On this page</b>
            <a href="#market-data">Market data and flow</a>
            <a href="#metrics">Market metrics</a>
            <a href="#models">Model outputs and horizons</a>
            <a href="#consensus">Consensus score</a>
            <a href="#simulator">Position simulator</a>
            <a href="#accuracy">Live accuracy</a>
            <a href="#execution">Costs and execution risk</a>
            <a href="#limits">Coverage and limitations</a>
          </nav>

          <section id="market-data" className="faq-section">
            <h2>Market data and order flow</h2>
            <details open>
              <summary>What data does the dashboard use?</summary>
              <p>Pool discovery, pool market statistics, and OHLCV candles come from the GeckoTerminal API. Timestamped buys and sells come from the CoinGecko Pro Onchain API. <a href="https://www.coingecko.com/en/api" target="_blank" rel="noopener noreferrer">Data provided by CoinGecko</a>. qMeridian computes its own features, forecasts, consensus signals, and simulations from these inputs; this attribution does not imply CoinGecko endorsement.</p>
              <p>The inference service uses the same minute-based feature builder as model training. Predictions use completed minute candles, not the unfinished current candle.</p>
            </details>
            <details>
              <summary>What does buy / sell flow mean?</summary>
              <p>Trade flow is the USD notional of trades classified as buys or sells during the selected window. <b>Net flow</b> is buy volume minus sell volume. Positive net flow means more observed buy notional; negative means more sell notional. Flow is an observed market statistic, not a prediction that price must move in that direction.</p>
            </details>
            <details>
              <summary>What is TFI?</summary>
              <p><b>Trade Flow Imbalance</b> is <code>(buy − sell) / (buy + sell)</code>. It ranges from −1 (all observed sell volume) through 0 (balanced) to +1 (all observed buy volume). It describes the share imbalance, so it does not by itself say how large the trades were.</p>
            </details>
            <details>
              <summary>What is z, and what do weak, moderate, and strong mean?</summary>
              <p>The flow z-score is <code>(buy − sell) / sqrt(sum(trade_size²))</code>. It scales net flow by the variability expected if trade signs were random. The UI labels |z| &lt; 1 as weak/balanced, 1 to &lt; 2 as moderate, and |z| ≥ 2 as strong. These are heuristic strength bands, not statistical guarantees or p-values.</p>
            </details>
            <details>
              <summary>Why might a flow window be partial or unavailable?</summary>
              <p>A window is partial when the available trade history does not reach its full start time. Missing trade history is not treated as confirmed zero trading. A zero-flow interval is only meaningful when the source coverage says that interval was observed.</p>
            </details>
          </section>

          <section id="metrics" className="faq-section">
            <h2>Market metrics</h2>
            <div className="faq-table-wrap panel">
              <table>
                <thead><tr><th>Metric</th><th>Meaning</th><th>How to read it</th></tr></thead>
                <tbody>
                  <tr><td>Volume 24h</td><td>Sum of reported 24-hour pool volume for tracked pools.</td><td>Market activity, not available liquidity.</td></tr>
                  <tr><td>Liquidity / depth</td><td>Pool reserves used to estimate the amount available on each side.</td><td>More depth usually means less price impact for the same order.</td></tr>
                  <tr><td>Median volatility 1h</td><td>Median realized volatility over the last hour across pools with enough minute candles. It is the square root of the sum of squared minute log returns, shown as a percent.</td><td>A description of recent movement, not a forecast of direction.</td></tr>
                  <tr><td>Implied move</td><td>Estimated price displacement from net flow alone under a constant-product pool approximation.</td><td>A what-if estimate; it assumes the observed net flow acts against the current pool depth.</td></tr>
                  <tr><td>z-score / TFI</td><td>Flow strength and normalized buy/sell imbalance, respectively.</td><td>z captures scale relative to trade-size variation; TFI captures the balance ratio.</td></tr>
                </tbody>
              </table>
            </div>
          </section>

          <section id="models" className="faq-section">
            <h2>Model outputs and horizons</h2>
            <p>Each model is configured with an ordered feature list and one or more named targets. A forecast horizon is the future interval encoded in a target name, such as <code>target_return_15m</code>. It is different from the chart timeframe.</p>
            <div className="faq-table-wrap panel">
              <table>
                <thead><tr><th>Model type</th><th>What its output represents</th><th>How qMeridian uses it</th></tr></thead>
                <tbody>
                  <tr><td>Return</td><td>Predicted future return for each configured horizon. The raw target is a fractional close-to-close return; the UI displays it in basis points (bp).</td><td>Contributes a direction and normalized return score to consensus. It also appears in model edge estimates.</td></tr>
                  <tr><td>Direction</td><td>The inference output is passed through the configured sigmoid and displayed/interpreted as probability of an up move. Above 0.5 points up; below 0.5 points down.</td><td>Contributes directional evidence. It does not set TP/SL levels.</td></tr>
                  <tr><td>Future volatility</td><td>Forecast of future realized volatility for configured horizons, based on standard deviation of future minute log returns.</td><td>Used to estimate a move range and normalize return forecasts. If a requested horizon is not available, current code can fall back to the 5-minute volatility target.</td></tr>
                  <tr><td>MFE</td><td>Maximum favourable excursion: future high relative to entry close during the target window.</td><td>Provides a possible take-profit distance when model-based risk levels are enabled.</td></tr>
                  <tr><td>MAE</td><td>Maximum adverse excursion: future low relative to entry close during the target window.</td><td>Provides a possible stop distance when model-based risk levels are enabled.</td></tr>
                </tbody>
              </table>
            </div>
            <div className="faq-callout"><b>Configured horizons</b><br />Return: 1, 5, 15, 30, 60 min. Direction: 3, 5, 10, 15, 30, 60 min. Volatility: 5, 15, 30, 60 min. MFE and MAE: 1, 3, 5, 10, 15, 30, 60 min. A model only contributes where it has an output for the selected horizon.</div>
            <details>
              <summary>What is a basis point?</summary>
              <p>One basis point (1 bp) is 0.01%. A move of 100 bp is 1%. Return, risk distances, and estimated execution costs are commonly shown in bp so they can be compared on the same scale.</p>
            </details>
          </section>

          <section id="consensus" className="faq-section">
            <h2>Consensus score</h2>
            <p>The combined signal is calculated separately for each available horizon. Direction and return are the only components that vote on the side. Volatility scales the return estimate; MFE and MAE describe risk and do not vote long or short.</p>
            <div className="faq-callout formula"><b>At a selected horizon</b><br />Direction score = average of <code>2 × P(up) − 1</code> across available direction models.<br />Return score = <code>tanh(mean predicted return in bp ÷ forecast volatility range in bp)</code>.<br />Consensus score = average of the available direction and return scores.</div>
            <p>A score at or above +0.10 gives a buy/long side; a score at or below −0.10 gives a sell/short side. Scores between those cutoffs are neutral. If there is no usable directional component, the signal is neutral.</p>
            <p>The score is a signed, normalized model-agreement measure. It is <b>not</b> a calibrated probability of profit or a guarantee that the trade will win.</p>
          </section>

          <section id="simulator" className="faq-section">
            <h2>Position simulator</h2>
            <details open>
              <summary>How are timeout and model horizon related?</summary>
              <p><b>Timeout</b> is the maximum time the simulated position may remain open. The simulator scans minute candles until TP, SL, or timeout closes it. <b>Model horizon</b> selects which forecast outputs inform the side and model-based risk levels; it is the nearest available trained horizon to the timeout. Ties select the shorter horizon. For example, timeout 12m selects model horizon 10m; timeout 45m selects 30m. The selected model horizon does not change or retrain the model.</p>
              <p>When model consensus is enabled, the selected horizon supplies the side and MFE/MAE-based TP/SL distances (with forecast volatility as a fallback for missing excursion levels). When disabled, the chosen manual side and TP/SL inputs are used.</p>
            </details>
            <details>
              <summary>What do the simulation result metrics mean?</summary>
              <ul>
                <li><b>Gross move:</b> price move from entry to simulated exit in the chosen direction, before estimated execution costs.</li>
                <li><b>Costs:</b> estimated entry plus exit cost, including pool fee and price impact.</li>
                <li><b>Net PnL:</b> gross move less estimated entry and exit costs; shown in bp and USD.</li>
                <li><b>Best / worst excursion:</b> the most favourable high/low and most adverse high/low reached while the position was simulated.</li>
                <li><b>Held:</b> number of completed minute bars traversed before exit.</li>
                <li><b>TP / SL first:</b> a driftless theoretical comparison based on the distances to TP and SL, when both levels exist.</li>
                <li><b>Chance to touch:</b> a simplified Gaussian estimate of touching each level within the timeout using the selected volatility estimate.</li>
              </ul>
            </details>
            <details>
              <summary>What happens if one candle reaches both TP and SL?</summary>
              <p>The candle data does not reveal which level traded first. The simulator marks the result ambiguous and assumes the stop loss was reached first, a conservative assumption.</p>
            </details>
            <details>
              <summary>Are historical fees and liquidity used?</summary>
              <p>No. Execution costs use the pool's current depth and configured fee, because historical reserves are unavailable. A short is synthetic and does not include borrow availability, funding, or liquidation mechanics. Results on large orders or changing liquidity can differ materially from a real fill.</p>
            </details>
          </section>

          <section id="accuracy" className="faq-section">
            <h2>Live accuracy</h2>
            <p>The Live accuracy table has one row per <b>model and target horizon</b>. A forecast is checked after its full horizon has elapsed, against the observed close-to-close price move over that horizon.</p>
            <div className="faq-table-wrap panel">
              <table>
                <thead><tr><th>Metric</th><th>Definition</th></tr></thead>
                <tbody>
                  <tr><td>Checked</td><td>Number of eligible, non-neutral forecasts that have matured and could be compared with observed prices.</td></tr>
                  <tr><td>Hit rate</td><td>Share for which predicted direction matched the sign of the realized return. A neutral prediction exactly at the decision boundary is skipped.</td></tr>
                  <tr><td>Avg trade (no fees)</td><td>Average directional realized log return: predicted side × observed log return. Converted to bp; it excludes fees, price impact, and slippage.</td></tr>
                </tbody>
              </table>
            </div>
            <p>A hit rate around 50% is coin-flip-like for a balanced sample, but hit rate alone does not measure profitability. Compare average trade with round-trip costs and consider sample size. Metrics are accumulated in memory while the backend runs; a process restart starts a fresh live-accuracy sample. The Market summary accuracy combines evaluated model/horizon observations; use the table for the horizon-specific breakdown.</p>
            <details>
              <summary>How is this different from the out-of-sample model quality report?</summary>
              <p>The out-of-sample report evaluates the saved model weights on the chronological test split. Regression rows show MAE/RMSE versus a constant train-mean baseline; direction rows show accuracy, precision, recall, and F1 versus a train-majority baseline. It also displays the holdout dates, sample sizes, and split protocol. Live accuracy instead evaluates new forecasts as the backend runs.</p>
              <p>The training notebook records test metrics while comparing configurations and thresholds. The report discloses this, so treat the current test period as retrospective holdout evidence rather than a completely untouched confirmation. A later frozen holdout is needed for that stronger claim.</p>
            </details>
          </section>

          <section id="execution" className="faq-section">
            <h2>Costs and execution risk</h2>
            <details>
              <summary>What is round-trip cost?</summary>
              <p>It is the estimated cost to enter and exit the selected notional at current pool depth, including the configured pool fee and constant-product price impact on both legs. It is displayed in bp and is the approximate break-even move before other costs.</p>
            </details>
            <details>
              <summary>What is adverse execution probability?</summary>
              <p>This estimates the probability that price drifts against the order by more than the configured tolerance during the assumed execution latency. It uses recent or forecast minute volatility with a Gaussian approximation. It is separate from pool price impact and does not model jumps or guarantee actual slippage.</p>
            </details>
            <details>
              <summary>What does “expected move − costs = edge” mean?</summary>
              <p>The decision panel compares average model-predicted return in the selected trade direction with estimated round-trip execution cost. A positive arithmetic difference means the forecast exceeds estimated costs in this simplified calculation; it is not proof of positive realized returns.</p>
            </details>
          </section>

          <section id="limits" className="faq-section">
            <h2>Coverage and limitations</h2>
            <ul className="faq-list">
              <li>Predictions depend on fresh candles, complete-enough feature history, and trade-flow coverage for features that require trades. Missing coverage can make a model unavailable.</li>
              <li>Model outputs are estimates learned from historical data; regimes, liquidity, token behavior, and data quality can change.</li>
              <li>Live accuracy excludes predictions that cannot yet be evaluated and does not include transaction costs.</li>
              <li>The simulator replays candle highs, lows, and closes, not the full intraminute trade path or actual historical pool reserves.</li>
              <li>When no model forecast exists for a particular horizon, the combined signal uses only the available components or remains neutral.</li>
            </ul>
            <Link className="faq-back" href="/workbench">← Back to the Workbench</Link>
          </section>
          <footer className="foot"><a href="https://www.coingecko.com/en/api" target="_blank" rel="noopener noreferrer">Data provided by CoinGecko</a>. Pool snapshots and OHLCV are sourced from GeckoTerminal; timestamped trades use the CoinGecko Pro Onchain API. qMeridian is an independent application and is not endorsed by CoinGecko.</footer>
  
      </main>
    </>
  );
}
