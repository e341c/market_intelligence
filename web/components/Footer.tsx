'use client';
// Footer: атрибуция данных, дисклеймер и строка сообщения об ошибке (footMsg из контекста).
import { useDashboard } from '@/context/DashboardContext';

export function Footer() {
  const { footMsg } = useDashboard();
  return (
    <footer className="foot">
      <a href="https://www.orca.so/pools" target="_blank" rel="noopener noreferrer">Data provided by Orca</a>. Pool snapshots and OHLCV are sourced from Orca; timestamped trades use the Orca Pool via RPC. Forecasts and simulations are qMeridian estimates, not financial advice.{' '}
      <span id="foot-msg" role="status" aria-live="polite">{footMsg}</span>
    </footer>
  );
}
