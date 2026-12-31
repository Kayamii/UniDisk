// Older versions of files in the demo. Mirrors backend/internal/store/versions.go,
// except that those not to be kept go right away instead of within the hour.

import { ApiError, type FileVersion, type FileVersions, type NameConflict, type User } from "../api";
import { fileById, ownerId, ownsFile, requireModifiable } from "./access";
import type { DemoVersion, SeedFile } from "./seed";
import { db, getBlob, nextId, persist, putBlob } from "./store";

const now = () => new Date().toISOString();

/** The file, if the user may see its versions. */
function versioned(user: User, id: number): SeedFile {
  const file = requireModifiable(user, id);
  if (file.is_dir) throw new ApiError(400, "folders don't have versions");
  return file;
}

function version(file: SeedFile, id: number): DemoVersion {
  const v = db().versions.find((x) => x.id === id && x.file_id === file.id);
  if (!v) throw new ApiError(404, "this version doesn't exist any more");
  return v;
}

/** Keeps a file's current content as a version. */
function keep(file: SeedFile) {
  if (file.account_id == null) return; // its account was disconnected
  const v: DemoVersion = {
    id: nextId(), file_id: file.id, account_id: file.account_id, size_bytes: file.size_bytes, mime_type: file.mime_type,
    uploaded_by: file.content_by ?? file.owner_id ?? 1, uploaded_at: file.content_at ?? file.created_at, replaced_at: now(), body: file.body,
    stored_bytes: file.stored_bytes, not_compressed: file.not_compressed,
  };
  const blob = getBlob(file.id);
  putBlob(v.id, blob);
  db().versions.push(v);
}

export function replaceContent(user: User, id: number, content: File, accountId: number): SeedFile {
  const file = requireModifiable(user, id);
  if (file.is_dir) throw new ApiError(400, "this is a folder");
  keep(file);
  Object.assign(file, {
    account_id: accountId, size_bytes: content.size, mime_type: content.type || file.mime_type,
    body: undefined, stored_bytes: undefined, not_compressed: undefined, content_by: user.id, content_at: now(), updated_at: now(),
  });
  putBlob(file.id, content);
  pruneVersions();
  return file;
}

export function versions(user: User, id: number): FileVersions {
  const file = versioned(user, id);
  const full = ownsFile(user, id);
  // Someone with an edit share isn't told who else works on the file.
  const by = (userId: number) => (full || userId === user.id ? db().users.find((u) => u.id === userId)?.email ?? "" : "");
  const list = db().versions.filter((v) => v.file_id === id).sort((a, b) => b.id - a.id);
  const { versions_keep, versions_max_age_days } = db().settings;
  return {
    current: {
      size_bytes: file.size_bytes, mime_type: file.mime_type,
      uploaded_at: file.content_at ?? file.created_at, uploaded_by: by(file.content_by ?? file.owner_id ?? 1),
    },
    versions: list.map((v): FileVersion => ({
      id: v.id, size_bytes: v.size_bytes, mime_type: v.mime_type, uploaded_at: v.uploaded_at, uploaded_by: by(v.uploaded_by), replaced_at: v.replaced_at,
    })),
    can_delete: full && user.privileges.includes("files.delete"),
    keep: versions_keep, max_age_days: versions_max_age_days,
  };
}

/** The version as a file, to read its content. */
export function versionContent(user: User, id: number, versionId: number): SeedFile {
  const file = versioned(user, id);
  const v = version(file, versionId);
  return { ...file, id: v.id, size_bytes: v.size_bytes, mime_type: v.mime_type, body: v.body };
}

export function restoreVersion(user: User, id: number, versionId: number): SeedFile {
  const file = versioned(user, id);
  const v = version(file, versionId);
  const blob = getBlob(v.id);
  keep(file);
  db().versions = db().versions.filter((x) => x !== v);
  Object.assign(file, {
    account_id: v.account_id, size_bytes: v.size_bytes, mime_type: v.mime_type, body: v.body,
    stored_bytes: v.stored_bytes, not_compressed: v.not_compressed, content_by: v.uploaded_by, content_at: v.uploaded_at, updated_at: now(),
  });
  putBlob(file.id, blob);
  persist();
  return file;
}

export function deleteVersion(user: User, id: number, versionId: number) {
  const v = version(versioned(user, id), versionId);
  if (!ownsFile(user, id)) throw new ApiError(403, "only the owner can delete older versions");
  forgetVersions([v]);
}

/** Forgets versions and gives the space back to the accounts that held them. */
export function forgetVersions(gone: DemoVersion[]) {
  const state = db();
  for (const v of gone) {
    const account = state.accounts.find((a) => a.id === v.account_id);
    if (account) account.used_bytes = Math.max(0, account.used_bytes - v.size_bytes);
  }
  state.versions = state.versions.filter((v) => !gone.includes(v));
  persist();
}

/** Drops what the settings say not to keep; files in the recycle bin keep theirs. */
export function pruneVersions() {
  const { versions, settings } = db();
  const oldest = settings.versions_max_age_days > 0 ? Date.now() - settings.versions_max_age_days * 86_400_000 : 0;
  forgetVersions(versions.filter((v) => fileById(v.file_id)
    && (Date.parse(v.replaced_at) < oldest
      || versions.filter((x) => x.file_id === v.file_id && x.id > v.id).length >= settings.versions_keep)));
}

/** Items with one of these names in a folder, or at the user's own top level. */
export function conflicts(user: User, parentId: number | null, names: string[]): NameConflict[] {
  return [...new Set(names)].sort().flatMap((name) => {
    const [c] = db().files
      .filter((f) => f.name === name && f.origin !== "discovered" && (f.parent_id ?? null) === parentId && (parentId != null || ownerId(f) === user.id))
      .sort((a, b) => Number(a.is_dir) - Number(b.is_dir) || b.updated_at.localeCompare(a.updated_at) || b.id - a.id);
    return c ? [{ id: c.id, name, is_dir: c.is_dir }] : [];
  });
}

/** name, or if it's taken, "name (2).ext" and so on. */
export function freeName(user: User, parentId: number | null, name: string): string {
  const dot = name.lastIndexOf(".");
  let free = name;
  for (let n = 2; conflicts(user, parentId, [free]).length > 0; n++) {
    free = dot > 0 ? `${name.slice(0, dot)} (${n})${name.slice(dot)}` : `${name} (${n})`;
  }
  return free;
}
