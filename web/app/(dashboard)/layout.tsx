// Layout экранов дашборда (Market / Workbench / Models): провайдер данных, шапка с выбором пула, подвал.
import type { ReactNode } from 'react';
import { DashboardProvider } from '@/context/DashboardContext';
import { Header } from '@/components/Header';
import { Footer } from '@/components/Footer';

export default function DashboardLayout({ children }: { children: ReactNode }) {
  return (
    <DashboardProvider>
      <Header controls />
      <main className="page">
        {children}
        <Footer />
      </main>
    </DashboardProvider>
  );
}
