// Корневой layout: шрифты, глобальные стили, метаданные.
import type { Metadata, Viewport } from 'next';
import type { ReactNode } from 'react';
import './styles.css';

export const metadata: Metadata = {
  title: 'qMeridian — Solana DEX analytics & simulation',
  description: 'qMeridian: Solana DEX analytics and trade simulation with order-flow, model forecasts, execution costs, and position replay.',
};
// Цвет адресной строки браузера на мобильных.
export const viewport: Viewport = { themeColor: '#0b0e13' };

export default function RootLayout({ children }: { children: ReactNode }) {
  return (
    <html lang="en">
      <head>
        {/* Шрифты Manrope и DM Mono, как в исходном index.html */}
        <link rel="preconnect" href="https://fonts.googleapis.com" />
        <link rel="preconnect" href="https://fonts.gstatic.com" crossOrigin="" />
        {/* eslint-disable-next-line @next/next/no-page-custom-font */}
        <link href="https://fonts.googleapis.com/css2?family=DM+Mono:wght@400;500&family=Manrope:wght@400;500;600;700;800&display=swap" rel="stylesheet" />
      </head>
      <body>{children}</body>
    </html>
  );
}
