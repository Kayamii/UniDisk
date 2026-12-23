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

/** formatUntil renders a coming moment as "in a moment", "in 5 min", "in 3 h", "in 2 days". */
export function formatUntil(iso: string, now = Date.now()): string {
  const m = Math.round((new Date(iso).getTime() - now) / 60_000);
  if (m < 1) return "in a moment";
  if (m < 60) return `in ${m} min`;
  const h = Math.round(m / 60);
  if (h < 48) return `in ${h} h`;
  return `in ${Math.round(h / 24)} days`;
}

/** formatInterval renders a number of minutes as "Every hour", "Every 6 hours", "Every day". */
export function formatInterval(minutes: number): string {
  const [n, unit] =
    minutes % 1440 === 0 ? [minutes / 1440, "day"] : minutes % 60 === 0 ? [minutes / 60, "hour"] : [minutes, "minute"];
  return n === 1 ? `Every ${unit}` : `Every ${n} ${unit}s`;
}
