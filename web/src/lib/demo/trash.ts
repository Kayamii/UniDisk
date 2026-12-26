// The recycle bin in the demo. Mirrors backend/internal/store/trash.go, except
// that deleted items leave state.files for state.trash, so nothing else has to
// leave them out. Their shares, links and favorites stay, and work again once
// they're restored.

import { ApiError, type TrashItem, type User } from "../api";
import { accessRank, fileById, ownerId, totals } from "./access";
import type { DemoTrash, SeedFile } from "./seed";
import { db, persist } from "./store";
import { forgetVersions } from "./versions";

const DAY = 86_400_000;

function subtree(top: SeedFile): SeedFile[] {
  const out = [top];
  for (const f of out) out.push(...db().files.filter((c) => c.parent_id === f.id)); // grows while it's read
  return out;
}

export function trashFile(user: User, file: SeedFile) {
  const state = db();
  const files = subtree(file);
  const deletedAt = Date.now();
  state.trash.push({
    owner_id: ownerId(file)!, parent_id: file.parent_id ?? null, deleted_by: user.id, files,
    deleted_at: new Date(deletedAt).toISOString(),
    expires_at: new Date(deletedAt + state.settings.trash_retention_days * DAY).toISOString(),
  });
  state.files = state.files.filter((f) => !files.includes(f));
  persist();
}

/** Where restoring puts it (none: the owner's top level), and whether the user may see it. */
function place(user: User, t: DemoTrash) {
  const parent = fileById(t.parent_id);
  const folder = parent && ownerId(parent) === t.owner_id ? parent : undefined;
  const canPurge = user.privileges.includes("files.all") || t.owner_id === user.id;
  const visible = canPurge || (t.deleted_by === user.id && !!folder && accessRank(user, folder) >= 2);
  return { folder, canPurge, visible };
}

function find(user: User, id: number) {
  const t = db().trash.find((x) => x.files[0].id === id);
  const at = t && place(user, t);
  if (!t || !at?.visible) throw new ApiError(404, "this item isn't in the recycle bin");
  return { t, ...at };
}

function everyones(user: User, owner: string | null): boolean {
  if (owner !== "all") return false;
  if (!user.privileges.includes("files.all")) {
    throw new ApiError(403, "only people who manage all files can see everyone's recycle bin");
  }
  return true;
}

const email = (id: number) => db().users.find((u) => u.id === id)?.email ?? "";

export function trash(user: User, owner: string | null): TrashItem[] {
  const all = everyones(user, owner);
  deleteForGood(db().trash.filter((t) => Date.parse(t.expires_at) <= Date.now()));
  return db().trash
    .filter((t) => all || ((t.owner_id === user.id || t.deleted_by === user.id) && place(user, t).visible))
    .sort((a, b) => b.deleted_at.localeCompare(a.deleted_at) || b.files[0].id - a.files[0].id)
    .map((t) => {
      const { folder, canPurge } = place(user, t);
      const [{ id, name, is_dir, mime_type }] = t.files;
      const { files, bytes } = totals(t.files.filter((f) => !f.is_dir));
      return {
        id, name, is_dir, mime_type, files, size_bytes: bytes,
        deleted_at: t.deleted_at, expires_at: t.expires_at, deleted_by: email(t.deleted_by), owner: canPurge ? email(t.owner_id) : "",
        folder_id: folder?.id ?? null, folder: folder?.name, can_purge: canPurge,
      };
    });
}

export function restore(user: User, id: number) {
  const { t, folder } = find(user, id);
  const state = db();
  const [item] = t.files;
  const name = item.name;
  const dot = item.is_dir ? -1 : name.lastIndexOf(".");
  for (let n = 1; folder && state.files.some((f) => f.parent_id === folder.id && f.name === item.name); n++) {
    const mark = n > 1 ? ` (restored ${n})` : " (restored)";
    item.name = dot > 0 ? name.slice(0, dot) + mark + name.slice(dot) : name + mark;
  }
  item.parent_id = folder?.id ?? null;
  if (!folder) item.owner_id = t.owner_id;
  state.files.push(...t.files);
  state.trash = state.trash.filter((x) => x !== t);
  persist();
  return { id, name: item.name, parent_id: item.parent_id, folder: folder?.name };
}

export function purge(user: User, id: number) {
  const { t, canPurge } = find(user, id);
  if (!canPurge) throw new ApiError(403, "only the owner can delete this for good");
  deleteForGood([t]);
}

export function emptyTrash(user: User, owner: string | null) {
  const all = everyones(user, owner);
  deleteForGood(db().trash.filter((t) => all || t.owner_id === user.id));
}

/** Forgets items and gives the freed space back to the accounts that held the bytes. */
export function deleteForGood(items: DemoTrash[]) {
  if (items.length === 0) return;
  const state = db();
  const files = items.flatMap((t) => t.files);
  for (const f of files) {
    const account = state.accounts.find((a) => a.id === f.account_id);
    if (account && !f.is_dir) account.used_bytes = Math.max(0, account.used_bytes - f.size_bytes);
  }
  const gone = new Set(files.map((f) => f.id));
  forgetVersions(state.versions.filter((v) => gone.has(v.file_id)));
  const stays = (x: { file_id: number }) => !gone.has(x.file_id);
  state.trash = state.trash.filter((t) => !items.includes(t));
  state.presigned = state.presigned.filter(stays);
  state.shares = state.shares.filter(stays);
  state.recent = state.recent.filter(stays);
  state.favorites = state.favorites.filter(stays);
  persist();
}
