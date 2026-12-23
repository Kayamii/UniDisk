// Discovery (indexing existing provider content) for the demo build.
//
// A scan here is simulated from elapsed time rather than timers, so it keeps
// progressing across reloads: every request first calls advanceScans(), which
// moves running scans forward and, when one finishes, writes the account's
// index (a read-only tree under a folder named after the account).

import type { Account, FileNode, Scan } from "../api";
import type { SeedFile } from "./seed";

/** How long a simulated scan takes. */
export const SCAN_MS = 4000;

interface Tmpl {
  name: string;
  children?: Tmpl[];
  size?: number;
  mime?: string;
  body?: string;
  /** No byte content (e.g. a native Google Doc). */
  noContent?: boolean;
  ageDays: number;
}

const KB = 1024;
const MB = 1024 * KB;

function template(provider: string): Tmpl[] {
  const notes: Tmpl =
    provider === "googledrive"
      ? { name: "Meeting notes", mime: "application/vnd.google-apps.document", noContent: true, ageDays: 3 }
      : { name: "meeting-notes.txt", size: 912, mime: "text/plain", ageDays: 3,
          body: "Notes from before UniDisk.\n\nThis file was already in the account; a scan indexed it without touching it.\n" };
  return [
    {
      name: "Camera Uploads", ageDays: 40, children: [
        { name: "IMG_2041.jpg", size: 3.1 * MB, mime: "image/jpeg", ageDays: 40 },
        { name: "IMG_2042.jpg", size: 2.8 * MB, mime: "image/jpeg", ageDays: 40 },
      ],
    },
    {
      name: "Taxes", ageDays: 200, children: [
        { name: "2025", ageDays: 120, children: [
          { name: "return.pdf", size: 412 * KB, mime: "application/pdf", ageDays: 120 },
        ] },
        { name: "receipts.zip", size: 18 * MB, mime: "application/zip", ageDays: 190 },
      ],
    },
    { name: "Old projects", ageDays: 400, children: [] },
    notes,
    { name: "trip-plan.md", size: 1.2 * KB, mime: "text/markdown", ageDays: 12,
      body: "# Lisbon, May\n\n- Flights booked\n- Find a place near Alfama\n- Day trip to Sintra\n" },
  ];
}

function count(nodes: Tmpl[]): { items: number; folders: number } {
  let items = 0;
  let folders = 0;
  for (const n of nodes) {
    items++;
    if (n.children) {
      folders++;
      const c = count(n.children);
      items += c.items;
      folders += c.folders;
    }
  }
  return { items, folders };
}

/** templateTotals is what a completed scan of the provider reports. */
export function templateTotals(provider: string): { items: number; folders: number } {
  const c = count(template(provider));
  return { items: c.items, folders: c.folders + 1 }; // + the account root
}

function ago(days: number): string {
  return new Date(Date.now() - days * 86_400_000).toISOString();
}

/**
 * buildIndex produces the index entries for an account: the account's root
 * folder plus everything in the provider template, all origin "discovered".
 */
export function buildIndex(
  account: { id: number; provider: string; display_name: string },
  newId: () => number,
  syncedAt: string,
): SeedFile[] {
  const out: SeedFile[] = [];
  const base = (over: Partial<SeedFile>): SeedFile => ({
    id: newId(), parent_id: null, name: "", is_dir: false, size_bytes: 0,
    mime_type: "", account_id: account.id, created_at: syncedAt, updated_at: syncedAt,
    origin: "discovered", downloadable: true, discovered_at: syncedAt, last_synced_at: syncedAt,
    ...over,
  });
  const root = base({ name: account.display_name, is_dir: true, mime_type: "inode/directory", downloadable: false });
  out.push(root);
  const walk = (nodes: Tmpl[], parent: number) => {
    for (const n of nodes) {
      const isDir = !!n.children;
      const node = base({
        parent_id: parent,
        name: n.name,
        is_dir: isDir,
        size_bytes: n.size ? Math.round(n.size) : 0,
        mime_type: isDir ? "inode/directory" : (n.mime ?? "application/octet-stream"),
        downloadable: !isDir && !n.noContent,
        provider_modified_at: ago(n.ageDays),
        provider_created_at: ago(n.ageDays + 1),
        body: n.body,
      });
      out.push(node);
      if (n.children) walk(n.children, node.id);
    }
  };
  walk(template(account.provider), root.id);
  return out;
}

interface DiscoveryState {
  accounts: Account[];
  files: SeedFile[];
  scans: Scan[];
}

/** startScan queues a scan (or returns the one in progress). */
export function startScan(state: DiscoveryState, accountId: number, newId: () => number): { scan: Scan; created: boolean } {
  const active = state.scans.find((s) => s.account_id === accountId && (s.status === "running" || s.status === "queued"));
  if (active) return { scan: active, created: false };
  const t = new Date().toISOString();
  const scan: Scan = {
    id: newId(), account_id: accountId, status: "running", items_seen: 0,
    items_added: 0, items_updated: 0, items_removed: 0,
    folders_done: 0, folders_total: 1, created_at: t, started_at: t, updated_at: t,
  };
  state.scans.push(scan);
  return { scan, created: true };
}

/**
 * addToIndex indexes the account's first `items` items, leaving out those that
 * are indexed already, and returns how many it added.
 */
function addToIndex(state: DiscoveryState, account: Account, newId: () => number, items: number): number {
  const have = state.files.filter((f) => f.origin === "discovered" && f.account_id === account.id);
  // Always in the same order, a folder before its content; the first is the root.
  const all = buildIndex(account, newId, new Date().toISOString());
  const ids = new Map(have.map((f, i) => [all[i]?.id, f.id]));
  const added = all.slice(have.length, items + 1);
  for (const f of added) if (f.parent_id !== null) f.parent_id = ids.get(f.parent_id) ?? f.parent_id;
  state.files.push(...added);
  return added.length - (have.length === 0 && added.length > 0 ? 1 : 0);
}

/** stopScan ends the scan in progress, if there is one. */
export function stopScan(state: DiscoveryState, accountId: number, newId: () => number): Scan | undefined {
  const scan = state.scans.find((s) => s.account_id === accountId && (s.status === "running" || s.status === "queued"));
  if (!scan) return undefined;
  const account = state.accounts.find((a) => a.id === accountId);
  if (account) scan.items_added = addToIndex(state, account, newId, scan.items_seen);
  scan.status = "cancelled";
  scan.finished_at = scan.updated_at = new Date().toISOString();
  return scan;
}

/** nextSync is when an account is scanned again by itself, if it is. */
export function nextSync(account: Account, scans: Scan[]): string | undefined {
  if (!account.sync_interval_minutes || account.status === "error") return undefined;
  const last = latestScans(scans).find((s) => s.account_id === account.id);
  if (!last) return account.created_at;
  if (!last.finished_at) return undefined;
  return new Date(new Date(last.finished_at).getTime() + account.sync_interval_minutes * 60_000).toISOString();
}

/**
 * advanceScans moves running scans forward and starts those that are due;
 * returns true if anything changed.
 */
export function advanceScans(state: DiscoveryState, newId: () => number): boolean {
  let changed = false;
  const nowMs = Date.now();
  for (const account of state.accounts) {
    const due = nextSync(account, state.scans);
    if (due && new Date(due).getTime() <= nowMs) {
      startScan(state, account.id, newId);
      changed = true;
    }
  }
  for (const scan of state.scans) {
    if (scan.status !== "running") continue;
    const account = state.accounts.find((a) => a.id === scan.account_id);
    if (!account) continue;
    const totals = count(template(account.provider));
    const ratio = Math.min(1, (nowMs - new Date(scan.started_at ?? scan.created_at).getTime()) / SCAN_MS);
    scan.items_seen = Math.floor(totals.items * ratio);
    scan.folders_total = 1 + totals.folders;
    scan.folders_done = Math.floor(scan.folders_total * ratio);
    scan.updated_at = new Date(nowMs).toISOString();
    changed = true;
    if (ratio < 1) continue;

    const t = new Date(nowMs).toISOString();
    scan.items_added = addToIndex(state, account, newId, totals.items);
    for (const f of state.files) {
      if (f.origin === "discovered" && f.account_id === account.id) f.last_synced_at = t;
    }
    scan.status = "completed";
    scan.items_seen = totals.items;
    scan.folders_done = scan.folders_total;
    scan.finished_at = t;
  }
  return changed;
}

/** latestScans returns each account's most recent scan. */
export function latestScans(scans: Scan[]): Scan[] {
  const latest = new Map<number, Scan>();
  for (const s of scans) {
    const cur = latest.get(s.account_id);
    if (!cur || s.id > cur.id) latest.set(s.account_id, s);
  }
  return [...latest.values()].sort((a, b) => a.account_id - b.account_id);
}

export const isDiscoveredNode = (f: FileNode) => f.origin === "discovered";
