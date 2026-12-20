// BlockLoader: маленький индикатор загрузки внутри блока (аналог showBlockLoading из app.js).
// Родительскому элементу нужно выставить aria-busy={loading || undefined}; позиционирует лоадер CSS (.block-loader).
export function BlockLoader({ label, empty }: { label: string; empty?: boolean }) {
  return (
    <span className={`block-loader${empty ? ' block-loader-empty' : ''}`} role="status" aria-live="polite">
      <i className="loader-spinner" />
      <span>Loading {label}…</span>
    </span>
  );
}
