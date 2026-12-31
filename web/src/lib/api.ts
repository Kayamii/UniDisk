// Typed client for the UniDisk backend. The token is kept in localStorage and
// attached as a bearer header on every request.
//
// In the public demo build (VITE_DEMO=1) every call below is served by an
// in-browser stand-in instead of the network; see lib/demo.

import { searchParams, type SearchFilters } from "./search";
import { isDemo } from "./demo";

// Privilege strings mirror the backend's store.Privilege constants.
export type Privilege =
  | "files.view"
  | "files.upload"
  | "files.download"
  | "files.delete"
  | "files.all"
  | "providers.manage"
  | "users.manage"
  | "roles.manage"
  | "settings.manage"
  | "shares.manage";

export interface User {
  id: number;
  email: string;
  role_id: number | null;
  role_name: string;
  must_change_password: boolean;
  privileges: Privilege[];
  created_at: string;
}

export interface Role {
  id: number;
  name: string;
  is_system: boolean;
  privileges: Privilege[];
}

export interface Account {
  id: number;
  provider: string;
  display_name: string;
  status: string;
  quota_bytes: number;
  used_bytes: number;
  priority: number;
  created_at: string;
  /** How often it's scanned again by itself; absent when off. */
  sync_interval_minutes?: number;
  /** When it's scanned again by itself, if it is. */
  next_sync_at?: string;
  /** Files sent for upload requests that wait there for review. */
  waiting_files?: number;
}

export interface FileNode {
  id: number;
  parent_id: number | null;
  name: string;
  is_dir: boolean;
  size_bytes: number;
  mime_type: string;
  account_id?: number;
  created_at: string;
  updated_at: string;
  /**
   * "managed": created through UniDisk. "discovered": found in a provider
   * account by a scan; read-only in UniDisk. Absent means managed.
   */
  origin?: "managed" | "discovered";
  /** False for provider objects with no byte content (e.g. Google Docs). */
  downloadable?: boolean;
  provider_created_at?: string;
  provider_modified_at?: string;
  discovered_at?: string;
  /** When a scan last confirmed this item. */
  last_synced_at?: string;
  /** What the signed-in user can do with it (listings and search). */
  access?: Access;
  /** Whether they can rename, move and delete it (privileges still apply). */
  can_modify?: boolean;
  /** Shared, itself or through a folder above (only told to who manages it). */
  shared?: boolean;
  /** Owner's email, where everyone's items are listed. */
  owner?: string;
  /** One of the signed-in user's favorites. */
  favorite?: boolean;
}

/** A folder on the way to a search result. */
export interface PathFolder {
  id: number;
  name: string;
  access: Access;
  shared?: boolean;
}

/** A found item, with the folders it's in from the first one the user can open. */
export interface SearchResult extends FileNode {
  path: PathFolder[];
}

/** A file the signed-in user used lately, and how. */
export interface RecentItem extends SearchResult {
  used: "opened" | "downloaded" | "uploaded";
  used_at: string;
}

/** view: open and download; edit: also change what's inside; full: owner or admin. */
export type Access = "view" | "edit" | "full";
export type Permission = "view" | "edit";
export type PrincipalKind = "user" | "role" | "everyone";

/** Someone to share with: a user, everyone with a role, or every user (id 0). */
export interface Principal {
  principal_kind: PrincipalKind;
  principal_id: number;
  /** Email, role name or "Everyone". */
  name: string;
}

export interface ShareEntry extends Principal {
  permission: Permission;
  created_at: string;
}

export interface FileAccess {
  /** Email; absent for indexed content, which has no owner. */
  owner?: string;
  entries: ShareEntry[];
  /** Shares on folders above, which apply to the item too. */
  inherited: (ShareEntry & { folder_id: number; folder_name: string })[];
}

/** What a move changes. Names only come to who manages the items and the folder. */
export interface MoveEffects {
  /** How many of the items will belong to someone else. */
  owner_changes: number;
  new_owner?: string;
  audience_changes: boolean;
  changes: (Principal & { from: Access | "none"; to: Access | "none"; items: number })[];
}

/** A row of "Shared with me" (permission, shared_by) or "Shared by me" (entries). */
export interface SharedItem extends FileNode {
  permission?: Permission;
  shared_by?: string;
  shared_at: string;
  entries?: ShareEntry[];
}

/** Who should see a new top-level item. */
export interface Visibility {
  mode: "private" | "everyone" | "custom";
  /** For custom: the users and roles. */
  people: Principal[];
  permission: Permission;
}

export interface Page { limit: number; offset: number }

export const isDiscovered = (f: FileNode) => f.origin === "discovered";
export const isDownloadable = (f: FileNode) => !f.is_dir && f.downloadable !== false;

export type ScanStatus = "queued" | "running" | "completed" | "failed" | "cancelled";

/** One discovery pass over a provider account. */
export interface Scan {
  id: number;
  account_id: number;
  status: ScanStatus;
  items_seen: number;
  items_added: number;
  items_updated: number;
  items_removed: number;
  folders_done: number;
  folders_total: number;
  error?: string;
  created_at: string;
  started_at?: string;
  updated_at?: string;
  finished_at?: string;
}

export interface CredentialField {
  key: string;
  label: string;
  type: "text" | "password" | "oauth";
  required: boolean;
  help?: string;
}

export interface ProviderDescriptor {
  name: string;
  title: string;
  fields: CredentialField[];
  oauth: boolean;
}

export type AccountRef = Pick<Account, "id" | "provider"> & { display_name?: string };

export interface AccountSummary {
  id: number;
  provider: string;
  display_name: string;
  status: string;
  quota_bytes: number;
  used_bytes: number;
}

export interface Settings {
  fill_threshold_pct: number;
  /** Who sees new top-level items unless the uploader chooses. */
  default_upload_visibility: "private" | "everyone";
  /** How long deleted items stay in the recycle bin; 0 deletes them right away. */
  trash_retention_days: number;
  /** How many older versions of a file are kept (1 to 100). */
  versions_keep: number;
  /** For how many days after they were replaced; 0: no limit. */
  versions_max_age_days: number;
  /** Large files are sent in chunks of this size (5 to 60). */
  upload_chunk_mb: number;
  /** How long such an upload may pause (1 to 144). */
  upload_session_ttl_hours: number;
  /** How many uploads can be on their way at a time: one person's, and all. */
  max_concurrent_uploads_per_user: number;
  max_concurrent_uploads: number;
  /** The most a folder can hold to be downloaded as a ZIP: files and folders, and their size. */
  zip_max_files: number;
  zip_max_gb: number;
  /** Compress all uploaded files that get smaller, not just chosen ones. */
  compression_auto: boolean;
}

/** A large file that's being sent in chunks. */
export interface UploadSession {
  id: string;
  name: string;
  parent_id: number | null;
  size_bytes: number;
  chunk_size: number;
  /** How much of it is stored. */
  offset: number;
  status: "active" | "completed" | "failed";
  /** The last chunk is still being stored. */
  busy?: boolean;
  /** A part is on its way, or came in just now. */
  sending?: boolean;
  error?: string;
  /** What it became, except in the list of transfers, unless that's gone by now. */
  file?: FileNode;
  /** Its content became a new version of a file. */
  replaced?: boolean;
  created_at: string;
  /** When the last part came in, or when it ended. */
  updated_at: string;
  expires_at: string;
}

/** A download on its way, in this browser or another program. */
export interface DownloadTransfer {
  id: number;
  file_id: number;
  name: string;
  size_bytes: number;
  sent_bytes: number;
  started_at: string;
  /** The API key it uses, if any. */
  api_key?: string;
}

export interface Transfers {
  uploads: UploadSession[];
  downloads: DownloadTransfer[];
}

/** What a file contains, or contained before. */
export interface FileVersion {
  /** Absent for the current content. */
  id?: number;
  size_bytes: number;
  mime_type: string;
  uploaded_at: string;
  /** Email; empty if they're gone or it isn't the user's to know. */
  uploaded_by: string;
  replaced_at?: string;
}

export interface FileVersions {
  current: FileVersion;
  /** The last replaced first. */
  versions: FileVersion[];
  can_delete: boolean;
  keep: number;
  max_age_days: number;
}

/** An item whose name is taken by something to upload. */
export interface NameConflict {
  id: number;
  name: string;
  is_dir: boolean;
}

/** What to do with a file to upload whose name is taken. */
export interface UploadChoice {
  /** The file it becomes the new content of. */
  replace?: number;
  /** That file's name, if it differs. */
  name?: string;
  /** Gets a number after its name if that's taken. */
  rename?: boolean;
}

/** An item in the recycle bin. */
export interface TrashItem {
  id: number;
  name: string;
  is_dir: boolean;
  mime_type: string;
  /** How many files it is or holds, and their size. */
  files: number;
  size_bytes: number;
  deleted_at: string;
  /** When it's deleted for good. */
  expires_at: string;
  /** Emails; who deleted it is empty once they're gone, the owner if it isn't yours to know. */
  deleted_by: string;
  owner: string;
  /** The folder restoring puts it in; null for its owner's top level. */
  folder_id: number | null;
  folder?: string;
  /** Whether the user may delete it for good. */
  can_purge: boolean;
}

export interface APIKey {
  id: number;
  name: string;
  key_prefix: string;
  privileges: Privilege[];
  created_at: string;
  expires_at: string | null;
  last_used_at: string | null;
}

export interface PresignedURL {
  id: number;
  token: string;
  file_id: number;
  file_name: string;
  created_at: string;
  expires_at: string | null;
  downloads: number;
  url: string;
  /** Email of who made it, in lists. */
  created_by?: string;
  /** False while whoever made it can't open the file themselves. */
  working: boolean;
  is_dir: boolean;
  /** A note that visitors don't see. */
  label: string;
  has_password: boolean;
  max_downloads: number | null;
  /** Unavailable is what `working` is about. */
  status: "working" | "unavailable" | "used_up" | "expired" | "revoked";
  last_used_at: string | null;
  revoked_at: string | null;
  /** In the last 90 days. */
  visitors: number;
  /** Else the link can only be revoked, and `url` is empty. */
  can_change: boolean;
}

/** What can be chosen for a public link. What's left out stays as it is. */
export interface LinkOptions {
  label?: string;
  /** "" for none. */
  password?: string;
  /** 0 for no limit. */
  max_downloads?: number;
  /** 0 for no end. */
  expires_in_hours?: number;
}

export interface LinkEvent {
  at: string;
  kind: "opened" | "downloaded";
  client: "computer" | "phone" | "program";
  name: string;
  /** 1, 2…: which uses are the same visitor's. */
  visitor: number;
}

/** An address where people without an account can send files into a folder. */
export interface UploadRequest {
  id: number;
  url: string;
  /** Null once the folder was deleted for good. */
  folder_id: number | null;
  /** Empty if the user can't see the folder now. */
  folder_name: string;
  title: string;
  message: string;
  has_password: boolean;
  created_at: string;
  expires_at: string | null;
  last_used_at: string | null;
  revoked_at: string | null;
  max_files: number;
  max_file_bytes: number;
  /** Lowercase, without a dot. Empty: any. */
  allowed_ext: string[];
  require_review: boolean;
  received: number;
  /** Of those received, for review. */
  waiting: number;
  /** Unavailable: its folder is gone, or whoever made it can't add to it now. */
  status: "working" | "unavailable" | "full" | "expired" | "revoked";
  mine: boolean;
  /** Email of who made it, if that's someone else. */
  created_by?: string;
}

/** What can be chosen for an upload request. What's left out stays as it is. */
export interface RequestOptions {
  title?: string;
  message?: string;
  /** "" for none. */
  password?: string;
  /** 0 for no end. */
  expires_in_hours?: number;
  max_files?: number;
  max_file_bytes?: number;
  allowed_ext?: string[];
  require_review?: boolean;
}

export interface ReceivedFile {
  id: number;
  name: string;
  size_bytes: number;
  mime_type: string;
  /** For review; else it was added to the folder. */
  waiting: boolean;
  received_at: string;
  /** As they say; can be empty. */
  sender_name: string;
  sender_email: string;
}

export interface PoolStats {
  total_bytes: number;
  used_bytes: number;
  available_bytes: number;
  account_count: number;
  accounts: AccountSummary[];
  /** Missing if the server couldn't read it. */
  content?: PoolContent;
}

/** What UniDisk found when it checked that what it stored is still at the providers. */
export interface Integrity {
  /** Uploaded contents, and how many of them were checked at least once. */
  objects: number;
  checked: number;
  /** Files, and older versions of files, with a problem. */
  affected: number;
  /** The first of them; none without files.all. */
  problems: IntegrityProblem[];
  /** Whether those with a problem are being checked again. */
  checking: boolean;
  /** Accounts that couldn't be reached when they were checked again. */
  unreachable: number[];
}

/** What compression does for a file, for what's in a folder, or for everything. */
export interface Compression {
  /** Files that are compressed, their size, and what they take up. */
  files: number;
  original_bytes: number;
  stored_bytes: number;
  queued: number;
  queued_bytes: number;
  /** How many of the queued ones wait after a failure. */
  failing: number;
  /** Files wait because the server's disk is too full to work on them. */
  no_space: boolean;
  /** The others that were asked for, by why they aren't compressed; missing for everything. */
  skipped?: Partial<Record<CompressionSkip, number>>;
}

export type CompressionSkip = "type" | "small" | "no_gain" | "no_space" | "problem" | "failed";

export interface IntegrityProblem {
  status: "missing" | "changed";
  account_id: number;
  name: string;
  size_bytes: number;
  /** null for a file that waits for review. */
  file_id: number | null;
  old_version: boolean;
  in_trash: boolean;
  folder: string;
  owner: string;
  checked_at: string;
}

export interface Totals {
  files: number;
  bytes: number;
}

/** Everything UniDisk knows of; up to a minute old, except `largest`. */
export interface PoolContent {
  files: number;
  folders: number;
  logical_bytes: number;
  by_origin: { managed: Totals; discovered: Totals };
  /** Only accounts with files; null for uploads whose account was disconnected. */
  by_account: ({ account_id: number | null } & Totals)[];
  /** Most bytes first. */
  by_type: TypeUsage[];
  /** In the recycle bin, not counted above. */
  trash: Totals;
  /** Older versions of all files, not counted above. */
  versions: Totals;
  /** Sent for upload requests and not reviewed yet, not counted above. */
  waiting: Totals;
  /** The 10 largest files; only for those who may see all files. */
  largest?: LargeFile[];
}

export type FileType = "image" | "video" | "audio" | "document" | "archive" | "other";

export interface TypeUsage extends Totals {
  type: FileType;
}

/** A file with the name of the folder it's in (none at the top). */
export type LargeFile = FileNode & { folder?: string };

/** What the signed-in user stores: everything in their own folders. */
export interface MyUsage {
  files: number;
  bytes: number;
  /** Most bytes first. */
  types: TypeUsage[];
  /** Their 10 largest files. */
  largest: LargeFile[];
  shared_by_me: number;
  shared_with_me: number;
  /** In the recycle bin, not counted above. */
  trash: Totals;
  /** Older versions of their files, not counted above. */
  versions: Totals;
  /** Sent for their upload requests and not reviewed yet, not counted above. */
  waiting: Totals;
  /** Free space for everyone together. */
  available_bytes: number;
  /** Some of the storage has no known size limit. */
  unlimited: boolean;
}

export interface UserTotal {
  user_id: number;
  email: string;
  files: number;
  bytes: number;
}

const TOKEN_KEY = "unidisk_token";

export function getToken(): string | null {
  return localStorage.getItem(TOKEN_KEY);
}
export function setToken(token: string) {
  localStorage.setItem(TOKEN_KEY, token);
}
export function clearToken() {
  localStorage.removeItem(TOKEN_KEY);
}

/** ApiError carries the HTTP status alongside the server's message. */
export class ApiError extends Error {
  status: number;
  constructor(status: number, message: string) {
    super(message);
    this.status = status;
  }
}

// The demo backend is imported dynamically so that a normal build — where
// isDemo is statically false — never pulls it into the bundle.
type DemoBackend = typeof import("./demo/backend");
let demoModule: Promise<DemoBackend> | null = null;
function demo(): Promise<DemoBackend> {
  if (!demoModule) demoModule = import("./demo/backend");
  return demoModule;
}

async function request<T>(
  method: string,
  path: string,
  body?: unknown,
  onResponse?: (res: Response) => void
): Promise<T> {
  if (isDemo) return (await demo()).handle<T>(method, path, body);

  const headers: Record<string, string> = {};
  const token = getToken();
  if (token) headers["Authorization"] = `Bearer ${token}`;
  if (body !== undefined) headers["Content-Type"] = "application/json";

  const res = await fetch(path, {
    method,
    headers,
    body: body !== undefined ? JSON.stringify(body) : undefined,
  }).catch(() => {
    throw new ApiError(0, "Can’t reach UniDisk. Check your connection and try again.");
  });

  onResponse?.(res);
  if (res.status === 204) return undefined as T;

  const text = await res.text();
  let data;
  try {
    data = text ? JSON.parse(text) : undefined;
  } catch {
    // Not from UniDisk: a proxy in front of it gave up waiting, say.
    throw new ApiError(res.status, res.status === 502 || res.status === 504 || res.status === 524
      ? "The server didn’t answer in time. It may still be working on it, so check again in a moment."
      : `Unexpected answer from the server (${res.status}).`);
  }
  if (!res.ok) {
    throw new ApiError(res.status, data?.error ?? `request failed (${res.status})`);
  }
  return data as T;
}

function pageQuery(page?: Page): string {
  return page ? `?limit=${page.limit}&offset=${page.offset}` : "";
}

export const idsOf = (v: Visibility, kind: PrincipalKind) =>
  v.people.filter((p) => p.principal_kind === kind).map((p) => p.principal_id);

interface AuthResponse {
  token: string;
  user: User;
}

export const api = {
  // Auth
  login: (email: string, password: string) =>
    request<AuthResponse>("POST", "/api/auth/login", { email, password }),
  me: () => request<User>("GET", "/api/auth/me"),
  changePassword: (currentPassword: string, newPassword: string) =>
    request<void>("POST", "/api/auth/change-password", {
      current_password: currentPassword,
      new_password: newPassword,
    }),

  // Users & roles (admin)
  users: () => request<User[]>("GET", "/api/users"),
  createUser: (email: string, password: string, roleId: number) =>
    request<User>("POST", "/api/users", { email, password, role_id: roleId }),
  setUserRole: (id: number, roleId: number) =>
    request<void>("PUT", `/api/users/${id}/role`, { role_id: roleId }),
  resetUserPassword: (id: number, password: string) =>
    request<void>("PUT", `/api/users/${id}/password`, { password }),
  deleteUser: (id: number) => request<void>("DELETE", `/api/users/${id}`),

  roles: () => request<Role[]>("GET", "/api/roles"),
  allPrivileges: () => request<Privilege[]>("GET", "/api/privileges"),
  createRole: (name: string, privileges: Privilege[]) =>
    request<Role>("POST", "/api/roles", { name, privileges }),
  updateRole: (id: number, privileges: Privilege[]) =>
    request<Role>("PUT", `/api/roles/${id}`, { privileges }),
  deleteRole: (id: number) => request<void>("DELETE", `/api/roles/${id}`),

  // Providers & accounts
  providers: () => request<ProviderDescriptor[]>("GET", "/api/providers"),
  /** People who don't manage the pool get only id and provider of each. */
  accountRefs: () => request<AccountRef[]>("GET", "/api/accounts"),
  accounts: () => request<Account[]>("GET", "/api/accounts"),
  addAccount: (provider: string, displayName: string, credentials: Record<string, string>) =>
    request<Account>("POST", "/api/accounts", {
      provider,
      display_name: displayName,
      credentials,
    }),
  deleteAccount: (id: number) => request<void>("DELETE", `/api/accounts/${id}`),
  // Returns the provider consent URL to send the browser to for the
  // one-click "Connect" flow. Pass accountId to re-authorize an existing
  // account (keeps its files linked) instead of adding a new one.
  oauthStart: (provider: string, accountId?: number) =>
    request<{ url: string }>(
      "GET",
      `/api/oauth/${provider}/start${accountId ? `?account=${accountId}` : ""}`,
    ),

  version: () => request<{ version: string }>("GET", "/api/version"),

  // Discovery: index content that already exists in an account.
  scans: () => request<Scan[]>("GET", "/api/scans"),
  startScan: (accountId: number) => request<Scan>("POST", `/api/accounts/${accountId}/scan`),
  stopScan: (accountId: number) => request<Scan>("DELETE", `/api/accounts/${accountId}/scan`),
  /** Scans the account again every so many minutes; 0 turns it off. */
  setSyncInterval: (accountId: number, minutes: number) =>
    request<void>("PUT", `/api/accounts/${accountId}`, { sync_interval_minutes: minutes }),

  // Files. Pass a page to fetch a window of a large folder. mineOnly keeps
  // an admin's top level to their own items; listing: see listingParams.
  files: (parent?: number | null, page?: Page, mineOnly = false, listing?: Record<string, string>) => {
    const q = new URLSearchParams(listing);
    if (parent != null) q.set("parent", String(parent));
    else if (mineOnly) q.set("owner", "me");
    if (page) {
      q.set("limit", String(page.limit));
      q.set("offset", String(page.offset));
    }
    const qs = q.toString();
    return request<FileNode[]>("GET", `/api/files${qs ? `?${qs}` : ""}`);
  },
  /** A page of what matches; next continues after it, if there may be more. */
  searchFiles: async (query: string, filters: SearchFilters, cursor?: string) => {
    let next: string | undefined;
    const items = await request<SearchResult[]>("GET", `/api/files/search?${searchParams(query, filters, cursor)}`, undefined,
      (res) => { next = res.headers.get("X-Next-Cursor") ?? undefined; });
    return { items, next };
  },
  recentFiles: () => request<RecentItem[]>("GET", "/api/files/recent"),
  favorites: (listing: Record<string, string>) =>
    request<SearchResult[]>("GET", `/api/files/favorites?${new URLSearchParams(listing)}`),
  setFavorite: (id: number, on: boolean) => request<void>(on ? "PUT" : "DELETE", `/api/files/${id}/favorite`),
  createFolder: (name: string, parentId: number | null, visibility?: Visibility) =>
    request<FileNode>("POST", "/api/files/folder", {
      name, parent_id: parentId,
      ...(visibility && {
        visibility: visibility.mode, permission: visibility.permission,
        users: idsOf(visibility, "user"), roles: idsOf(visibility, "role"),
      }),
    }),
  renameFile: (id: number, name: string) =>
    request<void>("PUT", `/api/files/${id}`, { name }),
  /** Moves all of them, or none; null is the top level. */
  moveFiles: (ids: number[], parentId: number | null) =>
    request<void>("POST", "/api/files/move", { ids, parent_id: parentId }),
  /** What moving them would change for people; rejects if the move would be refused. */
  previewMove: (ids: number[], parentId: number | null) =>
    request<MoveEffects>("POST", "/api/files/move", { ids, parent_id: parentId, dry_run: true }),
  /** Without keep, it depends on the server whether it's for good; with keep, it's refused (409) if there's no recycle bin. */
  deleteFile: (id: number, keep = false) => request<void>("DELETE", `/api/files/${id}${keep ? "?permanent=false" : ""}`),

  // Older versions
  versions: (id: number) => request<FileVersions>("GET", `/api/files/${id}/versions`),
  restoreVersion: (id: number, version: number) =>
    request<FileNode>("POST", `/api/files/${id}/versions/${version}/restore`),
  deleteVersion: (id: number, version: number) => request<void>("DELETE", `/api/files/${id}/versions/${version}`),
  /** Which of the names are taken in a folder, or at the user's own top level. */
  conflicts: async (parentId: number | null, names: string[]) => {
    const taken: NameConflict[] = [];
    for (let i = 0; i < names.length; i += 500) { // the most one request may ask for
      taken.push(...await request<NameConflict[]>("POST", "/api/files/conflicts", { parent_id: parentId, names: names.slice(i, i + 500) }));
    }
    return taken;
  },

  // The recycle bin
  trash: (everyones: boolean, page: Page) =>
    request<TrashItem[]>("GET", `/api/trash${pageQuery(page)}${everyones ? "&owner=all" : ""}`),
  /** Says where it is now, and under what name. */
  restore: (id: number) =>
    request<{ id: number; name: string; parent_id: number | null; folder?: string }>("POST", `/api/trash/${id}/restore`),
  purge: (id: number) => request<void>("DELETE", `/api/trash/${id}`),
  emptyTrash: (everyones: boolean) => request<void>("DELETE", `/api/trash${everyones ? "?owner=all" : ""}`),

  // Sharing
  sharedWithMe: (page?: Page) =>
    request<SharedItem[]>("GET", `/api/files/shared-with-me${pageQuery(page)}`),
  sharedByMe: (page?: Page) =>
    request<SharedItem[]>("GET", `/api/files/shared-by-me${pageQuery(page)}`),
  fileAccess: (id: number) => request<FileAccess>("GET", `/api/files/${id}/access`),
  share: (id: number, who: Principal, permission: Permission) =>
    request<void>("PUT", "/api/files/access", {
      ids: [id], add: [{ principal_kind: who.principal_kind, principal_id: who.principal_id, permission }],
    }),
  unshare: (id: number, who: Principal) =>
    request<void>("PUT", "/api/files/access", {
      ids: [id], remove: [{ principal_kind: who.principal_kind, principal_id: who.principal_id }],
    }),
  /** Users (from 2 characters) and all roles, for choosing whom to share with. */
  directory: (q: string) =>
    request<{ users: { id: number; email: string }[]; roles: { id: number; name: string }[] }>(
      "GET", `/api/directory?q=${encodeURIComponent(q)}`),

  // Stats
  stats: () => request<PoolStats>("GET", "/api/stats"),
  userStats: () => request<UserTotal[]>("GET", "/api/stats/users"),
  integrity: () => request<Integrity>("GET", "/api/integrity"),
  // Compression
  compression: () => request<Compression>("GET", "/api/compression"),
  fileCompression: (id: number) => request<Compression>("GET", `/api/files/${id}/compression`),
  compress: (id: number) => request<Compression>("POST", `/api/files/${id}/compression`),
  stopCompressing: (id: number) => request<Compression>("DELETE", `/api/files/${id}/compression`),
  checkIntegrity: () => request<void>("POST", "/api/integrity/check"),
  myUsage: () => request<MyUsage>("GET", "/api/me/usage"),

  // Settings. An update changes only the fields it carries.
  getSettings: () => request<Settings>("GET", "/api/settings"),
  updateSettings: (s: Partial<Settings>) => request<Settings>("PUT", "/api/settings", s),

  // API keys
  apiKeys: () => request<APIKey[]>("GET", "/api/keys"),
  grantableKeyPrivileges: () => request<Privilege[]>("GET", "/api/keys/grantable"),
  createApiKey: (name: string, privileges: Privilege[], expiresInDays: number) =>
    request<{ key: string; api_key: APIKey }>("POST", "/api/keys", {
      name, privileges, expires_in_days: expiresInDays,
    }),
  deleteApiKey: (id: number) => request<void>("DELETE", `/api/keys/${id}`),

  // Presigned share links
  /** Links to one item: all of them for its owner, else the user's own. */
  presigned: (fileId: number) => request<PresignedURL[]>("GET", `/api/presigned?file_id=${fileId}`),
  /** The user's own links, or everyone's (shares.manage). */
  allPresigned: (everyone: boolean) => request<PresignedURL[]>("GET", `/api/presigned${everyone ? "?all=1" : ""}`),
  createPresigned: (fileId: number, options: LinkOptions) =>
    request<PresignedURL>("POST", "/api/presigned", { file_id: fileId, ...options }),
  changePresigned: (id: number, options: LinkOptions) => request<PresignedURL>("PUT", `/api/presigned/${id}`, options),
  presignedActivity: (id: number) => request<LinkEvent[]>("GET", `/api/presigned/${id}/activity`),
  deletePresigned: (id: number) => request<void>("DELETE", `/api/presigned/${id}`),

  // Upload requests: people without an account send files
  uploadRequests: () => request<UploadRequest[]>("GET", "/api/upload-requests"),
  createUploadRequest: (folderId: number, options: RequestOptions) =>
    request<UploadRequest>("POST", "/api/upload-requests", { folder_id: folderId, ...options }),
  changeUploadRequest: (id: number, options: RequestOptions) => request<UploadRequest>("PUT", `/api/upload-requests/${id}`, options),
  closeUploadRequest: (id: number) => request<void>("DELETE", `/api/upload-requests/${id}`),
  /** How many files wait, sent for the user's own requests. */
  waitingFiles: () => request<{ waiting: number }>("GET", "/api/upload-requests/waiting"),
  /** The last 500, what waits first. */
  receivedFiles: (id: number) => request<ReceivedFile[]>("GET", `/api/upload-requests/${id}/files`),
  /** top_level: the folder is gone, so they're among the user's own files. failed ones still wait. */
  reviewFiles: (id: number, what: { accept?: number[]; reject?: number[] }) =>
    request<{ added: number; rejected: number; failed: number; top_level: boolean }>("POST", `/api/upload-requests/${id}/review`, what),

  // Large files in chunks; see lib/chunkedUpload.
  startUpload: (file: File, parentId: number | null, visibility?: Visibility, choice?: UploadChoice) =>
    request<UploadSession>("POST", "/api/uploads", {
      name: file.name, parent_id: parentId, size: file.size, mime: file.type,
      ...(choice?.rename && { on_conflict: "rename" }),
      ...(choice?.replace != null && { replace_id: choice.replace }),
      ...(visibility && {
        visibility: visibility.mode, permission: visibility.permission,
        users: idsOf(visibility, "user"), roles: idsOf(visibility, "role"),
      }),
    }),
  uploadSession: (id: string) => request<UploadSession>("GET", `/api/uploads/${id}`),
  transfers: () => request<Transfers>("GET", "/api/transfers"),
  cancelUpload: (id: string) => request<void>("DELETE", `/api/uploads/${id}`),

  /**
   * Upload streams a File to the backend (which streams it to a provider).
   * Uses XMLHttpRequest because fetch() cannot report upload progress.
   * onProgress receives loaded/total bytes and bytes-per-second.
   */
  upload(
    file: File,
    parent: number | null,
    onProgress?: (p: { loaded: number; total: number; bps: number }) => void,
    visibility?: Visibility,
    choice?: UploadChoice,
    signal?: AbortSignal
  ): Promise<FileNode> {
    if (isDemo) return demo().then((d) => d.demoUpload(file, parent, onProgress, visibility, choice, signal));

    return new Promise<FileNode>((resolve, reject) => {
      const xhr = new XMLHttpRequest();
      const q = new URLSearchParams();
      if (parent != null) q.set("parent", String(parent));
      if (visibility) {
        q.set("visibility", visibility.mode);
        q.set("permission", visibility.permission);
        if (visibility.mode === "custom") {
          q.set("users", idsOf(visibility, "user").join(","));
          q.set("roles", idsOf(visibility, "role").join(","));
        }
      }
      if (choice?.rename) q.set("on_conflict", "rename");
      if (choice?.replace != null) xhr.open("PUT", `/api/files/${choice.replace}/content`);
      else xhr.open("POST", `/api/files/upload?${q}`);
      xhr.setRequestHeader("X-Filename", encodeURIComponent(file.name));
      xhr.setRequestHeader("Content-Type", file.type || "application/octet-stream");
      const token = getToken();
      if (token) xhr.setRequestHeader("Authorization", `Bearer ${token}`);

      const startedAt = Date.now();
      xhr.upload.onprogress = (e) => {
        if (!onProgress || !e.lengthComputable) return;
        const seconds = Math.max(0.001, (Date.now() - startedAt) / 1000);
        onProgress({ loaded: e.loaded, total: e.total, bps: e.loaded / seconds });
      };
      xhr.onload = () => {
        let data;
        try {
          data = JSON.parse(xhr.responseText);
        } catch {
          // Not from UniDisk: a proxy's own error page, say.
          reject(new ApiError(xhr.status, xhr.status === 413
            ? "the file is larger than a proxy in front of UniDisk allows"
            : `upload failed (${xhr.status})`));
          return;
        }
        if (xhr.status >= 200 && xhr.status < 300) resolve(data as FileNode);
        else reject(new ApiError(xhr.status, data?.error ?? "upload failed"));
      };
      xhr.onerror = () => reject(new ApiError(0, "network error during upload"));
      xhr.onabort = () => reject(new ApiError(0, "upload interrupted"));
      signal?.addEventListener("abort", () => xhr.abort());
      if (signal?.aborted) xhr.onabort(new ProgressEvent("abort"));
      else xhr.send(file);
    });
  },

  /**
   * preview returns an address to show a file from, and its content type. A
   * player loads videos and sound from it piece by piece; anything else is
   * fetched whole. Caller must revokeObjectURL the url when done.
   */
  async preview(file: FileNode): Promise<{ url: string; type: string }> {
    if (isDemo) {
      const { blob, type } = await (await demo()).demoBlob(file.id, "opened");
      return { url: URL.createObjectURL(blob), type };
    }
    if (/^(video|audio)\//.test(file.mime_type)) {
      const { url } = await request<{ url: string }>("POST", `/api/files/${file.id}/stream`);
      return { url, type: file.mime_type };
    }
    const { blob, type } = await fetchContent(`/api/files/${file.id}/download?inline=1`);
    return { url: URL.createObjectURL(blob), type: type || blob.type };
  },

  /**
   * download fetches a file with the bearer token and triggers a browser save.
   * It reads the response as a stream so we can report progress while bytes
   * arrive (a plain <a href> can't send the Authorization header anyway).
   * onProgress receives loaded/total bytes (total may be 0 if unknown).
   */
  async download(
    id: number,
    name: string,
    onProgress?: (p: { loaded: number; total: number }) => void
  ): Promise<void> {
    if (isDemo) {
      const { blob } = await (await demo()).demoBlob(id, "downloaded");
      onProgress?.({ loaded: blob.size, total: blob.size });
      saveBlob(blob, name);
      return;
    }
    saveBlob((await fetchContent(`/api/files/${id}/download`, onProgress)).blob, name);
  },

  /**
   * downloadFolder has the browser save a folder as a ZIP archive, by itself:
   * it can be too large to hold here first.
   */
  async downloadFolder(id: number, name: string): Promise<void> {
    if (isDemo) return saveBlob(await (await demo()).demoZip(id), `${name}.zip`);
    const { url } = await request<{ url: string }>("POST", `/api/files/${id}/zip`);
    saveFrom(url, `${name}.zip`);
  },

  /** Saves an older version of a file. */
  async downloadVersion(id: number, version: number, name: string): Promise<void> {
    const { blob } = isDemo ? await (await demo()).demoVersionBlob(id, version)
      : await fetchContent(`/api/files/${id}/versions/${version}/download`);
    saveBlob(blob, name);
  },

  /** Saves a file that waits for review. */
  async downloadReceived(requestId: number, file: ReceivedFile): Promise<void> {
    const { blob } = isDemo ? await (await demo()).demoReceivedBlob(requestId, file.id)
      : await fetchContent(`/api/upload-requests/${requestId}/files/${file.id}/download`);
    saveBlob(blob, file.name);
  },
};

/** How often a broken download is tried again without getting any further. */
const DOWNLOAD_RETRIES = 5;

/**
 * fetchContent downloads a file. When the connection breaks, it goes on from
 * where it was, or from the start if the file may have changed meanwhile.
 */
async function fetchContent(path: string, onProgress?: (p: { loaded: number; total: number }) => void): Promise<{ blob: Blob; type: string }> {
  let chunks: BlobPart[] = [];
  let loaded = 0;
  let furthest = 0;
  let total = 0;
  let etag = "";
  let type = "";
  for (let failures = 0; ; failures++) {
    if (failures) await new Promise((r) => setTimeout(r, 1000 * 2 ** (failures - 1)));
    const headers: Record<string, string> = {};
    const token = getToken();
    if (token) headers["Authorization"] = `Bearer ${token}`;
    // A weak tag doesn't say for sure that the content is still the same.
    if (loaded && etag && !etag.startsWith("W/")) Object.assign(headers, { Range: `bytes=${loaded}-`, "If-Range": etag });
    try {
      const res = await fetch(path, { headers });
      if (!res.ok) {
        // A proxy, or UniDisk starting again: worth another try once some of it was here.
        if (furthest && res.status >= 500 && failures < DOWNLOAD_RETRIES) continue;
        throw new ApiError(res.status, await errorOf(res));
      }
      if (res.status !== 206) {
        [chunks, loaded] = [[], 0];
        total = Number(res.headers.get("Content-Length") || 0);
        type = res.headers.get("Content-Type") ?? "";
        etag = res.headers.get("ETag") ?? "";
      }
      const reader = res.body!.getReader();
      for (;;) {
        const { done, value } = await reader.read();
        if (done) return { blob: new Blob(chunks, { type }), type };
        chunks.push(value);
        loaded += value.length;
        if (loaded > furthest) [furthest, failures] = [loaded, 0];
        onProgress?.({ loaded, total });
      }
    } catch (e) {
      if (e instanceof ApiError) throw e;
      if (!furthest || failures >= DOWNLOAD_RETRIES) {
        throw new ApiError(0, furthest ? "the connection broke off" : "network error");
      }
    }
  }
}

async function errorOf(res: Response): Promise<string> {
  const text = await res.text();
  try {
    return JSON.parse(text).error ?? text;
  } catch { // not from UniDisk: a proxy's own page, say
    return `the server answered ${res.status}`;
  }
}

/** saveBlob triggers a browser download of an in-memory blob. */
function saveBlob(blob: Blob, name: string) {
  const url = URL.createObjectURL(blob);
  saveFrom(url, name);
  URL.revokeObjectURL(url);
}

function saveFrom(url: string, name: string) {
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  document.body.appendChild(a);
  a.click();
  a.remove();
}
