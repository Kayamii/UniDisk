// Upload requests in the demo, as in backend/internal/api/request_handlers.go.
// Nobody can send anything: there's no server behind them.

import { ApiError, type UploadRequest, type User } from "../api";
import { accessRank, canSee, fileById, requirePrivilege, requireWritableFolder } from "./access";
import type { DemoRequest, SeedFile } from "./seed";
import { db, getBlob, nextId, persist, putBlob } from "./store";
import { freeName } from "./versions";

export function uploadRequests(me: User, method: string, path: string, body: Record<string, unknown>): unknown {
  requirePrivilege(me, "files.upload");
  if (path === "/api/upload-requests/waiting") {
    return { waiting: db().requests.filter((q) => q.created_by === me.email).reduce((n, q) => n + waiting(q), 0) };
  }
  if (path === "/api/upload-requests" && method === "GET") {
    return db().requests.filter((q) => manages(me, q)).map((q) => view(me, q)).sort((a, b) => b.id - a.id);
  }
  if (path === "/api/upload-requests") {
    const folder = fileById(Number(body.folder_id));
    if (!folder) throw new ApiError(400, "parent folder not found");
    requireWritableFolder(me, folder.id);
    const q: DemoRequest = {
      id: nextId(), token: Array.from(crypto.getRandomValues(new Uint8Array(16)), (x) => x.toString(16).padStart(2, "0")).join(""),
      folder_id: folder.id, title: "", message: "", has_password: false, created_at: new Date().toISOString(), expires_at: null,
      last_used_at: null, revoked_at: null, max_files: 50, max_file_bytes: 1024 ** 3, allowed_ext: [], require_review: true,
      received: 0, created_by: me.email, files: [],
    };
    change(q, body);
    db().requests.push(q);
    persist();
    return view(me, q);
  }

  const [, id, action] = path.match(/^\/api\/upload-requests\/(\d+)(?:\/(files|review))?$/) ?? [];
  const q = find(me, Number(id));
  if (action === "files") return [...q.files].sort((a, b) => Number(b.waiting) - Number(a.waiting) || b.id - a.id);
  if (action === "review") return review(me, q, (body.accept ?? []) as number[], (body.reject ?? []) as number[]);
  if (method === "DELETE") q.revoked_at ??= new Date().toISOString();
  else {
    if (q.revoked_at) throw new ApiError(409, "this request was closed; make a new one");
    change(q, body);
  }
  persist();
  return method === "DELETE" ? undefined : view(me, q);
}

const waiting = (q: DemoRequest) => q.files.filter((f) => f.waiting).length;

function manages(me: User, q: DemoRequest): boolean {
  return q.created_by === me.email || me.privileges.includes("files.all") || accessRank(me, fileById(q.folder_id)) === 3;
}

function find(me: User, id: number): DemoRequest {
  const q = db().requests.find((x) => x.id === id);
  if (!q || !manages(me, q)) throw new ApiError(404, "upload request not found");
  return q;
}

/** A file that waits, to read its content. */
export function receivedFile(me: User, requestId: number, id: number): SeedFile {
  const f = find(me, requestId).files.find((x) => x.id === id && x.waiting);
  if (!f) throw new ApiError(404, "this file doesn't wait for review any more");
  return { ...f, parent_id: null, is_dir: false, created_at: f.received_at, updated_at: f.received_at };
}

function review(me: User, q: DemoRequest, accept: number[], reject: number[]) {
  const out = { added: 0, rejected: 0, failed: 0, top_level: false };
  const folder = fileById(q.folder_id);
  if (accept.length > 0 && q.folder_id != null) {
    if (!folder && db().trash.some((t) => t.files.some((f) => f.id === q.folder_id))) {
      throw new ApiError(409, "the folder for these files is in the recycle bin; restore it first");
    }
    if (folder) requireWritableFolder(me, folder.id);
  }
  for (const f of q.files.filter((x) => x.waiting && accept.includes(x.id))) {
    const at = new Date().toISOString();
    const file: SeedFile = {
      id: nextId(), parent_id: folder?.id ?? null, name: freeName(me, folder?.id ?? null, f.name), is_dir: false, size_bytes: f.size_bytes,
      mime_type: f.mime_type, account_id: f.account_id, created_at: at, updated_at: at, owner_id: me.id,
    };
    putBlob(file.id, getBlob(f.id));
    db().files.push(file);
    f.waiting = false;
    out.added++;
  }
  const gone = q.files.filter((x) => x.waiting && reject.includes(x.id));
  q.files = q.files.filter((f) => !gone.includes(f));
  out.rejected = gone.length;
  out.top_level = !folder && out.added > 0;
  persist();
  return out;
}

function view(me: User, { files, token, ...q }: DemoRequest): UploadRequest {
  const maker = db().users.find((u) => u.email === q.created_by);
  const folder = fileById(q.folder_id);
  const takes = !!maker?.privileges.includes("files.upload") && accessRank(maker, folder) >= 2;
  const inBin = db().trash.some((t) => t.files.some((f) => f.id === q.folder_id));
  const mine = q.created_by === me.email;
  return {
    ...q, waiting: files.filter((f) => f.waiting).length, folder_id: folder || inBin ? q.folder_id : null,
    folder_name: folder && canSee(me, folder) ? folder.name : "", mine, created_by: mine ? undefined : q.created_by,
    url: `${location.origin}${import.meta.env.BASE_URL}u/${token}`,
    status: q.revoked_at ? "revoked"
      : q.expires_at && Date.parse(q.expires_at) < Date.now() ? "expired"
        : q.received >= q.max_files ? "full"
          : takes ? "working" : "unavailable",
  };
}

function change(q: DemoRequest, o: Record<string, unknown>) {
  if (typeof o.title === "string") q.title = o.title.trim();
  if (typeof o.message === "string") q.message = o.message.trim();
  if (typeof o.password === "string") q.has_password = o.password !== "";
  if (typeof o.max_files === "number") q.max_files = o.max_files;
  if (typeof o.max_file_bytes === "number") q.max_file_bytes = o.max_file_bytes;
  if (Array.isArray(o.allowed_ext)) q.allowed_ext = o.allowed_ext as string[];
  if (typeof o.require_review === "boolean") q.require_review = o.require_review;
  if (typeof o.expires_in_hours === "number") {
    q.expires_at = o.expires_in_hours > 0 ? new Date(Date.now() + o.expires_in_hours * 3_600_000).toISOString() : null;
  }
}
