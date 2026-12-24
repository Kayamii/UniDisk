// Moving items between folders: where to, and what that changes for people.

import { api, type Access, type FileNode } from "./api";

/** A folder on the way to where the user is; id null is the top level. */
export interface Crumb {
  id: number | null;
  name: string;
  /** Inside content indexed from a provider (read-only in UniDisk). */
  discovered?: boolean;
  accountId?: number;
  /** When the indexed account was last scanned. */
  syncedAt?: string;
  /** What the user can do in this folder. */
  access?: Access;
  /** Shared, so everything inside is too (known to who manages it). */
  shared?: boolean;
}

export const itemsLabel = (items: FileNode[]) =>
  items.length === 1 ? `“${items[0].name}”` : `${items.length.toLocaleString()} items`;

/** Whether the items may go there, as far as the page can tell; the server decides. */
export function canMoveTo(items: FileNode[], to: Crumb): boolean {
  if (items.length === 0 || to.discovered || items.some((f) => f.id === to.id)) return false;
  if (items.every((f) => (f.parent_id ?? null) === to.id)) return false; // already there
  if (to.id == null) return items.every((f) => f.access === "full");
  return to.access === "edit" || to.access === "full";
}

/** How many items one move may have. */
export const MAX_MOVE = 1000;

/** What a move changes for people, in sentences. Empty when nothing changes. */
export async function moveEffects(items: FileNode[], to: Crumb, me?: string): Promise<string[]> {
  const e = await api.previewMove(items.map((f) => f.id), to.id);
  const one = items.length === 1;
  const they = (n: number) => (one ? "It" : n < items.length ? "Some of them" : "They");
  const them = (n: number) => (one ? "it" : n < items.length ? "some of them" : "them");
  const lines: string[] = [];
  if (e.owner_changes > 0) {
    // Not every selected item need be the user's to give away.
    const what = items.every((f) => f.access === "full") ? "What you move there" : "What’s yours among them";
    lines.push(e.new_owner
      ? `${they(e.owner_changes)} will belong to ${e.new_owner === me ? "you" : e.new_owner}.`
      : `“${to.name}” belongs to someone else. ${what} becomes theirs.`);
  } else if (e.audience_changes && e.changes.length === 0) {
    lines.push(`Who can open or change ${them(items.length)} will follow the sharing of “${to.name}”.`);
  }
  // One sentence for all it changes in the same way.
  const groups = new Map<string, string[]>();
  for (const c of e.changes) {
    const it = them(c.items);
    if (c.to === "none" && c.principal_kind === "everyone") {
      lines.push(`${they(c.items)} will no longer be open to everyone.`);
    } else if (c.to === "none" && c.principal_kind === "role") {
      // Some of its people may have access otherwise.
      lines.push(`The ${c.name} role will no longer give access to ${it}.`);
    } else {
      const will = c.to === "none" ? `will no longer be able to open ${it}`
        : c.to === "view" ? (c.from === "none" ? `will be able to open ${it}` : `will only be able to view ${it}`)
        : c.from === "none" ? `will be able to open and change ${it}`
        : c.from === "full" ? `will still be able to change ${it}` : `will be able to change ${it}`;
      groups.set(will, [...(groups.get(will) ?? []), c.principal_kind === "role" ? `anyone with the ${c.name} role` : c.name]);
    }
  }
  for (const [will, who] of groups) {
    const names = who.slice(0, 3).join(", ") + (who.length > 3 ? ` and ${who.length - 3} more` : "");
    lines.push(`${names.replace(/^anyone/, "Anyone")} ${will}.`);
  }
  return lines;
}
