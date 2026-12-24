import { useEffect, useRef, useState } from "react";

/**
 * useSelection keeps which of the shown items are ticked. `place` identifies
 * the list on screen: another one starts with nothing selected.
 */
export function useSelection<T extends { id: number }>(shown: T[], place: string) {
  const [ids, setIds] = useState<ReadonlySet<number>>(new Set());
  const anchor = useRef<number | null>(null);
  const [lastPlace, setLastPlace] = useState(place);
  if (lastPlace !== place) {
    setLastPlace(place);
    setIds(new Set());
  }
  const selected = shown.filter((f) => ids.has(f.id));
  const active = selected.length > 0;

  const clear = () => setIds(new Set());

  // Dialogs and menus that close on Esc mark the key as handled.
  useEffect(() => {
    if (!active) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape" && !e.defaultPrevented) setIds(new Set());
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [active]);

  /** Ticks or unticks an item; with range, everything from the last one too. */
  function toggle(id: number, range: boolean) {
    const on = !ids.has(id);
    const at = shown.findIndex((f) => f.id === id);
    const from = range ? shown.findIndex((f) => f.id === anchor.current) : -1;
    const span = from < 0 ? [shown[at]] : shown.slice(Math.min(from, at), Math.max(from, at) + 1);
    // Only what's on screen stays selected.
    const next = new Set(selected.map((f) => f.id));
    for (const f of span) {
      if (on) next.add(f.id);
      else next.delete(f.id);
    }
    anchor.current = id;
    setIds(next);
  }

  const toggleAll = () => (selected.length === shown.length ? clear() : setIds(new Set(shown.map((f) => f.id))));

  return { selected, has: (id: number) => ids.has(id), toggle, toggleAll, clear };
}
