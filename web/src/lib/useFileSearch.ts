import { useCallback, useEffect, useRef, useState } from "react";
import { api, ApiError, type SearchResult } from "./api";
import { hasFilters, type SearchFilters } from "./search";

/** Enough results to fill a screen. */
const SCREENFUL = 30;
/** How many pages without a screenful to go through before asking the user. */
const PATIENCE = 5;

interface Results {
  /** What these are the results of. */
  query: string;
  items: SearchResult[];
  /** Where to continue, if there may be more. */
  next?: string;
  error?: string;
}

/**
 * useFileSearch searches as the query and filters change. results is null when
 * nothing is searched for, and keeps the previous ones until new ones are in;
 * loading is true from the moment something changes.
 */
export function useFileSearch(query: string, filters: SearchFilters) {
  const q = query.trim();
  const active = q !== "" || hasFilters(filters);
  const [results, setResults] = useState<Results | null>(null);
  const [loading, setLoading] = useState(false);
  const [run, setRun] = useState(0);
  // The search in progress; starting another one makes it outdated.
  const current = useRef(0);
  const cancel = useCallback(() => { current.current++; }, []);
  // How many results to bring back when searching again after a change.
  const keep = useRef(0);

  const fetchPages = useCallback(async (from: Results | null, atLeast: number) => {
    const id = ++current.current;
    const outdated = () => current.current !== id;
    setLoading(true);
    let items = from?.items ?? [];
    let next = from?.next;
    const enough = items.length + atLeast;
    const refreshing = !from && atLeast > SCREENFUL;
    try {
      // A page can be short, or empty, with more after it: the server looks at
      // a limited number of matches at a time for what this user can open.
      for (let short = 0; short < PATIENCE; ) {
        const page = await api.searchFiles(q, filters, next);
        if (outdated()) return;
        const seen = new Set(items.map((f) => f.id));
        items = [...items, ...page.items.filter((f) => !seen.has(f.id))];
        next = page.next;
        if (!next || items.length >= enough) break;
        if (page.items.length < SCREENFUL) short++;
        if (!refreshing) setResults({ query: q, items, next });
      }
      setResults({ query: q, items, next });
    } catch (e) {
      if (outdated()) return;
      setResults({ query: q, items, next, error: e instanceof ApiError ? e.message : "Search failed" });
    }
    setLoading(false);
  }, [q, filters]);

  useEffect(() => {
    if (!active) {
      cancel();
      setResults(null);
      setLoading(false);
      return;
    }
    setLoading(true);
    const atLeast = Math.max(SCREENFUL, keep.current);
    keep.current = 0;
    const t = setTimeout(() => fetchPages(null, atLeast), 250);
    return () => {
      clearTimeout(t);
      cancel();
    };
  }, [active, cancel, fetchPages, run]);

  const shown = results?.items.length ?? 0;
  return {
    results,
    loading,
    /** Searches again after a change, for as many results as are shown. */
    again: useCallback(() => {
      keep.current = shown;
      setRun((n) => n + 1);
    }, [shown]),
    more: useCallback(() => fetchPages(results, SCREENFUL), [fetchPages, results]),
  };
}
