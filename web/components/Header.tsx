'use client';
// Header: логотип, вкладки экранов, ссылка на атрибуцию и (на экранах дашборда) выбор пула и статус API.
import Link from 'next/link';
import { usePathname } from 'next/navigation';
import { useDashboard } from '@/context/DashboardContext';

// Вкладки навигации: адрес маршрута и подпись.
const TABS = [
  { href: '/', label: 'Market' },
  { href: '/workbench', label: 'Workbench' },
  { href: '/models', label: 'Models' },
  { href: '/faq', label: 'FAQ' },
];

// Ссылка на источник данных (требование атрибуции CoinGecko).
function Attribution() {
  return <a className="attribution-link" href="https://www.coingecko.com/en/api" target="_blank" rel="noopener noreferrer">Powered by CoinGecko</a>;
}

// Правая часть шапки дашборда: атрибуция, выбор пула, бейдж статуса.
function DashboardControls() {
  const { scanner, pool, selectPool, status } = useDashboard();
  return (
    <div className="top-right">
      <Attribution />
      <label className="sr-only" htmlFor="pool-select">Pool</label>
      <select id="pool-select" value={pool} onChange={(e) => selectPool(e.target.value)}>
        {scanner.map((p) => <option key={p.address} value={p.address}>{p.name || p.address}</option>)}
      </select>
      <span id="api-status" className={`badge ${status.on ? 'on' : 'off'}`} role="status" aria-live="polite">{status.text}</span>
    </div>
  );
}

// controls=true — показывать выбор пула и статус (нужен DashboardProvider); false — только атрибуция (страница FAQ).
export function Header({ controls }: { controls: boolean }) {
  const path = usePathname();
  return (
    <header className="top">
      <Link className="brand" href="/">qMeridian<span>.</span></Link>
      <nav className="tabs" aria-label="Views">
        {TABS.map((t) => (
          <Link key={t.href} href={t.href} className={path === t.href ? 'on' : undefined} aria-current={path === t.href ? 'page' : undefined}>{t.label}</Link>
        ))}
      </nav>
      {controls ? <DashboardControls /> : <div className="top-right"><Attribution /></div>}
    </header>
  );
}
