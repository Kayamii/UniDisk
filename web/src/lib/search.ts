import type { FileType } from "./api";

/** What a search is limited to, as chosen in the UI. */
export interface SearchFilters {
  type: "any" | "folder" | FileType;
  /** Account ids; empty for everywhere. */
  accounts: number[];
  /** At least this many bytes; 0 for any size. */
  minSize: number;
  /** Changed in the last so many days; 0 for any time. */
  days: number;
  sort: SearchSort;
}

export type SearchSort = "newest" | "oldest" | "name" | "largest";

export const NO_FILTERS: SearchFilters = { type: "any", accounts: [], minSize: 0, days: 0, sort: "newest" };

/** Whether anything is filtered; the order alone isn't a search. */
export function hasFilters(f: SearchFilters): boolean {
  return f.type !== "any" || f.accounts.length > 0 || f.minSize > 0 || f.days > 0;
}

const SORTS: Record<SearchSort, [sort: string, order: string]> = {
  newest: ["modified", "desc"],
  oldest: ["modified", "asc"],
  name: ["name", "asc"],
  largest: ["size", "desc"],
};

/** searchParams is the query string of GET /api/files/search. */
export function searchParams(query: string, f: SearchFilters, cursor?: string): URLSearchParams {
  const [sort, order] = SORTS[f.sort];
  const p = new URLSearchParams({ type: f.type, sort, order });
  if (query) p.set("q", query);
  for (const id of f.accounts) p.append("account_id", String(id));
  if (f.minSize > 0) p.set("min_size", String(f.minSize));
  if (f.days > 0) p.set("modified_after", new Date(Date.now() - f.days * 86_400_000).toISOString());
  if (cursor) p.set("cursor", cursor);
  return p;
}
