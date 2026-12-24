// GET /api/files/search in the demo. Everything comes on one page.

import { ApiError, type FileNode, type SearchResult, type User } from "../api";
import { canSee, fileType, pathTo, view } from "./access";
import { db } from "./store";

// The server ignores case for A to Z only.
const fold = (s: string) => s.replace(/[A-Z]/g, (c) => c.toLowerCase());

const modified = (f: FileNode) => Date.parse(f.provider_modified_at ?? f.updated_at);
const byName = (a: FileNode, b: FileNode) => a.name.localeCompare(b.name);
const COMPARE: Record<string, (a: FileNode, b: FileNode) => number> = {
  modified: (a, b) => modified(a) - modified(b),
  name: byName,
  size: (a, b) => a.size_bytes - b.size_bytes,
  type: (a, b) => fileType(a.mime_type).localeCompare(fileType(b.mime_type)) || a.mime_type.localeCompare(b.mime_type),
};

const TYPES = ["any", "file", "folder", "document", "image", "video", "audio", "archive", "other"];
const ofType = (f: FileNode, type: string) =>
  (type === "any" || (type === "folder") === f.is_dir) && (["any", "file", "folder"].includes(type) || fileType(f.mime_type) === type);

/** A folder's items as GET /api/files returns them: folders first, then as asked. */
export function listing(items: FileNode[], params: URLSearchParams): FileNode[] {
  const sort = params.get("sort") || "name";
  const order = params.get("order") || (sort === "name" || sort === "type" ? "asc" : "desc");
  const type = params.get("type") || "any";
  if (!Object.keys(COMPARE).includes(sort) || !["asc", "desc"].includes(order) || !TYPES.includes(type)) {
    throw new ApiError(400, "invalid type, sort or order");
  }
  const direction = order === "asc" ? 1 : -1;
  return items.filter((f) => ofType(f, type)).sort((a, b) => {
    if (a.is_dir !== b.is_dir) return a.is_dir ? -1 : 1;
    // Folders have no size or type of their own.
    const compared = a.is_dir && (sort === "size" || sort === "type") ? 0 : direction * COMPARE[sort](a, b);
    return compared || byName(a, b) || a.id - b.id;
  });
}

export function search(user: User, params: URLSearchParams): SearchResult[] {
  const words = fold(params.get("q") ?? "").split(/\s+/).filter(Boolean);
  const type = params.get("type") ?? "file";
  const accounts = params.getAll("account_id").map(Number);
  const minSize = Number(params.get("min_size") ?? 0);
  const after = Date.parse(params.get("modified_after") ?? "") || 0;
  const sort = params.get("sort") ?? "modified";
  const direction = (params.get("order") ?? (sort === "name" ? "asc" : "desc")) === "asc" ? 1 : -1;

  return db().files
    .filter((f) => words.every((w) => fold(f.name).includes(w))
      && ofType(f, type)
      && (accounts.length === 0 || accounts.includes(f.account_id ?? 0))
      && (minSize === 0 || (!f.is_dir && f.size_bytes >= minSize))
      && modified(f) >= after
      && canSee(user, f))
    .sort((a, b) => direction * (COMPARE[sort](a, b) || a.id - b.id))
    .map((f) => ({ ...view(user, f), path: pathTo(user, f) }));
}
