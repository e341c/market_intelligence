'use client';
// LiveTrades: панель последних сделок пула в реальном времени (WebSocket).
import { useLiveTrades, type LiveTrade } from '@/hooks/useLiveTrades';
import { hhmm } from '@/lib/format';

const ROWS = 20; // сколько последних сделок показывать
const PRESSURE_MS = 60_000; // окно давления покупок/продаж, мс

/** Таблица новых сделок; pool — адрес пула. */
export function LiveTrades({ pool, onTrades }: { pool: string; onTrades: (batch: LiveTrade[]) => void }) {
  const { trades, live } = useLiveTrades(pool, onTrades);
  // объёмы за последнюю минуту (из не более чем 100 сделок, что хранит хук)
  const recent = trades.filter((t) => Date.now() - t.time_ms <= PRESSURE_MS);
  const sum = (k: 'buy' | 'sell') => recent.reduce((a, t) => a + (t.kind === k ? t.usd : 0), 0);
  const buy = sum('buy'), sell = sum('sell');

  return (
    <article className="panel">
      <h2>Live trades</h2>
      <p className="hint">
        <span className={live ? 'buy' : 'sell'}>{live ? '● live' : '○ offline'}</span>
        {' · 1 min: '}<span className="buy">buy ${buy.toFixed(0)}</span>{' / '}<span className="sell">sell ${sell.toFixed(0)}</span>
      </p>
      {trades.length === 0 ? (
        <p className="note">Waiting for trades…</p>
      ) : (
        <table>
          <thead>
            <tr><th>Time</th><th>Side</th><th>USD</th><th>Price</th></tr>
          </thead>
          <tbody>
            {trades.slice(0, ROWS).map((t, i) => (
              <tr key={`${t.hash}-${i}`}>
                {/* мс -> секунды для hhmm: floor(time_ms / 1000) */}
                <td>{hhmm(Math.floor(t.time_ms / 1000))}</td>
                <td className={t.kind || 'flat'}>{t.kind || '—'}</td>
                {/* объём в USD, 2 знака после запятой */}
                <td>{t.usd.toFixed(2)}</td>
                {/* цена токена, 6 значащих цифр */}
                <td>{t.price_usd.toPrecision(6)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </article>
  );
}