// Human-facing provider names, for places that show where a file lives.
// (GET /api/providers carries these too, but needs providers.manage.)
const TITLES: Record<string, string> = {
  googledrive: "Google Drive",
  dropbox: "Dropbox",
  onedrive: "OneDrive",
  box: "Box",
  pcloud: "pCloud",
  s3: "S3",
};

export function providerTitle(name: string | undefined): string {
  if (!name) return "a storage provider";
  return TITLES[name] ?? name;
}

/** formatAgo renders a past timestamp as "just now", "5 min ago", "3 days ago". */
export function formatAgo(iso: string | undefined, now = Date.now()): string {
  if (!iso) return "";
  const s = Math.max(0, Math.round((now - new Date(iso).getTime()) / 1000));
  if (s < 45) return "just now";
  const m = Math.round(s / 60);
  if (m < 60) return `${m} min ago`;
  const h = Math.round(m / 60);
  if (h < 24) return `${h} h ago`;
  const d = Math.round(h / 24);
  return d === 1 ? "yesterday" : `${d} days ago`;
}
