'use client';
// DashboardContext: общее состояние дашборда (пул, обзор рынка, сканер, сигналы, детали пула)
// и периодическое автообновление. Заменяет глобальный объект `state` и функции loadAll/loadDetail/selectPool из app.js.
import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { api, enc } from '@/lib/api';
import { REFRESH_MS } from '@/lib/constants';
import type { Dict } from '@/lib/types';

// Статус соединения с API (бейдж в шапке).
interface Status { on: boolean; text: string }

// Что отдаёт контекст компонентам.
interface DashboardValue {
  status: Status;                 // бейдж LIVE / WARMING UP / API UNAVAILABLE / CONNECTING
  overview: Dict | null;          // /api/overview
  scanner: Dict[];                // пулы из /api/microstructure (уже отсортированы по |z| на бэкенде)
  signals: Dict | null;           // /api/signals
  detail: Dict | null;            // /api/microstructure?pool=...
  pool: string;                   // адрес выбранного пула
  footMsg: string;                // сообщение об ошибке в подвале
  loadingOverview: boolean;       // идёт загрузка общего обзора
  loadingDetail: boolean;         // идёт загрузка деталей пула
  tick: number;                   // счётчик успешных полных обновлений (зависимости эффектов дочерних блоков)
  selectPool: (addr: string) => Promise<void>; // выбрать пул и загрузить его детали
}

const Ctx = createContext<DashboardValue | null>(null);

// Хук доступа к контексту дашборда.
export function useDashboard(): DashboardValue {
  const v = useContext(Ctx);
  if (!v) throw new Error('useDashboard должен вызываться внутри <DashboardProvider>');
  return v;
}

export function DashboardProvider({ children }: { children: ReactNode }) {
  const [status, setStatus] = useState<Status>({ on: false, text: 'CONNECTING' });
  const [overview, setOverview] = useState<Dict | null>(null);
  const [scanner, setScanner] = useState<Dict[]>([]);
  const [signals, setSignals] = useState<Dict | null>(null);
  const [detail, setDetail] = useState<Dict | null>(null);
  const [pool, setPool] = useState('');
  const [footMsg, setFootMsg] = useState('');
  const [loadingOverview, setLoadingOverview] = useState(true);
  const [loadingDetail, setLoadingDetail] = useState(false);
  const [tick, setTick] = useState(0);

  const poolRef = useRef('');          // актуальный пул для интервала (чтобы не ловить устаревшее замыкание)
  const loadingRef = useRef(false);    // защита от параллельных полных обновлений
  const detailReq = useRef(0);         // номер последнего запроса деталей (отбрасываем устаревшие ответы)

  // Загружает детали пула; устаревшие ответы (после смены пула) игнорируются.
  const loadDetail = useCallback(async (addr: string) => {
    if (!addr) return;
    const req = ++detailReq.current;
    setLoadingDetail(true);
    try {
      const d = await api(`/api/microstructure?pool=${enc(addr)}`);
      if (req === detailReq.current) setDetail(d);
    } finally {
      if (req === detailReq.current) setLoadingDetail(false);
    }
  }, []);

  // Выбор пула: сбрасывает детали и загружает новые.
  const selectPool = useCallback(async (addr: string) => {
    poolRef.current = addr; setPool(addr); setDetail(null);
    try { await loadDetail(addr); setFootMsg(''); } catch (e) { setFootMsg((e as Error).message); }
  }, [loadDetail]);

  // Полная загрузка: health, обзор, сканер, сигналы, детали выбранного пула.
  const loadAll = useCallback(async () => {
    if (loadingRef.current) return; // предыдущее обновление ещё идёт — пропускаем
    loadingRef.current = true; setLoadingOverview(true);
    try {
      const health = await api('/api/health');
      if (!health.ready) { setStatus({ on: false, text: 'WARMING UP' }); return; }
      setStatus({ on: true, text: 'LIVE' });
      const [ov, scan, sig] = await Promise.all([api('/api/overview'), api('/api/microstructure'), api('/api/signals').catch(() => null)]);
      const pools: Dict[] = scan.pools;
      setOverview(ov); setScanner(pools); setSignals(sig);
      // Если выбранный пул пропал из списка (или ещё не выбран) — берём первый.
      if (!poolRef.current || !pools.some((p) => p.address === poolRef.current)) {
        poolRef.current = pools[0]?.address || ''; setPool(poolRef.current);
      }
      await loadDetail(poolRef.current);
      setFootMsg(''); setTick((t) => t + 1);
    } catch (e) {
      setStatus({ on: false, text: 'API UNAVAILABLE' }); setFootMsg((e as Error).message);
    } finally { setLoadingOverview(false); loadingRef.current = false; }
  }, [loadDetail]);

  // Первая загрузка и периодическое автообновление (раз в REFRESH_MS).
  useEffect(() => {
    loadAll();
    const id = setInterval(loadAll, REFRESH_MS);
    return () => clearInterval(id);
  }, [loadAll]);

  const value = useMemo<DashboardValue>(() => ({
    status, overview, scanner, signals, detail, pool, footMsg, loadingOverview, loadingDetail, tick, selectPool,
  }), [status, overview, scanner, signals, detail, pool, footMsg, loadingOverview, loadingDetail, tick, selectPool]);

  return <Ctx.Provider value={value}>{children}</Ctx.Provider>;
}
