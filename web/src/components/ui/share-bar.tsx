/**
 * ShareBar shows one part of a whole. The figure always stands next to it as
 * text, so the bar itself is hidden from assistive tech.
 */
export function ShareBar({ pct }: { pct: number }) {
  return (
    <span aria-hidden className="block h-2 min-w-0 flex-1 overflow-hidden rounded-full bg-secondary">
      <span
        className="animate-fill-in block h-full rounded-full bg-brand"
        // Something tiny still shows; nothing shows as nothing.
        style={{ width: `${Math.min(100, pct)}%`, minWidth: pct > 0 ? 3 : 0 }}
      />
    </span>
  );
}

/** A share as text: never "0%" for something, nor "100%" for less than all. */
export function percent(pct: number): string {
  if (pct > 0 && pct < 1) return "<1%";
  if (pct > 99 && pct < 100) return "99%";
  return `${Math.round(pct)}%`;
}
