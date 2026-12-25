// Next.js configuration.
// BACKEND_URL — address of the Go backend. All frontend requests to /api/* are proxied to it (rewrites),
// so the browser needs no CORS and the frontend calls the same origin, as before.
// The value is read at build time: rebuild the app to change it.
const BACKEND_URL = process.env.BACKEND_URL || 'http://localhost:8080';

/** @type {import('next').NextConfig} */
const nextConfig = {
  // Build a self-contained server in .next/standalone (used by the Dockerfile).
  output: 'standalone',
  reactStrictMode: true,
  // rewrites — returns the list of proxy rules.
  async rewrites() {
    // /api/health, /api/overview, /api/microstructure, etc. -> Go backend
    return [{ source: '/api/:path*', destination: `${BACKEND_URL}/api/:path*` }];
  },
};

export default nextConfig;