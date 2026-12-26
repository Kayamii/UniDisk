// An in-browser stand-in for the UniDisk Go backend, used only by the public
// demo build (VITE_DEMO=1). It answers the same paths with the same shapes, so
// no page or component needs to know it exists.
//
// Behaviour differences from the real backend are deliberate and limited to:
//   - credentials are never verified (any provider "connects" successfully)
//   - OAuth redirects are simulated locally instead of leaving the page
//   - file bytes live in the tab, not in a cloud account

import { ApiError, type Account, type APIKey, type FileNode, type PresignedURL, type RecentItem,
  type Principal, type Privilege, type ProviderDescriptor, type Role, type Settings,
  type UploadChoice, type User, type Visibility } from "../api";
import { canSee, changeShares, directory, fileAccess, grant, listRoot, moveFiles, myUsage, ownsFile,
  requireModifiable, requirePrivilege, requireVisible, requireWritableFolder, sharedByMe, sharedWithMe,
  poolContent, requirePool, seesPool, usageByUser, view } from "./access";
import { advanceScans, isDiscoveredNode, latestScans, nextSync, startScan, stopScan } from "./discovery";
import { favorites, recent, recordUse, setFavorite } from "./personal";
import { listing, search as searchFiles } from "./search";
import { DEMO_PASSWORD } from "./credentials";
import { deleteForGood, emptyTrash, purge, restore, trash, trashFile } from "./trash";
import { ALL_PRIVILEGES, DEMO_ADMIN, GB, type SeedFile } from "./seed";
import { db, getBlob, nextId, persist, putBlob } from "./store";
import { conflicts, deleteVersion, freeName, pruneVersions, replaceContent, restoreVersion, versionContent, versions } from "./versions";
import { makeZip, type ZipEntry } from "./zip";

/** Simulated latency, so loading states and skeletons are actually visible. */
function delay<T>(value: T, ms = 180): Promise<T> {
  return new Promise((resolve) => setTimeout(() => resolve(value), ms));
}

function now(): string {
  return new Date().toISOString();
}

function currentUser(): User {
  const s = db().session;
  const user = db().users.find((u) => u.email === s);
  if (!user) throw new ApiError(401, "not authenticated");
  return user;
}

// Provider descriptors mirror backend/internal/provider/*. OAuth providers show
// a Connect button; s3 renders its credential form.
const PROVIDERS: ProviderDescriptor[] = [
  { name: "googledrive", title: "Google Drive", oauth: true, fields: [] },
  { name: "dropbox", title: "Dropbox", oauth: true, fields: [] },
  { name: "onedrive", title: "OneDrive", oauth: true, fields: [] },
  { name: "box", title: "Box", oauth: true, fields: [] },
  { name: "pcloud", title: "pCloud", oauth: true, fields: [] },
  {
    name: "s3", title: "S3-compatible", oauth: false,
    fields: [
      { key: "access_key_id", label: "Access Key ID", type: "text", required: true },
      { key: "secret_access_key", label: "Secret Access Key", type: "password", required: true },
      { key: "bucket", label: "Bucket", type: "text", required: true },
      { key: "region", label: "Region", type: "text", required: true,
        help: "e.g. us-east-1. For Backblaze/Wasabi/R2 use their region." },
      { key: "endpoint", label: "Endpoint URL", type: "text", required: false,
        help: "Leave blank for AWS S3. For others, e.g. https://s3.us-west-001.backblazeb2.com" },
    ],
  },
];

/** Default quota for a newly "connected" account, by provider. */
const DEFAULT_QUOTA: Record<string, number> = {
  googledrive: 15 * GB,
  dropbox: 2 * GB,
  onedrive: 5 * GB,
  box: 10 * GB,
  pcloud: 10 * GB,
  s3: 50 * GB,
};

/**
 * pickAccount mirrors the real router: round-robin across accounts below the
 * fill threshold, else the one with the most free space.
 */
function pickAccount(): Account | undefined {
  const { accounts, settings } = db();
  const active = accounts.filter((a) => a.status === "active");
  if (active.length === 0) return undefined;
  const eligible = active.filter(
    (a) => a.quota_bytes === 0 || (a.used_bytes / a.quota_bytes) * 100 < settings.fill_threshold_pct
  );
  const pool = eligible.length > 0 ? eligible : active;
  if (eligible.length > 0) {
    // Round-robin: least recently written wins, approximated by lowest usage
    // ratio so repeated uploads visibly spread across accounts.
    return pool.reduce((best, a) => {
      const ratio = (x: Account) => (x.quota_bytes > 0 ? x.used_bytes / x.quota_bytes : 0);
      return ratio(a) < ratio(best) ? a : best;
    });
  }
  return pool.reduce((best, a) =>
    a.quota_bytes - a.used_bytes > best.quota_bytes - best.used_bytes ? a : best
  );
}

/** Same as the server: free space of accounts with a quota, per account. */
function availableBytes(accounts: Account[]): number {
  return accounts.reduce((s, a) => s + (a.quota_bytes > 0 ? Math.max(0, a.quota_bytes - a.used_bytes) : 0), 0);
}

/** The window of a list that ?limit=&offset= asks for. */
function page<T>(list: T[], params: URLSearchParams): T[] {
  if (!params.has("limit")) return list;
  const offset = Number(params.get("offset") ?? 0);
  return list.slice(offset, offset + Number(params.get("limit")));
}

/** The shares a new item gets; inside a folder it follows the folder's. */
function newItemShares(user: User, parent: number | null, v?: Visibility): (Principal & { permission: Visibility["permission"] })[] {
  if (parent != null && v?.mode === "private") {
    throw new ApiError(400, "items inside a folder follow the folder's sharing; to keep something private, put it outside shared folders");
  }
  if (parent != null && v && !ownsFile(user, parent)) {
    throw new ApiError(403, "only the folder's owner can choose who sees items inside it");
  }
  const mode = v?.mode ?? (parent == null ? db().settings.default_upload_visibility : "private");
  const permission = v?.permission ?? "view";
  if (mode === "everyone") return [{ principal_kind: "everyone", principal_id: 0, name: "Everyone", permission }];
  return mode === "custom" ? (v?.people ?? []).map((p) => ({ ...p, permission })) : [];
}

function keyPrefix(): string {
  return "udk_" + Math.random().toString(36).slice(2, 6);
}

function token(len: number): string {
  const chars = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789";
  let out = "";
  for (let i = 0; i < len; i++) out += chars[Math.floor(Math.random() * chars.length)];
  return out;
}

/**
 * handle routes a method+path to the demo state. It throws ApiError exactly
 * where the real backend would, so error paths in the UI stay exercised.
 */
export async function handle<T>(method: string, rawPath: string, body?: unknown): Promise<T> {
  const [path, search] = rawPath.split("?");
  const params = new URLSearchParams(search ?? "");
  const state = db();
  const b = (body ?? {}) as Record<string, never>;
  const send = (v: unknown) => delay(v) as Promise<T>;
  if (advanceScans(state, nextId)) persist();

  // --- Auth ---------------------------------------------------------------
  if (method === "POST" && path === "/api/auth/login") {
    const email = String((b as Record<string, unknown>).email ?? "");
    const password = String((b as Record<string, unknown>).password ?? "");
    const user = state.users.find((u) => u.email.toLowerCase() === email.toLowerCase());
    if (!user || password !== DEMO_PASSWORD) {
      throw new ApiError(401, `invalid credentials — this demo accepts any listed user with the password "${DEMO_PASSWORD}"`);
    }
    state.session = user.email;
    persist();
    return send({ token: "demo-token", user });
  }

  if (method === "GET" && path === "/api/auth/me") return send(currentUser());

  if (method === "POST" && path === "/api/auth/change-password") {
    const user = currentUser();
    user.must_change_password = false;
    persist();
    return send(undefined);
  }

  // --- Users --------------------------------------------------------------
  if (method === "GET" && path === "/api/users") return send(state.users);

  if (method === "POST" && path === "/api/users") {
    const email = String((b as Record<string, unknown>).email ?? "");
    const roleId = Number((b as Record<string, unknown>).role_id);
    if (state.users.some((u) => u.email.toLowerCase() === email.toLowerCase())) {
      throw new ApiError(409, "a user with that email already exists");
    }
    const role = state.roles.find((r) => r.id === roleId);
    const user: User = {
      id: nextId(), email, role_id: roleId,
      role_name: role?.name ?? "Viewer",
      must_change_password: true,
      privileges: role?.privileges ?? [],
      created_at: now(),
    };
    state.users.push(user);
    persist();
    return send(user);
  }

  const userRole = path.match(/^\/api\/users\/(\d+)\/role$/);
  if (method === "PUT" && userRole) {
    const user = state.users.find((u) => u.id === Number(userRole[1]));
    if (!user) throw new ApiError(404, "user not found");
    const role = state.roles.find((r) => r.id === Number((b as Record<string, unknown>).role_id));
    if (!role) throw new ApiError(404, "role not found");
    user.role_id = role.id;
    user.role_name = role.name;
    user.privileges = [...role.privileges];
    persist();
    return send(undefined);
  }

  const userPassword = path.match(/^\/api\/users\/(\d+)\/password$/);
  if (method === "PUT" && userPassword) {
    const user = state.users.find((u) => u.id === Number(userPassword[1]));
    if (!user) throw new ApiError(404, "user not found");
    user.must_change_password = true;
    persist();
    return send(undefined);
  }

  const userId = path.match(/^\/api\/users\/(\d+)$/);
  if (method === "DELETE" && userId) {
    const id = Number(userId[1]);
    if (id === DEMO_ADMIN.id) throw new ApiError(400, "cannot delete the last admin");
    // Their files go to whoever deletes them; what was shared with them goes.
    for (const f of state.files) if (f.owner_id === id) f.owner_id = currentUser().id;
    for (const t of state.trash) if (t.owner_id === id) t.owner_id = currentUser().id;
    state.shares = state.shares.filter((s) => !(s.kind === "user" && s.id === id));
    state.users = state.users.filter((u) => u.id !== id);
    persist();
    return send(undefined);
  }

  // --- Roles --------------------------------------------------------------
  if (method === "GET" && path === "/api/roles") return send(state.roles);
  if (method === "GET" && path === "/api/privileges") return send(ALL_PRIVILEGES);

  if (method === "POST" && path === "/api/roles") {
    const role: Role = {
      id: nextId(),
      name: String((b as Record<string, unknown>).name ?? "New role"),
      is_system: false,
      privileges: ((b as Record<string, unknown>).privileges as Privilege[]) ?? [],
    };
    state.roles.push(role);
    persist();
    return send(role);
  }

  const roleId = path.match(/^\/api\/roles\/(\d+)$/);
  if (method === "PUT" && roleId) {
    const role = state.roles.find((r) => r.id === Number(roleId[1]));
    if (!role) throw new ApiError(404, "role not found");
    if (role.is_system) throw new ApiError(400, "system roles cannot be modified");
    role.privileges = ((b as Record<string, unknown>).privileges as Privilege[]) ?? [];
    // Keep users of this role in sync so the nav updates immediately.
    for (const u of state.users) {
      if (u.role_id === role.id) u.privileges = [...role.privileges];
    }
    persist();
    return send(role);
  }
  if (method === "DELETE" && roleId) {
    const id = Number(roleId[1]);
    const role = state.roles.find((r) => r.id === id);
    if (role?.is_system) throw new ApiError(400, "system roles cannot be deleted");
    if (state.users.some((u) => u.role_id === id)) {
      throw new ApiError(400, "role is still assigned to a user");
    }
    state.roles = state.roles.filter((r) => r.id !== id);
    state.shares = state.shares.filter((s) => !(s.kind === "role" && s.id === id));
    persist();
    return send(undefined);
  }

  if (method === "GET" && path === "/api/version") return send({ version: "demo" });

  // --- Providers & accounts ----------------------------------------------
  if (method === "GET" && path === "/api/providers") return send(PROVIDERS);
  if (method === "GET" && path === "/api/accounts") {
    return send(seesPool(currentUser())
      ? state.accounts.map((a) => ({ ...a, next_sync_at: nextSync(a, state.scans) }))
      : state.accounts.map(({ id, provider }) => ({ id, provider })));
  }

  if (method === "POST" && path === "/api/accounts") {
    const provider = String((b as Record<string, unknown>).provider ?? "s3");
    const creds = ((b as Record<string, unknown>).credentials ?? {}) as Record<string, string>;
    // The real backend verifies credentials here; the demo only checks that
    // required fields are filled, so the failure path is still reachable.
    const descriptor = PROVIDERS.find((p) => p.name === provider);
    for (const field of descriptor?.fields ?? []) {
      if (field.required && !creds[field.key]?.trim()) {
        throw new ApiError(400, `${field.label} is required`);
      }
    }
    const account = addAccount(
      provider,
      String((b as Record<string, unknown>).display_name ?? "") ||
        `${descriptor?.title ?? provider} · ${creds.bucket ?? "demo"}`
    );
    return send(account);
  }

  const accountId = path.match(/^\/api\/accounts\/(\d+)$/);
  if (method === "PUT" && accountId) {
    const account = state.accounts.find((a) => a.id === Number(accountId[1]));
    if (!account) throw new ApiError(404, "account not found");
    const minutes = (b as Record<string, unknown>).sync_interval_minutes;
    if (typeof minutes !== "number" || (minutes !== 0 && (minutes < 60 || minutes > 43200))) {
      throw new ApiError(400, "sync_interval_minutes must be 0 (off) or 60 to 43200");
    }
    account.sync_interval_minutes = minutes || undefined;
    persist();
    return send(undefined);
  }
  if (method === "DELETE" && accountId) {
    const id = Number(accountId[1]);
    state.accounts = state.accounts.filter((a) => a.id !== id);
    // The account's index goes with it; nothing is deleted in the provider.
    // Uploads stay listed, on no account.
    state.files = state.files.filter((f) => !(isDiscoveredNode(f) && f.account_id === id))
      .map((f) => (f.account_id === id ? { ...f, account_id: undefined } : f));
    state.versions = state.versions.filter((v) => v.account_id !== id);
    state.scans = state.scans.filter((s) => s.account_id !== id);
    persist();
    return send(undefined);
  }

  // --- Discovery ----------------------------------------------------------
  if (method === "GET" && path === "/api/scans") return send(latestScans(state.scans));

  const scanAccount = path.match(/^\/api\/accounts\/(\d+)\/scan$/);
  if (method === "POST" && scanAccount) {
    const account = state.accounts.find((a) => a.id === Number(scanAccount[1]));
    if (!account) throw new ApiError(404, "account not found");
    if (account.status !== "active") {
      throw new ApiError(409, "the account needs to be reconnected before it can be scanned");
    }
    const { scan } = startScan(state, account.id, nextId);
    persist();
    return send(scan);
  }
  if (method === "DELETE" && scanAccount) {
    const scan = stopScan(state, Number(scanAccount[1]), nextId);
    if (!scan) throw new ApiError(404, "no scan is in progress for this account");
    persist();
    return send(scan);
  }

  const oauthStart = path.match(/^\/api\/oauth\/([a-z0-9]+)\/start$/);
  if (method === "GET" && oauthStart) {
    // No real consent screen in the demo: connect immediately and send the user
    // back to /providers with the same ?connected= marker the backend uses.
    const provider = oauthStart[1];
    const descriptor = PROVIDERS.find((p) => p.name === provider);
    const reconnect = state.accounts.find((a) => a.id === Number(params.get("account")));
    if (reconnect) {
      reconnect.status = "active";
      persist();
      return send({ url: `${location.origin}${location.pathname}#/providers?reconnected=${descriptor?.title ?? provider}` });
    }
    const n =state.accounts.filter((a) => a.provider === provider).length + 1;
    addAccount(provider, `${descriptor?.title ?? provider} · demo ${n}`);
    return send({ url: `${location.origin}${location.pathname}#/providers?connected=${descriptor?.title ?? provider}` });
  }

  // --- Files --------------------------------------------------------------
  if (method === "GET" && path === "/api/files/search") {
    return send(searchFiles(currentUser(), params));
  }

  if (method === "GET" && path === "/api/files/shared-with-me") return send(page(sharedWithMe(currentUser()), params));
  if (method === "GET" && path === "/api/files/shared-by-me") return send(page(sharedByMe(currentUser()), params));
  if (method === "GET" && path === "/api/directory") return send(directory(currentUser(), params.get("q") ?? ""));

  if (method === "GET" && path === "/api/files/recent") return send(recent(currentUser(), Number(params.get("limit") ?? 100)));
  if (method === "GET" && path === "/api/files/favorites") return send(listing(favorites(currentUser()), params));
  const favoriteId = path.match(/^\/api\/files\/(\d+)\/favorite$/);
  if (favoriteId && (method === "PUT" || method === "DELETE")) {
    setFavorite(currentUser(), Number(favoriteId[1]), method === "PUT");
    return send(undefined);
  }

  const accessId = path.match(/^\/api\/files\/(\d+)\/access$/);
  if (method === "GET" && accessId) return send(fileAccess(currentUser(), Number(accessId[1])));

  if (method === "PUT" && path === "/api/files/access") {
    requirePrivilege(currentUser(), "files.upload");
    const change = b as unknown as { ids: number[]; add?: Principal[]; remove?: Principal[] };
    changeShares(currentUser(), change.ids, change.add ?? [], change.remove ?? []);
    persist();
    return send(undefined);
  }

  if (method === "GET" && path === "/api/files") {
    const parent = params.has("parent") ? Number(params.get("parent")) : null;
    const me = currentUser();
    if (parent == null) return send(page(listing(listRoot(me, params.get("owner") === "me"), params), params));
    requireVisible(me, parent);
    const inside = state.files.filter((f) => f.parent_id === parent).map((f) => view(me, f));
    return send(page(listing(inside, params), params));
  }

  if (method === "POST" && path === "/api/files/folder") {
    const name = String((b as Record<string, unknown>).name ?? "").trim();
    if (!name) throw new ApiError(400, "name is required");
    const parentId = ((b as Record<string, unknown>).parent_id ?? null) as number | null;
    const me = currentUser();
    requirePrivilege(me, "files.upload");
    requireWritableFolder(me, parentId);
    if (state.files.some((f) => parentId != null && f.parent_id === parentId && f.name === name)) {
      throw new ApiError(409, "a file with that name already exists here");
    }
    const asked = b as unknown as { visibility?: Visibility["mode"]; permission?: Visibility["permission"]; users?: number[]; roles?: number[] };
    const shares = newItemShares(me, parentId, asked.visibility && {
      mode: asked.visibility, permission: asked.permission ?? "view",
      people: [
        ...(asked.users ?? []).map((id) => ({ principal_kind: "user" as const, principal_id: id, name: "" })),
        ...(asked.roles ?? []).map((id) => ({ principal_kind: "role" as const, principal_id: id, name: "" })),
      ],
    });
    const folder: FileNode & { owner_id: number } = {
      id: nextId(), parent_id: parentId, name, is_dir: true, owner_id: me.id,
      size_bytes: 0, mime_type: "", created_at: now(), updated_at: now(),
    };
    state.files.push(folder);
    grant(me, folder.id, shares);
    persist();
    return send(folder);
  }

  if (method === "POST" && path === "/api/files/move") {
    const { ids, parent_id, dry_run } = b as unknown as { ids: number[]; parent_id: number | null; dry_run?: boolean };
    const effects = moveFiles(currentUser(), ids, parent_id, dry_run);
    if (effects) return send(effects);
    persist();
    return send(undefined);
  }

  // --- Older versions -----------------------------------------------------
  if (method === "POST" && path === "/api/files/conflicts") {
    const { parent_id, names } = b as unknown as { parent_id: number | null; names: string[] };
    requirePrivilege(currentUser(), "files.upload");
    requireWritableFolder(currentUser(), parent_id);
    return send(conflicts(currentUser(), parent_id, names));
  }
  const versionPath = path.match(/^\/api\/files\/(\d+)\/versions(?:\/(\d+)(\/restore)?)?$/);
  if (versionPath) {
    const me = currentUser();
    const [id, version] = [Number(versionPath[1]), Number(versionPath[2])];
    if (method === "GET" && !versionPath[2]) return send(versions(me, id));
    if (method === "POST" && versionPath[3]) {
      requirePrivilege(me, "files.upload");
      return send(view(me, restoreVersion(me, id, version)));
    }
    if (method === "DELETE" && versionPath[2] && !versionPath[3]) {
      requirePrivilege(me, "files.delete");
      return send(deleteVersion(me, id, version));
    }
  }

  const fileId = path.match(/^\/api\/files\/(\d+)$/);
  if (method === "PUT" && fileId) {
    requirePrivilege(currentUser(), "files.upload");
    const file = requireModifiable(currentUser(), Number(fileId[1]));
    const name = String((b as Record<string, unknown>).name ?? "").trim();
    if (!name) throw new ApiError(400, "name is required");
    if (state.files.some((f) => f !== file && file.parent_id != null && f.parent_id === file.parent_id && f.name === name)) {
      throw new ApiError(409, "could not rename (name may already exist)");
    }
    file.name = name;
    file.updated_at = now();
    persist();
    return send(undefined);
  }
  if (method === "DELETE" && fileId) {
    const id = Number(fileId[1]);
    const me = currentUser();
    requirePrivilege(me, "files.delete");
    const file = requireModifiable(me, id);
    // The bin off, or skipped.
    if (state.settings.trash_retention_days === 0 && params.get("permanent") === "false") {
      throw new ApiError(409, "the recycle bin was turned off: deleting this would be permanent");
    }
    const permanent = params.get("permanent") === "true";
    if (permanent && state.settings.trash_retention_days > 0 && !ownsFile(me, id)) {
      throw new ApiError(403, "only the owner can delete this for good; you can move it to the recycle bin");
    }
    trashFile(me, file);
    if (permanent || state.settings.trash_retention_days === 0) deleteForGood(state.trash.filter((t) => t.files[0].id === id));
    return send(undefined);
  }

  // --- Recycle bin --------------------------------------------------------
  const trashId = path.match(/^\/api\/trash\/(\d+)(\/restore)?$/);
  if (path === "/api/trash" || trashId) {
    const me = currentUser();
    requirePrivilege(me, "files.delete");
    if (method === "GET" && !trashId) return send(page(trash(me, params.get("owner")), params));
    if (method === "DELETE" && !trashId) return send(emptyTrash(me, params.get("owner")));
    if (method === "POST" && trashId?.[2]) return send(restore(me, Number(trashId[1])));
    if (method === "DELETE" && trashId && !trashId[2]) return send(purge(me, Number(trashId[1])));
  }

  // --- Stats & settings ---------------------------------------------------
  if (method === "GET" && path === "/api/me/usage") {
    const active = state.accounts.filter((a) => a.status === "active"); // the ones uploads go to
    return send({
      ...myUsage(currentUser()),
      available_bytes: availableBytes(active),
      unlimited: active.some((a) => a.quota_bytes <= 0),
    });
  }
  if (method === "GET" && path === "/api/stats/users") {
    requirePool(currentUser());
    return send(usageByUser());
  }
  if (method === "GET" && path === "/api/stats") {
    requirePool(currentUser());
    const accounts = state.accounts;
    const total = accounts.reduce((s, a) => s + a.quota_bytes, 0);
    const used = accounts.reduce((s, a) => s + a.used_bytes, 0);
    return send({
      total_bytes: total,
      used_bytes: used,
      available_bytes: availableBytes(accounts),
      account_count: accounts.length,
      accounts: accounts.map((a) => ({
        id: a.id, provider: a.provider, display_name: a.display_name,
        status: a.status, quota_bytes: a.quota_bytes, used_bytes: a.used_bytes,
      })),
      content: poolContent(currentUser()),
    });
  }

  // Uploads go on in this browser only, so there are none to list here.
  if (method === "GET" && path === "/api/transfers") {
    requirePrivilege(currentUser(), "files.view");
    return send({ uploads: [], downloads: [] });
  }

  if (method === "GET" && path === "/api/settings") return send(state.settings);
  if (method === "PUT" && path === "/api/settings") {
    // Only the fields sent change; the threshold is clamped, as on the server.
    const change = b as unknown as Partial<Settings>;
    const days = change.trash_retention_days ?? 0;
    if (!Number.isInteger(days) || days < 0 || days > 3650) throw new ApiError(400, "trash_retention_days must be 0 (off) to 3650");
    const { versions_keep: keep = 1, versions_max_age_days: age = 0 } = change;
    if (!Number.isInteger(keep) || keep < 1 || keep > 100) throw new ApiError(400, "versions_keep must be 1 to 100");
    if (!Number.isInteger(age) || age < 0 || age > 3650) throw new ApiError(400, "versions_max_age_days must be 0 (no limit) to 3650");
    const { upload_chunk_mb: chunk = 8, upload_session_ttl_hours: ttl = 24 } = change;
    if (!Number.isInteger(chunk) || chunk < 5 || chunk > 60) throw new ApiError(400, "upload_chunk_mb must be 5 to 60");
    if (!Number.isInteger(ttl) || ttl < 1 || ttl > 144) throw new ApiError(400, "upload_session_ttl_hours must be 1 to 144");
    const { max_concurrent_uploads_per_user: mine = 4, max_concurrent_uploads: all = 32 } = change;
    if (!Number.isInteger(mine) || mine < 1 || mine > 64) throw new ApiError(400, "max_concurrent_uploads_per_user must be 1 to 64");
    if (!Number.isInteger(all) || all < 1 || all > 512) throw new ApiError(400, "max_concurrent_uploads must be 1 to 512");
    const { zip_max_files: files = 1, zip_max_gb: gb = 1 } = change;
    if (!Number.isInteger(files) || files < 1 || files > 100_000) throw new ApiError(400, "zip_max_files must be 1 to 100000");
    if (!Number.isInteger(gb) || gb < 1 || gb > 1000) throw new ApiError(400, "zip_max_gb must be 1 to 1000");
    state.settings = { ...state.settings, ...change };
    state.settings.fill_threshold_pct = Math.min(100, Math.max(1, state.settings.fill_threshold_pct));
    pruneVersions();
    return send(state.settings);
  }

  // --- API keys -----------------------------------------------------------
  if (method === "GET" && path === "/api/keys") return send(state.apiKeys);
  if (method === "GET" && path === "/api/keys/grantable") {
    return send(currentUser().privileges.filter((p) => p.startsWith("files.")));
  }
  if (method === "POST" && path === "/api/keys") {
    const days = Number((b as Record<string, unknown>).expires_in_days) || 0;
    const apiKey: APIKey = {
      id: nextId(),
      name: String((b as Record<string, unknown>).name ?? "untitled"),
      key_prefix: keyPrefix(),
      privileges: ((b as Record<string, unknown>).privileges as Privilege[]) ?? [],
      created_at: now(),
      expires_at: days > 0 ? new Date(Date.now() + days * 86_400_000).toISOString() : null,
      last_used_at: null,
    };
    state.apiKeys.push(apiKey);
    persist();
    return send({ key: `${apiKey.key_prefix}${token(28)}`, api_key: apiKey });
  }
  const keyId = path.match(/^\/api\/keys\/(\d+)$/);
  if (method === "DELETE" && keyId) {
    state.apiKeys = state.apiKeys.filter((k) => k.id !== Number(keyId[1]));
    persist();
    return send(undefined);
  }

  // --- Presigned links ----------------------------------------------------
  if (method === "GET" && path === "/api/presigned") {
    const me = currentUser();
    requirePrivilege(me, "files.download");
    const fileId = params.has("file_id") ? Number(params.get("file_id")) : null;
    if (fileId != null) requireVisible(me, fileId);
    // A link works only while whoever made it can still see the file. The
    // file's owner is also told about those that don't.
    const works = (l: PresignedURL) => {
      const maker = state.users.find((u) => u.email === l.created_by);
      const file = state.files.find((f) => f.id === l.file_id);
      return !!maker && !!file && canSee(maker, file);
    };
    return send(state.presigned
      .filter((l) => (fileId == null ? l.created_by === me.email
        : l.file_id === fileId && (l.created_by === me.email || ownsFile(me, fileId))))
      .map((l) => ({ ...l, working: works(l) }))
      .filter((l) => l.working || (fileId != null && ownsFile(me, fileId)))
      .sort((a, b) => b.id - a.id));
  }
  if (method === "POST" && path === "/api/presigned") {
    const id = Number((b as Record<string, unknown>).file_id);
    const me = currentUser();
    requirePrivilege(me, "files.download");
    const file = requireVisible(me, id);
    if (file.is_dir) throw new ApiError(400, "presigned links support single files only");
    if (file.downloadable === false) throw new ApiError(409, "this item cannot be downloaded from its provider");
    const hours = Number((b as Record<string, unknown>).expires_in_hours) || 0;
    const t = token(12);
    const link: PresignedURL = {
      id: nextId(), token: t, file_id: file.id, file_name: file.name,
      created_at: now(),
      expires_at: hours > 0 ? new Date(Date.now() + hours * 3_600_000).toISOString() : null,
      downloads: 0, created_by: me.email, working: true,
      url: `${location.origin}${import.meta.env.BASE_URL}s/${t}`,
    };
    state.presigned.push(link);
    persist();
    return send(link);
  }
  const presignedId = path.match(/^\/api\/presigned\/(\d+)$/);
  if (method === "DELETE" && presignedId) {
    const me = currentUser();
    requirePrivilege(me, "files.download");
    const link = state.presigned.find((p) => p.id === Number(presignedId[1]));
    if (!link || (link.created_by !== me.email && !ownsFile(me, link.file_id))) {
      throw new ApiError(404, "link not found");
    }
    state.presigned = state.presigned.filter((p) => p !== link);
    persist();
    return send(undefined);
  }

  throw new ApiError(404, `demo backend has no route for ${method} ${path}`);
}

/** addAccount creates and stores a connected account for a provider. */
function addAccount(provider: string, displayName: string): Account {
  const account: Account = {
    id: nextId(),
    provider,
    display_name: displayName,
    status: "active",
    quota_bytes: DEFAULT_QUOTA[provider] ?? 10 * GB,
    used_bytes: 0,
    priority: 0,
    created_at: now(),
  };
  db().accounts.push(account);
  // Like the real server, a newly connected account is indexed right away.
  startScan(db(), account.id, nextId);
  persist();
  return account;
}

/**
 * demoUpload records a file and animates progress at a believable speed, so the
 * upload UI (progress bar, bytes/sec) behaves as it does against a real server.
 */
export function demoUpload(
  file: File,
  parent: number | null,
  onProgress?: (p: { loaded: number; total: number; bps: number }) => void,
  visibility?: Visibility,
  choice?: UploadChoice,
  signal?: AbortSignal
): Promise<FileNode> {
  return new Promise((resolve, reject) => {
    const state = db();
    const me = currentUser();
    let shares: ReturnType<typeof newItemShares>;
    try {
      requirePrivilege(me, "files.upload");
      if (choice?.replace != null) requireModifiable(me, choice.replace);
      else requireWritableFolder(me, parent);
      shares = newItemShares(me, parent, visibility);
    } catch (e) {
      reject(e);
      return;
    }
    if (!choice && state.files.some((f) => parent != null && f.parent_id === parent && f.name === file.name)) {
      reject(new ApiError(409, "a file with that name already exists here"));
      return;
    }
    const account = pickAccount();
    if (!account) {
      reject(new ApiError(400, "no storage accounts connected — add one from Providers"));
      return;
    }

    const total = file.size;
    const bps = 12 * 1024 * 1024; // pretend ~12 MB/s
    const durationMs = Math.min(4000, Math.max(600, (total / bps) * 1000));
    const startedAt = Date.now();

    const tick = () => {
      if (signal?.aborted) {
        reject(new ApiError(0, "upload interrupted"));
        return;
      }
      const elapsed = Date.now() - startedAt;
      const ratio = Math.min(1, elapsed / durationMs);
      const loaded = Math.round(total * ratio);
      onProgress?.({
        loaded,
        total,
        bps: elapsed > 0 ? loaded / (elapsed / 1000) : 0,
      });
      if (ratio < 1) {
        requestAnimationFrame(tick);
        return;
      }

      if (choice?.replace != null) {
        try {
          const replaced = replaceContent(me, choice.replace, file, account.id);
          account.used_bytes += total;
          recordUse(me, replaced.id, "uploaded");
          resolve(view(me, replaced));
        } catch (e) {
          reject(e);
        }
        return;
      }

      const node: FileNode & { owner_id: number } = {
        id: nextId(),
        owner_id: me.id,
        parent_id: parent,
        name: choice?.rename ? freeName(me, parent, file.name) : file.name,
        is_dir: false,
        size_bytes: total,
        mime_type: file.type || "application/octet-stream",
        account_id: account.id,
        created_at: now(),
        updated_at: now(),
      };
      state.files.push(node);
      grant(me, node.id, shares);
      account.used_bytes += total;
      putBlob(node.id, file);
      recordUse(me, node.id, "uploaded");
      resolve(node);
    };
    requestAnimationFrame(tick);
  });
}

/**
 * demoBlob resolves a file's contents for preview/download. Files the visitor
 * uploaded in this session return their real bytes; seeded files return their
 * inlined text, a generated placeholder image, or a short note explaining that
 * the bytes live in a real provider in a real deployment.
 */
export async function demoBlob(id: number, used: RecentItem["used"]): Promise<{ blob: Blob; type: string }> {
  requirePrivilege(currentUser(), "files.download");
  if (requireVisible(currentUser(), id).downloadable !== false) recordUse(currentUser(), id, used);
  return contentOf(requireVisible(currentUser(), id));
}

/** demoZip is a folder with everything in it, as the server sends it. */
export async function demoZip(id: number): Promise<Blob> {
  requirePrivilege(currentUser(), "files.download");
  const folder = requireVisible(currentUser(), id);
  if (!folder.is_dir) throw new ApiError(400, "only folders can be downloaded as a ZIP archive");
  const { zip_max_files: most, zip_max_gb: gb } = db().settings;
  const entries: ZipEntry[] = [{ path: `${folder.name}/`, at: new Date(folder.updated_at) }];
  const skipped: string[] = [];
  let size = 0;
  const used = new Set<string>();
  // As store.Names on the server: safe on every system, and each only once.
  const place = (path: string, name: string, isDir: boolean) => {
    const plain = name.replace(/[/\\:*?"<>|]/g, "_").replace(/[. ]+$/, "_").replace(/^(con|prn|aux|nul|com\d|lpt\d)(?=\.|$)/i, "_$1");
    const dot = isDir ? 0 : plain.lastIndexOf(".");
    let free = path + plain;
    for (let n = 2; used.has(free.toLowerCase()); n++) {
      free = path + (dot > 0 ? `${plain.slice(0, dot)} (${n})${plain.slice(dot)}` : `${plain} (${n})`);
    }
    used.add(free.toLowerCase());
    return free;
  };
  const add = async (parent: number, path: string) => {
    for (const f of db().files.filter((c) => c.parent_id === parent).sort((a, b) => (a.name < b.name ? -1 : 1))) {
      const at = new Date(f.updated_at);
      size += f.is_dir ? 0 : f.size_bytes;
      if (entries.length + skipped.length > most) throw new ApiError(413, `this folder holds more than ${most} files and folders; download its folders one by one`);
      if (size > gb * GB) throw new ApiError(413, `this folder holds more than ${gb} GB; download its folders one by one`);
      if (f.is_dir) {
        const inside = `${place(path, f.name, true)}/`;
        entries.push({ path: inside, at });
        await add(f.id, inside);
      } else if (f.downloadable === false) skipped.push(place(path, f.name, false));
      else entries.push({ path: place(path, f.name, false), at, content: new Uint8Array(await contentOf(f).blob.arrayBuffer()) });
    }
  };
  await add(id, `${folder.name}/`);
  if (skipped.length > 0) {
    entries.push({ path: place(`${folder.name}/`, "SKIPPED.txt", false), at: new Date(), content: new TextEncoder().encode(
      `These items have no content that can be downloaded, like documents that only exist in Google Drive:\r\n\r\n${skipped.join("\r\n")}\r\n`) });
  }
  return makeZip(entries);
}

export async function demoVersionBlob(id: number, version: number) {
  requirePrivilege(currentUser(), "files.download");
  return contentOf(versionContent(currentUser(), id, version));
}

function contentOf(file: SeedFile): { blob: Blob; type: string } {
  const uploaded = getBlob(file.id);
  if (uploaded) return { blob: uploaded, type: uploaded.type || "application/octet-stream" };

  if (file.downloadable === false) {
    throw new ApiError(409, "this item cannot be downloaded from its provider");
  }

  if (file.body != null) {
    return { blob: new Blob([file.body], { type: file.mime_type }), type: file.mime_type };
  }
  if (file.mime_type.startsWith("image/")) {
    const svg = placeholderImage(file.name);
    return { blob: new Blob([svg], { type: "image/svg+xml" }), type: "image/svg+xml" };
  }
  const note =
    `${file.name}\n\n` +
    `This is the UniDisk demo, which runs entirely in your browser.\n` +
    `Seeded files are metadata only — in a real deployment the bytes for this\n` +
    `file would stream from the provider account it was routed to.\n\n` +
    `Upload a file of your own and it will preview and download for real.\n`;
  return { blob: new Blob([note], { type: "text/plain" }), type: "text/plain" };
}

/** placeholderImage draws a labelled tile so image previews aren't empty. */
function placeholderImage(name: string): string {
  const safe = name.replace(/[<>&]/g, "");
  return `<svg xmlns="http://www.w3.org/2000/svg" width="800" height="500" viewBox="0 0 800 500">
  <defs><linearGradient id="g" x1="0" y1="0" x2="1" y2="1">
    <stop offset="0%" stop-color="#1e293b"/><stop offset="100%" stop-color="#0f172a"/>
  </linearGradient></defs>
  <rect width="800" height="500" fill="url(#g)"/>
  <text x="400" y="250" fill="#94a3b8" font-family="system-ui, sans-serif" font-size="26"
    text-anchor="middle">${safe}</text>
  <text x="400" y="288" fill="#475569" font-family="system-ui, sans-serif" font-size="16"
    text-anchor="middle">demo placeholder — upload your own file to preview it</text>
</svg>`;
}
