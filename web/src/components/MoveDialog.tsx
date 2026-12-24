import { useEffect, useRef, useState } from "react";
import { ChevronRight, Folder, Loader2, Users } from "lucide-react";
import { api, ApiError, isDiscovered, type FileNode, type SharedItem } from "@/lib/api";
import { useAuth } from "@/lib/auth";
import { canMoveTo, itemsLabel, moveEffects, type Crumb } from "@/lib/move";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";

const PAGE = 500;
const HOME: Crumb = { id: null, name: "Home" };
// Not a folder to move to, only the way to those others share.
const SHARED: Crumb = { id: -1, name: "Shared with me" };

const toCrumb = (f: FileNode): Crumb => ({ id: f.id, name: f.name, access: f.access, shared: f.shared });

/**
 * MoveDialog asks for the folder to move items to. It opens where the items
 * are; the folder being looked at is the one they'd move to.
 */
export function MoveDialog({ items, from, onMove, onClose }: {
  items: FileNode[];
  /** The folders down to where the items are, without the top level. Null when they're in several. */
  from: Crumb[] | null;
  /** Moves them; rejects with the reason if that's refused. */
  onMove: (to: Crumb[]) => Promise<void>;
  onClose: () => void;
}) {
  const { user, can } = useAuth();
  const seesAll = can("files.all");
  // Someone who may only edit the items can't take them out of the owner's
  // folders, so their own aren't offered.
  const editing = items.some((f) => f.access !== "full");
  const top = editing ? [SHARED] : [HOME];
  const [trail, setTrail] = useState<Crumb[]>([...top, ...(from ?? [])]);
  const [folders, setFolders] = useState<FileNode[] | null>(null);
  const [more, setMore] = useState(false);
  const [sharedFolders, setSharedFolders] = useState<SharedItem[]>([]);
  const [effects, setEffects] = useState<string[] | null>([]);
  const [error, setError] = useState<string | null>(null);
  const [moving, setMoving] = useState(false);

  const here = trail[trail.length - 1];
  const shownHere = useRef(here);
  shownHere.current = here;
  const allowed = here !== SHARED && canMoveTo(items, here);
  const alreadyHere = here !== SHARED && items.every((f) => (f.parent_id ?? null) === here.id);

  // Folders others share: also those to view, which may hold some that the
  // user can add to. An admin finds them at the top level.
  useEffect(() => {
    if (seesAll) return;
    api.sharedWithMe({ limit: 1000, offset: 0 })
      .then((all) => setSharedFolders(all.filter((f) => f.is_dir && !isDiscovered(f))))
      .catch(() => {});
  }, [seesAll]);

  function fetchFolders(offset: number) {
    return api.files(here.id, { limit: PAGE, offset }).then((page) => ({
      folders: page.filter((f) => f.is_dir && !isDiscovered(f)),
      // Folders are listed first.
      more: page.length === PAGE && page[page.length - 1].is_dir,
      read: page.length,
    }));
  }
  const [read, setRead] = useState(0);

  useEffect(() => {
    setError(null);
    setMore(false);
    if (here === SHARED) return;
    let stale = false;
    setFolders(null);
    fetchFolders(0).then((r) => {
      if (stale) return;
      setFolders(r.folders);
      setMore(r.more);
      setRead(r.read);
    }).catch((e) => {
      if (stale) return;
      setFolders([]);
      setError(e instanceof ApiError ? e.message : "Couldn’t open this folder");
    });
    return () => { stale = true; };
    // eslint-disable-next-line react-hooks/exhaustive-deps -- fetchFolders only depends on `here`
  }, [here]);

  const [refused, setRefused] = useState<string | null>(null);
  // Before moving, say who gains or loses access, or why it can't be done.
  // Null while finding out.
  useEffect(() => {
    setRefused(null);
    if (!allowed) { setEffects([]); return; }
    let stale = false;
    setEffects(null);
    moveEffects(items, here, user?.email).catch((e) => {
      if (!stale) setRefused(e instanceof ApiError ? e.message : "Couldn’t check this folder");
      return [];
    }).then((e) => { if (!stale) setEffects(e); });
    return () => { stale = true; };
    // eslint-disable-next-line react-hooks/exhaustive-deps -- the items don't change while the dialog is open
  }, [here, allowed]);

  async function loadMore() {
    try {
      const r = await fetchFolders(read);
      if (shownHere.current !== here) return; // another folder was opened meanwhile
      setFolders((prev) => {
        const seen = new Set(prev?.map((f) => f.id));
        return [...(prev ?? []), ...r.folders.filter((f) => !seen.has(f.id))];
      });
      setMore(r.more);
      setRead(read + r.read);
    } catch (e) {
      if (shownHere.current !== here) return;
      setError(e instanceof ApiError ? e.message : "Couldn’t load more folders");
    }
  }

  async function move() {
    setMoving(true);
    setError(null);
    try {
      await onMove(trail.filter((c) => c.id != null && c !== SHARED));
    } catch (e) {
      setError(e instanceof ApiError ? e.message : "Couldn’t move");
      setMoving(false);
    }
  }

  const listed: FileNode[] | null = here === SHARED ? sharedFolders : folders;
  const offerShared = here === HOME && sharedFolders.length > 0;
  return (
    <Dialog open onOpenChange={(o) => { if (!o && !moving) onClose(); }}>
      <DialogContent className="grid-cols-[minmax(0,1fr)] sm:max-w-md">
        <DialogHeader>
          <DialogTitle className="pr-6 leading-snug [overflow-wrap:anywhere]">Move {itemsLabel(items)}</DialogTitle>
          <DialogDescription>Open the folder to move {items.length === 1 ? "it" : "them"} to.</DialogDescription>
        </DialogHeader>

        <nav aria-label="Move to" className="flex flex-wrap items-center gap-1 text-sm [overflow-wrap:anywhere]">
          {trail.map((c, i) => (
            <span key={`${c.id}`} className="flex items-center gap-1">
              {i > 0 && <ChevronRight className="h-4 w-4 shrink-0 text-muted-foreground" />}
              <button
                type="button"
                aria-current={i === trail.length - 1 ? "location" : undefined}
                onClick={() => setTrail(trail.slice(0, i + 1))}
                className={i === trail.length - 1 ? "text-left font-medium" : "text-left text-muted-foreground hover:text-foreground"}
              >
                {c.name}
              </button>
            </span>
          ))}
        </nav>

        <div className="h-64 overflow-y-auto rounded-md border p-1">
          {listed === null ? (
            <div className="space-y-1 p-1">
              {Array.from({ length: 4 }).map((_, i) => <Skeleton key={i} className="h-9 w-full" />)}
            </div>
          ) : (
            <>
              {listed.length === 0 && !offerShared && (
                <p className="px-3 py-10 text-center text-sm text-muted-foreground">No folders in here.</p>
              )}
              {listed.map((f) => (
                <FolderRow
                  key={f.id}
                  icon={<Folder className="h-4 w-4 shrink-0 text-muted-foreground" />}
                  name={f.name}
                  note={f.owner && f.owner !== user?.email ? f.owner : undefined}
                  disabled={items.some((m) => m.id === f.id)}
                  onOpen={() => setTrail([...trail, toCrumb(f)])}
                />
              ))}
              {offerShared && (
                <FolderRow
                  icon={<Users className="h-4 w-4 shrink-0 text-muted-foreground" />}
                  name={SHARED.name}
                  onOpen={() => setTrail([...trail, SHARED])}
                />
              )}
              {more && <Button variant="ghost" size="sm" className="w-full" onClick={loadMore}>Load more</Button>}
            </>
          )}
        </div>

        <div className="min-h-10 text-sm" role="status">
          {error ?? refused ? <p className="text-destructive">{error ?? refused}</p>
            : alreadyHere ? <p className="text-muted-foreground">{items.length === 1 ? "It’s" : "They’re"} in this folder now.</p>
            : here.access === "view" ? <p className="text-muted-foreground">This folder is shared with you to view only.</p>
            : effects?.map((e) => <p key={e}>{e}</p>)}
        </div>

        <DialogFooter className="gap-2 sm:gap-0">
          <Button variant="outline" onClick={onClose} disabled={moving}>Cancel</Button>
          <Button onClick={move} disabled={!allowed || moving || effects === null || refused !== null}>
            {moving && <Loader2 className="h-4 w-4 animate-spin" />}
            Move here
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function FolderRow({ icon, name, note, disabled, onOpen }: {
  icon: React.ReactNode; name: string; note?: string; disabled?: boolean; onOpen: () => void;
}) {
  return (
    <button
      type="button"
      disabled={disabled}
      onClick={onOpen}
      className="flex min-h-10 w-full items-center gap-2.5 rounded px-2 py-1.5 text-left text-sm hover:bg-accent focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring disabled:pointer-events-none disabled:opacity-50 sm:min-h-9"
    >
      {icon}
      <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">{name}</span>
      {note && <span className="max-w-[45%] truncate text-xs text-muted-foreground">{note}</span>}
      <ChevronRight className="h-4 w-4 shrink-0 text-muted-foreground" />
    </button>
  );
}
