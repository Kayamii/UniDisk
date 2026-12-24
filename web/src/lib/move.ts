// Moving items between folders: where to, and what that changes for people.

import { api, type Access, type FileNode, type ShareEntry } from "./api";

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

const key = (e: ShareEntry) => `${e.principal_kind}:${e.principal_id}`;
const names = (all: ShareEntry[]) => {
  const n = [...new Set(all.map((e) => (e.principal_kind === "role" ? `anyone with the ${e.name} role` : e.name)))];
  const text = n.slice(0, 3).join(", ") + (n.length > 3 ? ` and ${n.length - 3} more` : "");
  return text.replace(/^anyone/, "Anyone");
};

/**
 * What a move changes for people: who the items belong to, and who can open
 * them because of the folder they're in. Empty when nothing changes.
 * `from` is the folder the items are in, when they are all in one.
 */
export async function moveEffects(items: FileNode[], from: Crumb | null, to: Crumb, me?: string): Promise<string[]> {
  // Someone who may only edit them can't take them from their owner.
  if (items.some((f) => f.access !== "full")) return [];
  const one = items.length === 1;
  const it = one ? "it" : "them";
  if (to.id != null && to.access !== "full") {
    return [`“${to.name}” belongs to someone else. What you move there becomes theirs.`];
  }
  const [target, source] = await Promise.all([to, from].map((c) => (c?.id != null ? api.fileAccess(c.id) : null)));
  const after = target ? [...target.entries, ...target.inherited] : [];
  const before = source ? [...source.entries, ...source.inherited] : [];
  // Shared with everyone covers every user and role.
  const missing = (all: ShareEntry[], known: ShareEntry[]) =>
    known.some((k) => k.principal_kind === "everyone") ? [] : all.filter((e) => !known.some((k) => key(k) === key(e)));
  const effects: string[] = [];
  const owner = target?.owner;
  if (owner && items.some((f) => (source?.owner ?? f.owner ?? owner) !== owner)) {
    effects.push(`${one ? "It" : "They"} will belong to ${owner === me ? "you" : owner}.`);
  }
  const gain = missing(after, before);
  if (gain.length) effects.push(`${names(gain)} will be able to open ${it} there.`);
  const lose = missing(before, after);
  if (lose.length) effects.push(`${names(lose)} will no longer be able to open ${it} through “${from!.name}”.`);
  return effects;
}
