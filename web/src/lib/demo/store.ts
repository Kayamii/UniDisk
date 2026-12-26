// Persistent state for the demo build.
//
// The demo has no backend. Everything a visitor does — uploading, renaming,
// creating users, connecting a fake provider — is written to this store, which
// mirrors itself into localStorage so a page reload keeps the changes. Nothing
// leaves the browser.
//
// Uploaded file *bytes* are held in memory only (a Map of Blobs), because
// localStorage can't hold them; metadata survives a reload, and a re-opened
// preview of a file uploaded in a previous session falls back gracefully.

import type {
  Account, APIKey, Role, Scan, Settings, User,
} from "../api";
import type { DemoShare } from "./access";
import {
  seedAccounts, seedApiKeys, seedFiles, seedFavorites, seedPresigned, seedRecent, seedRequests, seedRoles,
  seedScans, seedSettings, seedShares, seedTrash, seedUsers, seedVersions, type DemoLink, type DemoRecent, type DemoRequest, type DemoTrash, type DemoVersion, type SeedFile,
} from "./seed";

// v3: adds owners and sharing. Bumping the key gives returning visitors the
// new seed instead of a half-migrated state.
const STORAGE_KEY = "unidisk_demo_state_v3";

export interface DemoState {
  users: User[];
  roles: Role[];
  accounts: Account[];
  files: SeedFile[];
  trash: DemoTrash[];
  versions: DemoVersion[];
  shares: DemoShare[];
  recent: DemoRecent[];
  favorites: { user_id: number; file_id: number }[];
  apiKeys: APIKey[];
  presigned: DemoLink[];
  requests: DemoRequest[];
  scans: Scan[];
  settings: Settings;
  /** Highest id handed out so far; new rows take nextId++. */
  nextId: number;
  /** Email of the signed-in demo user, or null when signed out. */
  session: string | null;
}

function freshState(): DemoState {
  return {
    users: seedUsers(),
    roles: seedRoles(),
    accounts: seedAccounts(),
    files: seedFiles(),
    trash: seedTrash(),
    versions: seedVersions(),
    shares: seedShares(),
    recent: seedRecent(),
    favorites: seedFavorites(),
    apiKeys: seedApiKeys(),
    presigned: seedPresigned(),
    requests: seedRequests(),
    scans: seedScans(),
    settings: seedSettings(),
    nextId: 1000,
    session: null,
  };
}

/** What links from before v1.8.0 don't say. */
const NEW_LINK = { label: "", has_password: false, max_downloads: null, last_used_at: null, revoked_at: null, visitors: 0, events: [] };

let state: DemoState = load();

function load(): DemoState {
  try {
    const raw = localStorage.getItem(STORAGE_KEY);
    if (!raw) return freshState();
    const parsed = JSON.parse(raw) as DemoState;
    // Tolerate older/partial shapes rather than showing a broken demo.
    const fresh = freshState();
    const merged = { ...fresh, ...parsed, settings: { ...fresh.settings, ...parsed.settings } };
    merged.presigned = merged.presigned.map((l) => ({ ...NEW_LINK, ...l }));
    // Admins have the privilege that's new, too.
    for (const x of [...merged.roles.filter((r) => r.name === "Admin"), ...merged.users.filter((u) => u.role_name === "Admin")]) {
      if (x.privileges.includes("files.all") && !x.privileges.includes("shares.manage")) x.privileges = [...x.privileges, "shares.manage"];
    }
    return merged;
  } catch {
    return freshState();
  }
}

/** persist writes the current state back to localStorage (best-effort). */
export function persist() {
  try {
    localStorage.setItem(STORAGE_KEY, JSON.stringify(state));
  } catch {
    // Quota exceeded or storage disabled — the demo still works in-memory.
  }
}

export function db(): DemoState {
  return state;
}

export function nextId(): number {
  state.nextId += 1;
  persist();
  return state.nextId;
}

/** reset restores the seeded state — wired to the "Reset demo" button. */
export function resetDemo() {
  state = freshState();
  blobs.clear();
  persist();
}

// --- Uploaded file contents (in-memory only) --------------------------------

const blobs = new Map<number, Blob>();

/** Without a blob, the content is what the seed has for it. */
export function putBlob(id: number, blob: Blob | undefined) {
  if (blob) blobs.set(id, blob);
  else blobs.delete(id);
}

export function getBlob(id: number): Blob | undefined {
  return blobs.get(id);
}
