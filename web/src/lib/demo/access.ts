// Who can reach what in the demo. Mirrors backend/internal/store/access.go and
// sharing.go: the owner of the top-level folder owns everything in it,
// files.all reaches everything, and shares apply to everything below them.

import { ApiError, type Access, type FileAccess, type FileNode, type FileType, type LargeFile, type MoveEffects, type MyUsage, type PathFolder, type PoolContent, type Permission,
  type Principal, type Privilege, type PrincipalKind, type ShareEntry, type SharedItem, type TypeUsage, type User, type UserTotal } from "../api";
import type { SeedFile } from "./seed";
import { db } from "./store";

export interface DemoShare {
  file_id: number;
  kind: PrincipalKind;
  id: number;
  permission: Permission;
  by: string;
  at: string;
}

const RANK: Record<Access, number> = { view: 1, edit: 2, full: 3 };
const LEVELS: (Access | null)[] = [null, "view", "edit", "full"];

export function fileById(id: number | null | undefined): SeedFile | undefined {
  return id == null ? undefined : db().files.find((f) => f.id === id);
}

/** The file, then each folder above it. */
function chain(file: SeedFile): SeedFile[] {
  const out: SeedFile[] = [];
  for (let f: SeedFile | undefined = file; f; f = fileById(f.parent_id)) out.push(f);
  return out;
}

export function ownerId(file: SeedFile): number | null {
  const top = chain(file).at(-1)!;
  return top.origin === "discovered" ? null : (top.owner_id ?? 1);
}

function applies(s: DemoShare, user: User): boolean {
  return s.kind === "everyone" || (s.kind === "user" ? s.id === user.id : s.id === user.role_id);
}

function sharesOn(fileId: number): DemoShare[] {
  return db().shares.filter((s) => s.file_id === fileId);
}

/** 0 none, 1 view, 2 edit, 3 full. withAll=false ignores files.all. */
export function accessRank(user: User, file: SeedFile | undefined, withAll = true): number {
  if (!file) return 0;
  if ((withAll && user.privileges.includes("files.all")) || ownerId(file) === user.id) return 3;
  return Math.max(0, ...chain(file).flatMap((f) => sharesOn(f.id).filter((s) => applies(s, user)).map((s) => RANK[s.permission])));
}

/** The item without the demo's internals. */
function plain({ body: _body, owner_id: _owner, content_by: _by, content_at: _at, stored_bytes: _stored, not_compressed: _why, ...node }: SeedFile): FileNode {
  return node;
}

/** The item as a listing returns it, with what the user can do with it. */
export function view(user: User, file: SeedFile): FileNode {
  const level = accessRank(user, file);
  return {
    ...plain(file),
    access: LEVELS[level] ?? undefined,
    can_modify: file.origin !== "discovered" && (level === 3 || accessRank(user, fileById(file.parent_id)) >= 2),
    shared: level === 3 && chain(file).some((f) => sharesOn(f.id).length > 0),
    favorite: db().favorites.some((f) => f.user_id === user.id && f.file_id === file.id),
  };
}

/** The folders above an item, from the first one the user can open. */
export function pathTo(user: User, file: SeedFile): PathFolder[] {
  return chain(file).slice(1).reverse().filter((f) => canSee(user, f)).map((f) => {
    const { id, name, access, shared } = view(user, f);
    return { id, name, access: access!, shared };
  });
}

export function canSee(user: User, file: SeedFile): boolean {
  return accessRank(user, file) > 0;
}

export function requireVisible(user: User, id: number): SeedFile {
  const file = fileById(id);
  if (!file || !canSee(user, file)) throw new ApiError(404, "file not found");
  return file;
}

export function requireModifiable(user: User, id: number): SeedFile {
  const file = requireVisible(user, id);
  if (file.origin === "discovered") throw new ApiError(403, READ_ONLY);
  if (!view(user, file).can_modify) throw new ApiError(403, "you can view this item but not change it");
  return file;
}

export function requireWritableFolder(user: User, parentId: number | null) {
  if (parentId == null) return;
  const parent = fileById(parentId);
  if (!parent || !canSee(user, parent)) throw new ApiError(400, "parent folder not found");
  if (parent.origin === "discovered") throw new ApiError(403, READ_ONLY);
  if (accessRank(user, parent) < 2) throw new ApiError(403, "this folder is shared with you to view only");
}

/** Mirrors store.MoveFiles: all of them, or none. preview only says what changes. */
export function moveFiles(user: User, ids: number[], parentId: number | null, preview = false): MoveEffects | undefined {
  requirePrivilege(user, "files.upload");
  if (ids.length === 0 || ids.length > 1000) throw new ApiError(400, "ids must list 1-1000 items");
  const parent = fileById(parentId);
  if (parentId != null) {
    if (!parent || !canSee(user, parent)) throw new ApiError(400, "the folder to move to wasn't found");
    if (!parent.is_dir) throw new ApiError(400, "items can only be moved into a folder");
    if (parent.origin === "discovered") throw new ApiError(403, READ_ONLY);
    if (accessRank(user, parent) < 2) throw new ApiError(403, "the folder to move to is shared with you to view only");
  }
  const items = [...new Set(ids)].map((id) => requireModifiable(user, id));
  const names = new Set(db().files.filter((f) => parentId != null && f.parent_id === parentId && !items.includes(f)).map((f) => f.name));
  for (const item of items) {
    if (accessRank(user, item) < 3 && (!parent || ownerId(item) !== ownerId(parent))) {
      throw new ApiError(403, "only its owner can move this out of their files");
    }
    if (parent && chain(parent).includes(item)) throw new ApiError(400, "a folder can't be moved into itself");
    if (parent && names.has(item.name)) throw new ApiError(409, `"${item.name}" already exists in that folder`);
    names.add(item.name);
  }
  if (preview) return effectsOfMove(user, items, parent);
  // At the top level an item stays with the owner it had.
  const owners = items.map(ownerId);
  items.forEach((item, i) => {
    if (!parent) item.owner_id = owners[i] ?? undefined;
    item.parent_id = parentId;
  });
}

/** Mirrors backend/internal/store/move_preview.go. */
function effectsOfMove(user: User, items: SeedFile[], parent: SeedFile | undefined): MoveEffects {
  const EVERYONE = "everyone:0";
  const hidden = items.some((f) => accessRank(user, f) < 3) || (parent != null && accessRank(user, parent) < 3);
  const out: MoveEffects = { owner_changes: 0, audience_changes: false, changes: [] };
  const level = (n: number): Access | "none" => LEVELS[n] ?? "none";
  const keyOf = (s: DemoShare) => `${s.kind}:${s.id}`;
  const folder = parent ? chain(parent).flatMap((f) => sharesOn(f.id)) : [];
  for (const item of items) {
    const from = ownerId(item)!;
    const to = parent ? ownerId(parent)! : from;
    if (from !== to) {
      out.owner_changes++;
      if (!hidden) out.new_owner = nameOf("user", to);
    }
    const audience = (shares: DemoShare[], owner: number) => {
      const m = new Map([[`user:${owner}`, 3]]);
      for (const s of shares) m.set(keyOf(s), Math.max(m.get(keyOf(s)) ?? 0, RANK[s.permission]));
      return (...who: string[]) => Math.max(...[...who, EVERYONE].map((k) => m.get(k) ?? 0));
    };
    const shares = chain(item).flatMap((f) => sharesOn(f.id));
    const before = audience(shares, from);
    const after = audience([...folder, ...sharesOn(item.id)], to);
    const listed = new Set([`user:${from}`, ...[...shares, ...folder].map(keyOf)]);
    for (const k of listed) {
      const [kind, idText] = k.split(":") as [PrincipalKind, string];
      const id = Number(idText);
      const roleId = kind === "user" ? db().users.find((u) => u.id === id)?.role_id : id;
      const role = kind === "user" ? `role:${roleId}` : k;
      const [was, will] = [before(k, role), after(k, role)];
      const all = kind !== "everyone" && db().roles.find((r) => r.id === roleId)?.privileges.includes("files.all");
      if (all || was === will || will === 3) continue;
      out.audience_changes = true;
      const same = (other: string) => was === before(other) && will === after(other);
      if (hidden || (k !== EVERYONE && same(EVERYONE)) || (kind === "user" && listed.has(role) && same(role))) continue;
      const known = out.changes.find((c) => c.principal_kind === kind && c.principal_id === id && c.from === level(was) && c.to === level(will));
      if (known) known.items++;
      else out.changes.push({ principal_kind: kind, principal_id: id, name: nameOf(kind, id), from: level(was), to: level(will), items: 1 });
    }
  }
  out.changes.sort((a, b) => a.principal_kind.localeCompare(b.principal_kind) || a.name.localeCompare(b.name));
  return out;
}

export const READ_ONLY = "this item was discovered in a storage provider and is read-only in UniDisk";

/** Mirrors requirePrivilege on the server's routes. */
export function requirePrivilege(user: User, privilege: Privilege) {
  if (!user.privileges.includes(privilege)) {
    throw new ApiError(403, "you do not have permission to perform this action");
  }
}

export function ownsFile(user: User, id: number): boolean {
  return accessRank(user, fileById(id)) === 3;
}

function requireManager(user: User, id: number): SeedFile {
  const file = requireVisible(user, id);
  if (accessRank(user, file) < 3) throw new ApiError(403, "only the owner can change who this is shared with");
  return file;
}

export function listRoot(user: User, ownOnly: boolean): FileNode[] {
  const all = user.privileges.includes("files.all") && !ownOnly;
  return db().files
    .filter((f) => f.parent_id == null && (all || ownerId(f) === user.id))
    .map((f) => ({
      ...view(user, f),
      owner: all ? db().users.find((u) => u.id === ownerId(f))?.email : undefined,
    }));
}

// --- Shares -----------------------------------------------------------------

function nameOf(kind: PrincipalKind, id: number): string {
  if (kind === "everyone") return "Everyone";
  return kind === "user"
    ? (db().users.find((u) => u.id === id)?.email ?? "")
    : (db().roles.find((r) => r.id === id)?.name ?? "");
}

function entry(s: DemoShare): ShareEntry {
  return {
    principal_kind: s.kind, principal_id: s.id, name: nameOf(s.kind, s.id),
    permission: s.permission, created_at: s.at,
  };
}

export function fileAccess(user: User, id: number): FileAccess {
  const file = requireManager(user, id);
  return {
    owner: db().users.find((u) => u.id === ownerId(file))?.email,
    entries: sharesOn(id).map(entry),
    inherited: chain(file).slice(1).flatMap((f) =>
      sharesOn(f.id).map((s) => ({ ...entry(s), folder_id: f.id, folder_name: f.name }))),
  };
}

type Change = Principal & { permission?: Permission };

export function changeShares(user: User, ids: number[], add: Change[], remove: Change[]) {
  const files = ids.map((id) => requireManager(user, id));
  for (const file of files) {
    if (file.origin === "discovered" && add.some((c) => c.permission === "edit")) {
      throw new ApiError(400, "indexed content can only be shared to view");
    }
  }
  for (const id of ids) grant(user, id, add, remove);
}

/** Applies checked changes (also used for a new item's visibility). */
export function grant(user: User, fileId: number, add: Change[], remove: Change[] = []) {
  const state = db();
  const same = (s: DemoShare, c: Change) =>
    s.file_id === fileId && s.kind === c.principal_kind && s.id === c.principal_id;
  state.shares = state.shares.filter((s) => ![...add, ...remove].some((c) => same(s, c)));
  for (const c of add) {
    state.shares.push({
      file_id: fileId, kind: c.principal_kind, id: c.principal_id,
      permission: c.permission ?? "view", by: user.email, at: new Date().toISOString(),
    });
  }
}

const newestFirst = (a: SharedItem, b: SharedItem) => b.shared_at.localeCompare(a.shared_at);

export function sharedWithMe(user: User): SharedItem[] {
  return db().files.flatMap((f) => {
    const mine = sharesOn(f.id).filter((s) => applies(s, user));
    if (mine.length === 0 || ownerId(f) === user.id || accessRank(user, fileById(f.parent_id), false) > 0) return [];
    const newest = mine.reduce((a, b) => (b.at > a.at ? b : a));
    return [{
      ...view(user, f), parent_id: null, shared_by: newest.by, shared_at: newest.at,
      permission: mine.some((s) => s.permission === "edit") ? "edit" as const : "view" as const,
    }];
  }).sort(newestFirst);
}

export function sharedByMe(user: User): SharedItem[] {
  return db().files.flatMap((f) => {
    const shares = sharesOn(f.id);
    if (shares.length === 0 || ownerId(f) !== user.id) return [];
    return [{
      ...view(user, f), entries: shares.map(entry),
      shared_at: shares.reduce((a, s) => (s.at > a ? s.at : a), ""),
    }];
  }).sort(newestFirst);
}

// --- Storage use (mirrors backend/internal/store/usage.go) ------------------

const TYPES: FileType[] = ["image", "video", "audio", "document", "archive", "other"];

export function fileType(mime: string): FileType {
  const [kind, sub = ""] = mime.toLowerCase().split(";")[0].trim().split("/");
  if (kind === "image" || kind === "video" || kind === "audio") return kind;
  if (kind === "text") return "document";
  if (sub.startsWith("epub")) return "document"; // application/epub+zip
  if (/zip|x-tar|x-gtar|x-7z|rar|x-bzip|x-xz|zstd/.test(sub)) return "archive";
  if (/pdf|msword|ms-excel|ms-powerpoint|officedocument|opendocument|rtf|json|xml/.test(sub)) return "document";
  return "other";
}

const ownFiles = (userId: number) =>
  db().files.filter((f) => !f.is_dir && f.origin !== "discovered" && ownerId(f) === userId);
const bytesOf = (files: { size_bytes: number }[]) => files.reduce((n, f) => n + f.size_bytes, 0);

export const totals = (files: { size_bytes: number }[]) => ({ files: files.length, bytes: bytesOf(files) });

const byType = (files: SeedFile[]): TypeUsage[] =>
  TYPES.map((type) => ({ type, ...totals(files.filter((f) => fileType(f.mime_type) === type)) }))
    .filter((t) => t.files > 0).sort((a, b) => b.bytes - a.bytes);

const largest = (files: SeedFile[]): LargeFile[] =>
  files.filter((f) => f.size_bytes > 0).sort((a, b) => b.size_bytes - a.size_bytes || a.id - b.id)
    .slice(0, 10).map((f) => ({ ...plain(f), folder: fileById(f.parent_id)?.name }));

/** What the whole pool holds; file names only for those who see all files. */
export function poolContent(user: User): PoolContent {
  const all = db().files;
  const files = all.filter((f) => !f.is_dir);
  const accounts = [...new Set(files.map((f) => f.account_id ?? null))].sort((a, b) => (a ?? 0) - (b ?? 0));
  return {
    files: files.length,
    folders: all.length - files.length,
    logical_bytes: bytesOf(files),
    by_origin: {
      managed: totals(files.filter((f) => f.origin !== "discovered")),
      discovered: totals(files.filter((f) => f.origin === "discovered")),
    },
    by_account: accounts.map((id) => ({ account_id: id, ...totals(files.filter((f) => (f.account_id ?? null) === id)) })),
    by_type: byType(files),
    trash: totals(db().trash.flatMap((t) => t.files).filter((f) => !f.is_dir)),
    versions: totals(db().versions),
    waiting: totals(db().requests.flatMap((q) => q.files).filter((f) => f.waiting)),
    ...(user.privileges.includes("files.all") && { largest: largest(files) }),
  };
}

export function myUsage(user: User): Omit<MyUsage, "available_bytes" | "unlimited"> {
  const files = ownFiles(user.id);
  const deleted = db().trash.filter((t) => t.owner_id === user.id).flatMap((t) => t.files).filter((f) => !f.is_dir);
  const ids = new Set([...files, ...deleted].map((f) => f.id));
  return {
    files: files.length,
    bytes: bytesOf(files),
    types: byType(files),
    largest: largest(files),
    trash: totals(deleted),
    versions: totals(db().versions.filter((v) => ids.has(v.file_id))),
    waiting: totals(db().requests.filter((q) => q.created_by === user.email).flatMap((q) => q.files).filter((f) => f.waiting)),
    shared_by_me: sharedByMe(user).length,
    shared_with_me: sharedWithMe(user).length,
  };
}

export function usageByUser(): UserTotal[] {
  return db().users.map((u) => {
    const files = ownFiles(u.id);
    return { user_id: u.id, email: u.email, files: files.length, bytes: bytesOf(files) };
  }).sort((a, b) => b.bytes - a.bytes || b.files - a.files || a.email.localeCompare(b.email));
}

export function seesPool(user: User): boolean {
  return user.privileges.includes("files.all") || user.privileges.includes("providers.manage");
}

export function requirePool(user: User) {
  if (!seesPool(user)) {
    throw new ApiError(403, "pool capacity is for people who manage all files or storage accounts; see /api/me/usage for your own");
  }
}

export function directory(user: User, q: string) {
  const text = q.trim().toLowerCase();
  return {
    users: text.length < 2 ? [] : db().users
      .filter((u) => u.id !== user.id && u.email.toLowerCase().includes(text))
      .slice(0, 10).map((u) => ({ id: u.id, email: u.email })),
    roles: db().roles.map((r) => ({ id: r.id, name: r.name })),
  };
}
