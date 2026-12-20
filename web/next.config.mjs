// Конфигурация Next.js.
// BACKEND_URL — адрес Go-бэкенда. Все запросы фронта к /api/* проксируются на него (rewrites),
// поэтому в браузере не нужны CORS и фронт ходит на тот же origin, как и раньше.
const BACKEND_URL = process.env.BACKEND_URL || 'http://localhost:8080';

/** @type {import('next').NextConfig} */
const nextConfig = {
  reactStrictMode: true,
  async rewrites() {
    // /api/health, /api/overview, /api/microstructure и т.д. -> Go-бэкенд
    return [{ source: '/api/:path*', destination: `${BACKEND_URL}/api/:path*` }];
  },
};

export default nextConfig;
