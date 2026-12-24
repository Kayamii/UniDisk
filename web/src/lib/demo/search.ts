// GET /api/files/search in the demo. Everything comes on one page.

import type { SearchResult, User } from "../api";
import { canSee, fileType, pathTo, view } from "./access";
import type { SeedFile } from "./seed";
import { db } from "./store";

// The server ignores case for A to Z only.
const fold = (s: string) => s.replace(/[A-Z]/g, (c) => c.toLowerCase());

export function search(user: User, params: URLSearchParams): SearchResult[] {
  const words = fold(params.get("q") ?? "").split(/\s+/).filter(Boolean);
  const type = params.get("type") ?? "file";
  const accounts = params.getAll("account_id").map(Number);
  const minSize = Number(params.get("min_size") ?? 0);
  const after = Date.parse(params.get("modified_after") ?? "") || 0;
  const modified = (f: SeedFile) => Date.parse(f.provider_modified_at ?? f.updated_at);

  const compare: Record<string, (a: SeedFile, b: SeedFile) => number> = {
    modified: (a, b) => modified(a) - modified(b),
    name: (a, b) => a.name.localeCompare(b.name),
    size: (a, b) => a.size_bytes - b.size_bytes,
  };
  const sort = params.get("sort") ?? "modified";
  const direction = (params.get("order") ?? (sort === "name" ? "asc" : "desc")) === "asc" ? 1 : -1;

  return db().files
    .filter((f) => words.every((w) => fold(f.name).includes(w))
      && (type === "any" || (type === "folder") === f.is_dir)
      && (["any", "file", "folder"].includes(type) || fileType(f.mime_type) === type)
      && (accounts.length === 0 || accounts.includes(f.account_id ?? 0))
      && (minSize === 0 || (!f.is_dir && f.size_bytes >= minSize))
      && modified(f) >= after
      && canSee(user, f))
    .sort((a, b) => direction * (compare[sort](a, b) || a.id - b.id))
    .map((f) => ({ ...view(user, f), path: pathTo(user, f) }));
}
