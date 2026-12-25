// Клиент API Go-бэкенда.
import { API_KEY, LEGACY_API_KEY } from './constants';

// Безопасные обёртки над localStorage (в приватном режиме/SSR он может быть недоступен).
function lsGet(key: string): string | null {
  try { return window.localStorage.getItem(key); } catch { return null; }
}
function lsSet(key: string, value: string): void {
  try { window.localStorage.setItem(key, value); } catch { /* хранилище недоступно — игнорируем */ }
}

// Базовый URL API: сначала ?api= из адресной строки, затем localStorage, затем NEXT_PUBLIC_API_URL.
// Пустая строка = тот же origin (запросы /api/* проксирует Next через rewrites).
export function apiBase(): string {
  const env = process.env.NEXT_PUBLIC_API_URL || '';
  if (typeof window === 'undefined') return env.replace(/\/$/, '');
  const q = new URLSearchParams(window.location.search).get('api');
  if (q) lsSet(API_KEY, q.replace(/\/$/, ''));
  const saved = lsGet(API_KEY) || lsGet(LEGACY_API_KEY);
  if (saved && !lsGet(API_KEY)) lsSet(API_KEY, saved); // миграция со старого ключа
  return (saved || env).replace(/\/$/, '');
}

// Запрос к API. При ошибке бросает Error с текстом из поля `error` ответа.
export async function api<T = any>(path: string, options: RequestInit = {}): Promise<T> {
  const res = await fetch(`${apiBase()}${path}`, {
    ...options,
    headers: { Accept: 'application/json', ...(options.body ? { 'Content-Type': 'application/json' } : {}) },
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error((data as any).error || `HTTP ${res.status}`);
  return data as T;
}

// Сокращение для encodeURIComponent.
export const enc = encodeURIComponent;
