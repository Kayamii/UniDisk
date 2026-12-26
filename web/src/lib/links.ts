// What public links say about themselves, the same everywhere.

import { useEffect, useRef, useState } from "react";
import { toast } from "sonner";
import type { PresignedURL } from "./api";

export const LIFETIMES = [
  { hours: 24, label: "For 1 day" },
  { hours: 168, label: "For 7 days" },
  { hours: 720, label: "For 30 days" },
  { hours: 0, label: "Until I remove it" },
];

/** What's the matter with a link, or how long it works. */
export function linkState(l: PresignedURL): string {
  switch (l.status) {
    case "revoked":
      return "Revoked";
    case "expired":
      return `Expired ${moment(l.expires_at!)}`;
    case "used_up":
      return "All its downloads are used up";
    case "unavailable":
      return l.file_name ? "Not working: whoever made it can’t open it now" : "Not working: it was deleted, or isn’t shared with you any more";
    default:
      return l.expires_at ? `Works until ${moment(l.expires_at)}` : "Never expires";
  }
}

export const moment = (iso: string) =>
  new Date(iso).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });

export function linkDownloads(l: PresignedURL): string {
  if (l.max_downloads != null) return `${l.downloads} of ${l.max_downloads} downloads`;
  return l.downloads === 0 ? "" : `${l.downloads} ${l.downloads === 1 ? "download" : "downloads"}`;
}

/** Browsers keep the clipboard from pages on plain http, but not this. */
function copyOldWay(text: string): boolean {
  const before = document.activeElement as HTMLElement | null;
  const field = document.createElement("textarea");
  field.value = text;
  field.readOnly = true;
  field.style.position = "fixed";
  field.style.opacity = "0";
  // A dialog takes the focus back from what's outside it.
  (before?.closest("[role=dialog]") ?? document.body).append(field);
  field.select();
  const ok = document.execCommand("copy");
  field.remove();
  before?.focus();
  return ok;
}

/** Copies links, and says for a moment which one was. */
export function useCopyLink() {
  const [copied, setCopied] = useState<number | null>(null);
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  useEffect(() => () => clearTimeout(timer.current), []);
  async function copy(l: { id: number; url: string }) {
    try {
      await navigator.clipboard.writeText(l.url);
    } catch {
      if (!copyOldWay(l.url)) {
        toast.info("Your browser doesn’t allow copying. Here’s the link:", { description: l.url, duration: 30_000 });
        return;
      }
    }
    setCopied(l.id);
    clearTimeout(timer.current);
    timer.current = setTimeout(() => setCopied(null), 2000);
  }
  return { copied, copy };
}
