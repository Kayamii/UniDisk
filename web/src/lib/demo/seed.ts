// Seed data for the demo build. Everything here is fictional — it exists only
// to make the public demo look like a real, lived-in UniDisk instance.

import type {
  CompressionSkip,
  Account, APIKey, FileNode, LinkEvent, PresignedURL, Privilege, ReceivedFile, RecentItem, Role, Scan, Settings, UploadRequest, User,
} from "../api";
import type { DemoShare } from "./access";
import { buildIndex, templateTotals } from "./discovery";

export const GB = 1024 ** 3;
export const MB = 1024 ** 2;

/** Fixed "now" offsets keep the seeded timestamps plausible on any day. */
function daysAgo(n: number): string {
  return new Date(Date.now() - n * 86_400_000).toISOString();
}

export const ALL_PRIVILEGES: Privilege[] = [
  "files.view", "files.upload", "files.download", "files.delete", "files.all",
  "providers.manage", "users.manage", "roles.manage", "settings.manage", "shares.manage",
];

export const DEMO_ADMIN: User = {
  id: 1,
  email: "admin@unidisk.local",
  role_id: 1,
  role_name: "Admin",
  must_change_password: false,
  privileges: ALL_PRIVILEGES,
  created_at: daysAgo(96),
};

export function seedUsers(): User[] {
  return [
    DEMO_ADMIN,
    {
      id: 2, email: "maya@unidisk.local", role_id: 2, role_name: "Viewer",
      must_change_password: false,
      privileges: ["files.view", "files.download"],
      created_at: daysAgo(41),
    },
    {
      id: 3, email: "devbot@unidisk.local", role_id: 3, role_name: "Uploader",
      must_change_password: false,
      privileges: ["files.view", "files.upload", "files.download"],
      created_at: daysAgo(12),
    },
  ];
}

export function seedRoles(): Role[] {
  return [
    { id: 1, name: "Admin", is_system: true, privileges: ALL_PRIVILEGES },
    { id: 2, name: "Viewer", is_system: true, privileges: ["files.view", "files.download"] },
    {
      id: 3, name: "Uploader", is_system: false,
      privileges: ["files.view", "files.upload", "files.download"],
    },
  ];
}

// A pool built from several free tiers — the pitch of the project, made literal.
export function seedAccounts(): Account[] {
  return [
    {
      id: 1, provider: "googledrive", display_name: "Google Drive · personal",
      status: "active", quota_bytes: 15 * GB, used_bytes: 11.2 * GB,
      priority: 0, created_at: daysAgo(96), sync_interval_minutes: 1440,
    },
    {
      id: 2, provider: "googledrive", display_name: "Google Drive · archive",
      status: "active", quota_bytes: 15 * GB, used_bytes: 3.4 * GB,
      priority: 0, created_at: daysAgo(88),
    },
    {
      id: 3, provider: "onedrive", display_name: "OneDrive · work",
      status: "active", quota_bytes: 5 * GB, used_bytes: 2.1 * GB,
      priority: 0, created_at: daysAgo(60),
    },
    {
      id: 4, provider: "dropbox", display_name: "Dropbox · shared",
      status: "active", quota_bytes: 2 * GB, used_bytes: 1.7 * GB,
      priority: 0, created_at: daysAgo(45),
    },
    {
      id: 5, provider: "s3", display_name: "Backblaze B2 · cold",
      status: "active", quota_bytes: 50 * GB, used_bytes: 6.9 * GB,
      priority: 0, created_at: daysAgo(21),
    },
  ];
}

export function seedSettings(): Settings {
  return { fill_threshold_pct: 80, default_upload_visibility: "private", trash_retention_days: 30, versions_keep: 10, versions_max_age_days: 0,
    upload_chunk_mb: 8, upload_session_ttl_hours: 24, max_concurrent_uploads_per_user: 4, max_concurrent_uploads: 32,
    zip_max_files: 10_000, zip_max_gb: 20, compression_auto: false };
}

export function seedApiKeys(): APIKey[] {
  return [
    {
      id: 1, name: "backup-cron", key_prefix: "udk_9f3a",
      privileges: ["files.view", "files.upload"],
      created_at: daysAgo(30), expires_at: null, last_used_at: daysAgo(0.2),
    },
    {
      id: 2, name: "website-assets", key_prefix: "udk_c71b",
      privileges: ["files.view", "files.download"],
      created_at: daysAgo(14), expires_at: daysAgo(-76), last_used_at: daysAgo(2),
    },
  ];
}

/** A public link as stored: what depends on who asks, or when, isn't. */
export type DemoLink = Omit<PresignedURL, "file_name" | "is_dir" | "url" | "working" | "status" | "can_change" | "created_by"> & {
  created_by: string;
  events: LinkEvent[];
};

export function seedPresigned(): DemoLink[] {
  const link = (id: number, token: string, file_id: number, more: Partial<DemoLink>): DemoLink => ({
    id, token, file_id, created_at: daysAgo(3), expires_at: null, downloads: 0, label: "", has_password: false, max_downloads: null,
    last_used_at: null, revoked_at: null, visitors: 0, created_by: DEMO_ADMIN.email, events: [], ...more,
  });
  return [
    link(1, "kR3xN8pQ2vLm", 21, {
      expires_at: daysAgo(-4), downloads: 12, last_used_at: daysAgo(0.1), visitors: 3, label: "Board members",
      events: [
        { at: daysAgo(0.1), kind: "downloaded", client: "phone", name: "quarterly-report.pdf", visitor: 3 },
        { at: daysAgo(1), kind: "downloaded", client: "computer", name: "quarterly-report.pdf", visitor: 1 },
        { at: daysAgo(2), kind: "downloaded", client: "program", name: "quarterly-report.pdf", visitor: 2 },
      ],
    }),
  ];
}

/** An upload request as stored, with what was sent for it. */
export type DemoRequest = Omit<UploadRequest, "url" | "folder_name" | "status" | "mine" | "created_by" | "waiting"> & {
  token: string;
  created_by: string;
  files: (ReceivedFile & { account_id: number })[];
};

export function seedRequests(): DemoRequest[] {
  const file = (id: number, name: string, size_bytes: number, mime_type: string, age: number, sender_name: string, sender_email: string, waiting = true) =>
    ({ id, name, size_bytes, mime_type, received_at: daysAgo(age), sender_name, sender_email, waiting, account_id: 1 });
  return [{
    id: 1, token: "pW4tY9dF6hJz", folder_id: 30, title: "Signed contracts", message: "Please send your signed copy as a PDF. Thank you!",
    has_password: false, created_at: daysAgo(6), expires_at: daysAgo(-8), last_used_at: daysAgo(0.05), revoked_at: null,
    max_files: 20, max_file_bytes: 100 * MB, allowed_ext: ["pdf"], require_review: true, received: 3, created_by: DEMO_ADMIN.email,
    files: [
      file(953, "agreement-signed.pdf", 1.3 * MB, "application/pdf", 0.05, "Priya Nair", "priya@example.com"),
      file(952, "scan 0012.pdf", 4.8 * MB, "application/pdf", 0.8, "", ""),
      file(951, "contract-lindqvist.pdf", 812_000, "application/pdf", 3, "Jonas Lindqvist", "jonas@example.com", false),
    ],
  }];
}

/**
 * A demo file tree. `body` (when present) is inlined text used to make preview
 * and download work for seeded files without any network access; binary-ish
 * files are generated on demand instead (see demoFileBytes).
 */
export interface SeedFile extends FileNode {
  body?: string;
  /** Who created it (the demo admin unless set). */
  owner_id?: number;
  /** Who gave it its current content and when, if that was later. */
  content_by?: number;
  content_at?: string;
  /** What it takes up since it was compressed, or why it isn't. */
  stored_bytes?: number;
  not_compressed?: CompressionSkip;
}

/** What a file contained before. */
export interface DemoVersion {
  id: number;
  file_id: number;
  account_id: number;
  size_bytes: number;
  mime_type: string;
  uploaded_by: number;
  uploaded_at: string;
  replaced_at: string;
  body?: string;
  stored_bytes?: number;
  not_compressed?: SeedFile["not_compressed"];
}

/** Earlier drafts of two of the admin's files, one of them last edited by devbot. */
export function seedVersions(): DemoVersion[] {
  const v = (id: number, file_id: number, account_id: number, size_bytes: number, mime_type: string, age: number, replaced: number, body?: string, uploaded_by = 1): DemoVersion =>
    ({ id, file_id, account_id, size_bytes, mime_type, uploaded_by, uploaded_at: daysAgo(age), replaced_at: daysAgo(replaced), body });
  return [
    v(901, 21, 3, 1.9 * MB, "application/pdf", 12, 6),
    v(902, 21, 1, 2.2 * MB, "application/pdf", 6, 3),
    v(903, 61, 2, 4_900, "text/markdown", 19, 5,
      "# Roadmap\n\n## Shipped\n- Round-robin routing across accounts\n\n## Next\n- Presigned share links\n- Scoped API keys\n", 3),
  ];
}

export function seedFiles(): SeedFile[] {
  return [...seedManagedFiles(), ...seedIndexedFiles()];
}

function seedManagedFiles(): SeedFile[] {
  const f = (
    id: number, parent_id: number | null, name: string, is_dir: boolean,
    size_bytes: number, mime_type: string, account_id: number | undefined,
    ageDays: number, body?: string, owner_id?: number
  ): SeedFile => ({
    id, parent_id, name, is_dir, size_bytes, mime_type, account_id,
    created_at: daysAgo(ageDays), updated_at: daysAgo(ageDays), body, owner_id,
  });

  return [
    // Root folders
    f(1, null, "Documents", true, 0, "", undefined, 90),
    f(2, null, "Photos", true, 0, "", undefined, 88),
    f(3, null, "Projects", true, 0, "", undefined, 70),
    f(4, null, "Backups", true, 0, "", undefined, 55),

    // Root files
    f(20, null, "README.md", false, 4_812, "text/markdown", 1, 6,
      `# Unified pool\n\nThis folder is served from five different cloud accounts.\nYou can't tell which is which — that's the point.\n\n- Uploads are routed round-robin across accounts under 80% full\n- Metadata lives in UniDisk; the bytes live in your providers\n- Share links are presigned and expire on a schedule you pick\n`),
    f(21, null, "quarterly-report.pdf", false, 2.4 * MB, "application/pdf", 3, 3),
    f(22, null, "budget-2026.csv", false, 18_204, "text/csv", 2, 9,
      "month,plan,actual,delta\nJan,4200,3980,-220\nFeb,4200,4310,110\nMar,4400,4405,5\nApr,4400,4120,-280\nMay,4600,4590,-10\nJun,4600,4880,280\n"),

    // Documents/
    f(30, 1, "Contracts", true, 0, "", undefined, 80),
    f(31, 1, "meeting-notes.md", false, 7_340, "text/markdown", 4, 2,
      `# Weekly sync\n\n## Storage\n- Dropbox account is at 85% — routing skipped it this week\n- Added Backblaze B2 for cold archives (50 GB)\n\n## Next\n- [ ] Rotate the backup-cron API key\n- [ ] Move 2023 photos to the archive account\n`),
    f(32, 1, "invoice-0042.pdf", false, 184_320, "application/pdf", 1, 17),
    f(33, 1, "onboarding.txt", false, 2_048, "text/plain", 2, 24,
      "Welcome!\n\n1. Sign in with the credentials your admin gave you.\n2. Change your password when prompted.\n3. Drag files anywhere onto the file list to upload.\n\nYour files are spread across every connected account automatically.\n"),

    // Documents/Contracts/
    f(40, 30, "msa-signed.pdf", false, 512_000, "application/pdf", 5, 63),
    f(41, 30, "nda-template.md", false, 3_100, "text/markdown", 2, 71,
      "# Mutual NDA (template)\n\nThis is placeholder text in a demo instance.\nNothing here is a real agreement.\n"),

    // Photos/
    f(50, 2, "iceland-2025.jpg", false, 4.1 * MB, "image/jpeg", 1, 34),
    f(51, 2, "team-offsite.png", false, 1.8 * MB, "image/png", 2, 28),
    f(52, 2, "sunset-timelapse.mp4", false, 68 * MB, "video/mp4", 5, 26),
    f(53, 2, "profile.png", false, 240_128, "image/png", 3, 12),

    // Projects/
    f(60, 3, "unidisk", true, 0, "", undefined, 70),
    f(61, 3, "roadmap.md", false, 5_600, "text/markdown", 4, 5,
      "# Roadmap\n\n## Shipped\n- Round-robin routing across accounts\n- Presigned share links\n- Scoped API keys\n\n## Considering\n- Client-side encryption before upload\n- Chunked files spanning multiple accounts\n- WebDAV endpoint\n"),

    // Projects/unidisk/
    f(70, 60, "docker-compose.yml", false, 1_284, "text/yaml", 1, 11,
      `services:\n  unidisk:\n    image: ghcr.io/kayamii/unidisk:latest\n    ports:\n      - "8080:8080"\n    volumes:\n      - unidisk-data:/data\n    environment:\n      UNIDISK_ADMIN_EMAIL: admin@example.com\n      UNIDISK_ADMIN_PASSWORD: change-me\n\nvolumes:\n  unidisk-data:\n`),
    f(71, 60, "notes.txt", false, 940, "text/plain", 3, 8,
      "Stream-through means the server never buffers a whole file to disk.\nBytes go: browser -> UniDisk -> provider, in one pass.\n"),

    // Backups/
    f(80, 4, "db-2026-08-14.sql.gz", false, 312 * MB, "application/gzip", 5, 1),
    f(81, 4, "db-2026-08-13.sql.gz", false, 309 * MB, "application/gzip", 5, 2),
    f(82, 4, "db-2026-08-12.sql.gz", false, 311 * MB, "application/gzip", 5, 3),

    // Another user's folder, shared with the admin's role
    f(5, null, "Release builds", true, 0, "", undefined, 4, undefined, 3),
    f(90, 5, "unidisk-linux-amd64.tar.gz", false, 24 * MB, "application/gzip", 2, 4, undefined, 3),
    f(91, 5, "checksums.txt", false, 412, "text/plain", 1, 4,
      "9f2c1e  unidisk-linux-amd64.tar.gz\n", 3),
  ];
}

/** Something deleted: the item, then everything in it. */
export interface DemoTrash {
  owner_id: number;
  /** The folder it was in. */
  parent_id: number | null;
  deleted_by: number;
  deleted_at: string;
  expires_at: string;
  files: SeedFile[];
}

/** What the demo admin deleted lately, and a file devbot has in the bin. */
export function seedTrash(): DemoTrash[] {
  const f = (id: number, parent_id: number | null, name: string, is_dir: boolean, size_bytes: number, mime_type: string, account_id?: number): SeedFile =>
    ({ id, parent_id, name, is_dir, size_bytes, mime_type, account_id, created_at: daysAgo(80), updated_at: daysAgo(60) });
  const t = (age: number, parent_id: number | null, files: SeedFile[], owner_id = 1): DemoTrash =>
    ({ owner_id, parent_id, deleted_by: 1, deleted_at: daysAgo(age), expires_at: daysAgo(age - 30), files });
  return [
    t(2, 1, [f(100, null, "budget-draft.xlsx", false, 88_064, "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", 3)]),
    t(9, null, [
      f(101, null, "Old website", true, 0, ""),
      f(102, 101, "index.html", false, 9_216, "text/html", 1),
      f(103, 101, "hero.jpg", false, 2.6 * MB, "image/jpeg", 2),
      f(104, 101, "assets.zip", false, 41 * MB, "application/zip", 5),
    ]),
    t(26, 5, [{ ...f(105, null, "unidisk-windows-old.zip", false, 23 * MB, "application/zip", 2), owner_id: 3 }], 3),
  ];
}

/** Who the seeded items are shared with (user 1 is the admin, 3 is devbot). */
export function seedShares(): DemoShare[] {
  const s = (
    file_id: number, kind: DemoShare["kind"], id: number,
    permission: DemoShare["permission"], by: string, ageDays: number
  ): DemoShare => ({ file_id, kind, id, permission, by, at: daysAgo(ageDays) });
  const admin = DEMO_ADMIN.email;
  return [
    s(2, "everyone", 0, "view", admin, 28),
    s(3, "role", 3, "edit", admin, 11),
    s(21, "user", 2, "view", admin, 3),
    s(5, "role", 1, "view", "devbot@unidisk.local", 4),
    s(seedIndexedFiles()[0].id, "everyone", 0, "view", admin, 0.04),
  ];
}

export interface DemoRecent {
  user_id: number;
  file_id: number;
  used: RecentItem["used"];
  used_at: string;
}

/** What the demo admin did lately, and their favorites. */
export function seedRecent(): DemoRecent[] {
  const r = (file_id: number, used: DemoRecent["used"], ageDays: number): DemoRecent =>
    ({ user_id: 1, file_id, used, used_at: daysAgo(ageDays) });
  return [r(31, "opened", 0.1), r(21, "downloaded", 1), r(91, "opened", 2), r(53, "uploaded", 12)];
}

export function seedFavorites(): { user_id: number; file_id: number }[] {
  return [60, 21].map((file_id) => ({ user_id: 1, file_id }));
}

// The "Google Drive · personal" account has been scanned: its pre-existing
// content is indexed and browsable (read-only) under a folder named after it.
// The Backblaze account's last scan failed, to show what that looks like.
const INDEXED_ACCOUNT = 1;
const FAILED_ACCOUNT = 5;

export function seedScans(): Scan[] {
  const finished = daysAgo(0.05);
  const totals = templateTotals("googledrive");
  return [
    {
      id: 1, account_id: INDEXED_ACCOUNT, status: "completed", items_seen: totals.items,
      items_added: 2, items_updated: 1, items_removed: 0,
      folders_done: totals.folders, folders_total: totals.folders, created_at: finished, started_at: finished,
      updated_at: finished, finished_at: finished,
    },
    {
      id: 2, account_id: FAILED_ACCOUNT, status: "failed", items_seen: 0,
      items_added: 0, items_updated: 0, items_removed: 0,
      folders_done: 0, folders_total: 1, error: "the provider is rate-limiting requests; try again later",
      created_at: daysAgo(1), started_at: daysAgo(1), updated_at: daysAgo(1), finished_at: daysAgo(1),
    },
  ];
}

export function seedIndexedFiles(): SeedFile[] {
  const account = seedAccounts().find((a) => a.id === INDEXED_ACCOUNT)!;
  let id = 5000;
  return buildIndex(account, () => ++id, daysAgo(0.05));
}
