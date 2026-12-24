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

export type SearchSort = "name" | "name-desc" | "newest" | "oldest" | "largest" | "smallest";
/** A folder can also be ordered by type. */
export type FolderSort = SearchSort | "type";

export const NO_FILTERS: SearchFilters = { type: "any", accounts: [], minSize: 0, days: 0, sort: "newest" };

/** Whether anything is filtered; the order alone isn't a search. */
export function hasFilters(f: SearchFilters): boolean {
  return f.type !== "any" || f.accounts.length > 0 || f.minSize > 0 || f.days > 0;
}

const SORTS: Record<FolderSort, [sort: string, order: string]> = {
  newest: ["modified", "desc"],
  oldest: ["modified", "asc"],
  name: ["name", "asc"],
  "name-desc": ["name", "desc"],
  largest: ["size", "desc"],
  smallest: ["size", "asc"],
  type: ["type", "asc"],
};

/** What clicking a column's title orders by: first this, then the other way round. */
export const COLUMN_SORTS = {
  name: ["name", "name-desc"], size: ["largest", "smallest"], modified: ["newest", "oldest"],
} satisfies Record<string, [SearchSort, SearchSort]>;

/** The order last chosen for folders, in this browser. */
export function savedSort(): FolderSort {
  const s = localStorage.getItem("unidisk_sort");
  return s && Object.keys(SORTS).includes(s) ? (s as FolderSort) : "name";
}

/** The query parameters that order a folder and limit it to a type. */
export function listingParams(sort: FolderSort, type: SearchFilters["type"]): Record<string, string> {
  const [by, order] = SORTS[sort];
  return { sort: by, order, ...(type !== "any" && { type }) };
}

/** Whether an order goes up: A to Z, oldest or smallest first. */
export const isAscending = (sort: FolderSort) => SORTS[sort][1] === "asc";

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
