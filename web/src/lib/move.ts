// Moving items between folders: where to, and what that changes for people.

import { api, type Access, type FileNode, type MoveEffects } from "./api";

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

const WILL: Record<MoveEffects["changes"][number]["to"], string> = {
  none: "will no longer be able to open", view: "will only be able to view", edit: "will be able to change", full: "will own",
};

/** What a move changes for people, in sentences. Empty when nothing changes. */
export async function moveEffects(items: FileNode[], to: Crumb, me?: string): Promise<string[]> {
  const e = await api.previewMove(items.map((f) => f.id), to.id);
  const it = items.length === 1 ? "it" : "them";
  const lines: string[] = [];
  if (e.owner_changes) {
    // Not every selected item need be the user's to give away.
    const what = items.every((f) => f.access === "full") ? "What you move there" : "What’s yours among them";
    lines.push(e.new_owner
      ? `${items.length === 1 ? "It" : "They"} will belong to ${e.new_owner === me ? "you" : e.new_owner}.`
      : `“${to.name}” belongs to someone else. ${what} becomes theirs.`);
  } else if (e.audience_changes && e.changes.length === 0) {
    lines.push(`Who can open or change ${it} will follow the sharing of “${to.name}”.`);
  }
  // One sentence for everyone it changes in the same way.
  const groups = new Map<string, string[]>();
  for (const c of e.changes) {
    if (c.principal_kind === "everyone" && c.to === "none") {
      lines.push(`${items.length === 1 ? "It" : "They"} will no longer be open to everyone.`);
      continue;
    }
    const will = c.from === "none" ? (c.to === "edit" ? "will be able to open and change" : "will be able to open") : WILL[c.to];
    groups.set(will, [...(groups.get(will) ?? []), c.principal_kind === "role" ? `anyone with the ${c.name} role` : c.name]);
  }
  for (const [will, who] of groups) {
    const names = who.slice(0, 3).join(", ") + (who.length > 3 ? ` and ${who.length - 3} more` : "");
    lines.push(`${names.replace(/^anyone/, "Anyone")} ${will} ${it}.`);
  }
  return lines;
}
