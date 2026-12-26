// Public links in the demo, as in backend/internal/api/presigned_handlers.go.
// Nobody can open them: there's no server behind them.

import { ApiError, type LinkEvent, type PresignedURL, type User } from "../api";
import { canSee, ownsFile, requirePrivilege, requireVisible } from "./access";
import type { DemoLink } from "./seed";
import { db, nextId, persist } from "./store";

export function publicLinks(
  me: User, method: string, path: string, params: URLSearchParams, body: Record<string, unknown>,
): PresignedURL[] | PresignedURL | LinkEvent[] | undefined {
  const manages = me.privileges.includes("shares.manage");
  const id = Number(path.match(/^\/api\/presigned\/(\d+)(\/activity)?$/)?.[1]);
  const listing = path === "/api/presigned" && method === "GET";
  if (!manages || !(listing || method === "DELETE")) requirePrivilege(me, "files.download");

  if (listing) return list(me, params);
  if (path === "/api/presigned" && method === "POST") {
    const file = requireVisible(me, Number(body.file_id));
    if (!file.is_dir && file.downloadable === false) throw new ApiError(409, "this item cannot be downloaded from its provider");
    const link: DemoLink = {
      id: nextId(), token: Array.from(crypto.getRandomValues(new Uint8Array(16)), (x) => x.toString(16).padStart(2, "0")).join(""),
      file_id: file.id, created_at: new Date().toISOString(), expires_at: null, downloads: 0, label: "", has_password: false,
      max_downloads: null, last_used_at: null, revoked_at: null, visitors: 0, created_by: me.email, events: [],
    };
    change(link, body);
    db().presigned.push(link);
    persist();
    return view(me, link);
  }

  const link = db().presigned.find((l) => l.id === id);
  if (!link || !(link.created_by === me.email || ownsFile(me, link.file_id) || (manages && method === "DELETE"))) {
    throw new ApiError(404, "link not found");
  }
  if (path.endsWith("/activity")) return link.events;
  if (method === "DELETE") link.revoked_at ??= new Date().toISOString();
  else {
    if (link.revoked_at) throw new ApiError(409, "this link was revoked; make a new one");
    requireVisible(me, link.file_id);
    change(link, body);
  }
  persist();
  return method === "DELETE" ? undefined : view(me, link);
}

function list(me: User, params: URLSearchParams): PresignedURL[] {
  const everyone = params.get("all") === "1";
  if (everyone) requirePrivilege(me, "shares.manage");
  const fileId = params.has("file_id") ? Number(params.get("file_id")) : null;
  if (fileId != null) requireVisible(me, fileId);
  const manages = everyone || (fileId != null && ownsFile(me, fileId));
  return db().presigned
    .filter((l) => fileId == null || (l.file_id === fileId && !l.revoked_at))
    .filter((l) => manages || l.created_by === me.email)
    .map((l) => view(me, l))
    // Whoever made it isn't told what it's called now.
    .map((l) => (l.working || manages ? l : { ...l, file_name: "", url: "", token: "", can_change: false }))
    .sort((a, b) => b.id - a.id);
}

function view(me: User, { events: _, ...l }: DemoLink): PresignedURL {
  const maker = db().users.find((u) => u.email === l.created_by);
  // In the bin it keeps its name.
  const deleted = db().trash.flatMap((t) => t.files).find((f) => f.id === l.file_id);
  const file = db().files.find((f) => f.id === l.file_id);
  const working = !!maker && maker.privileges.includes("files.download") && !!file && canSee(maker, file);
  const mine = l.created_by === me.email || ownsFile(me, l.file_id);
  return {
    ...l, working, file_name: (file ?? deleted)?.name ?? "", is_dir: !!(file ?? deleted)?.is_dir, can_change: mine,
    token: mine ? l.token : "", url: mine ? `${location.origin}${import.meta.env.BASE_URL}s/${l.token}` : "",
    status: l.revoked_at ? "revoked"
      : l.expires_at && Date.parse(l.expires_at) < Date.now() ? "expired"
        : l.max_downloads != null && l.downloads >= l.max_downloads ? "used_up"
          : working ? "working" : "unavailable",
  };
}

function change(l: DemoLink, o: Record<string, unknown>) {
  if (typeof o.label === "string") l.label = o.label.trim();
  if (typeof o.password === "string") l.has_password = o.password !== "";
  if (typeof o.max_downloads === "number") l.max_downloads = o.max_downloads || null;
  if (typeof o.expires_in_hours === "number") {
    l.expires_at = o.expires_in_hours > 0 ? new Date(Date.now() + o.expires_in_hours * 3_600_000).toISOString() : null;
  }
}
