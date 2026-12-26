// Recent files and favorites in the demo. Mirrors
// backend/internal/store/personal.go: only the user's own, and only items they
// can still open.

import { ApiError, type RecentItem, type SearchResult, type User } from "../api";
import { canSee, fileById, pathTo, requireVisible, view } from "./access";
import type { SeedFile } from "./seed";
import { db, persist } from "./store";

const RECENT_KEPT = 200;
const MAX_FAVORITES = 500;

const located = (user: User, file: SeedFile): SearchResult => ({ ...view(user, file), path: pathTo(user, file) });

export function recordUse(user: User, fileId: number, used: RecentItem["used"]) {
  const state = db();
  const others = state.recent.filter((r) => r.user_id !== user.id);
  const mine = state.recent.filter((r) => r.user_id === user.id && r.file_id !== fileId);
  state.recent = [{ user_id: user.id, file_id: fileId, used, used_at: new Date().toISOString() }, ...mine.slice(0, RECENT_KEPT - 1), ...others];
  persist();
}

export function recent(user: User, limit: number): RecentItem[] {
  return db().recent
    .filter((r) => r.user_id === user.id)
    .sort((a, b) => b.used_at.localeCompare(a.used_at))
    .flatMap(({ file_id, used, used_at }) => {
      const file = db().files.find((f) => f.id === file_id);
      return file && canSee(user, file) ? [{ ...located(user, file), used, used_at }] : [];
    })
    .slice(0, limit);
}

export function favorites(user: User): SearchResult[] {
  return db().files.filter((f) => view(user, f).favorite && canSee(user, f)).map((f) => located(user, f));
}

export function setFavorite(user: User, fileId: number, on: boolean) {
  const state = db();
  if (on) requireVisible(user, fileId);
  const rest = state.favorites.filter((f) => f.user_id !== user.id || f.file_id !== fileId);
  if (on && rest.filter((f) => f.user_id === user.id && fileById(f.file_id)).length >= MAX_FAVORITES) {
    throw new ApiError(409, `you can have at most ${MAX_FAVORITES} favorites`);
  }
  state.favorites = on ? [...rest, { user_id: user.id, file_id: fileId }] : rest;
  persist();
}
