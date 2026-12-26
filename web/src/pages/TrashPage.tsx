import { useEffect, useRef, useState } from "react";
import { useLocation } from "react-router";
import { ArchiveRestore, Loader2, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { api, ApiError, type TrashItem } from "@/lib/api";
import { useAuth } from "@/lib/auth";
import { fileIcon } from "@/lib/fileIcon";
import { useFilesChanged } from "@/lib/filesChanged";
import { formatAgo, formatUntil } from "@/lib/providers";
import { cn, formatBytes } from "@/lib/utils";
import { count } from "@/components/StorageBreakdown";
import { useConfirm } from "@/components/ConfirmDialog";
import { Button } from "@/components/ui/button";
import { Segmented } from "@/components/ui/segmented";
import { Skeleton } from "@/components/ui/skeleton";
import {
  Table, TableBody, TableCell, TableHead, TableHeader, TableRow,
} from "@/components/ui/table";

const PAGE_SIZE = 500;
const SOON = 3 * 86_400_000;
// Past its date by this much, its storage provider wouldn’t delete it.
const OVERDUE = 2 * 3_600_000;

type Whose = "mine" | "all";

/** TrashPage is the recycle bin: what was deleted, to restore or delete for good. */
export function TrashPage() {
  const { can, user } = useAuth();
  const confirm = useConfirm();
  const seesAll = can("files.all");
  const [whose, setWhose] = useState<Whose>(useLocation().state === "all" && seesAll ? "all" : "mine");
  const [list, setList] = useState<{ whose: Whose; items: TrashItem[]; more: boolean } | null>(null);
  const [days, setDays] = useState<number | null>(null);
  const [error, setError] = useState<string | null>(null);
  // What's being restored or deleted for good.
  const [busy, setBusy] = useState<number | "all" | null>(null);
  const lastLoad = useRef(0);
  // Restoring and deleting reload when they're done, which may be in the other view.
  const current = useRef(whose);

  async function load(kept: TrashItem[] = [], limit = PAGE_SIZE) {
    const run = ++lastLoad.current;
    const whose = current.current;
    try {
      const page = await api.trash(whose === "all", { limit, offset: kept.length });
      if (run !== lastLoad.current) return;
      setList({ whose, items: [...kept, ...page], more: page.length === limit });
      setError(null);
    } catch (e) {
      if (run === lastLoad.current) setError(e instanceof ApiError ? e.message : "Couldn’t load the recycle bin.");
    }
  }
  /** Re-reads as many as are shown. */
  const reload = () => load([], Math.max(PAGE_SIZE, Math.min(5000, items.length)));

  useEffect(() => {
    current.current = whose;
    void load();
  }, [whose]);
  useFilesChanged(() => void reload());
  useEffect(() => {
    api.getSettings().then((s) => setDays(s.trash_retention_days)).catch(() => {});
  }, []);

  const shown = list?.whose === whose ? list : null;
  const items = shown?.items ?? [];
  // Emptying leaves what they deleted in other people's folders.
  const theirs = items.filter((i) => whose === "all" || i.owner === user?.email);
  const home = (i: TrashItem) => (i.owner === user?.email ? "Home" : `${i.owner}’s files`);

  async function restore(item: TrashItem) {
    setBusy(item.id);
    try {
      const at = await api.restore(item.id);
      toast.success(`Restored “${item.name}” to ${at.folder ?? home(item)}`, {
        description: at.name !== item.name ? `It’s called “${at.name}” now, because that name was taken.` : undefined,
      });
    } catch (e) {
      toast.error(`Couldn’t restore ${item.name}`, { description: e instanceof ApiError ? e.message : undefined });
    }
    await reload();
    setBusy(null);
  }

  /** Asks, then deletes one item or everything for good. */
  async function purge(item: TrashItem | null) {
    const files = item ? item.files : theirs.reduce((n, i) => n + i.files, 0);
    const bytes = item ? item.size_bytes : theirs.reduce((n, i) => n + i.size_bytes, 0);
    const size = files > 0 ? ` (${count(files, "file", "files")}, ${formatBytes(bytes)})` : "";
    const ok = await confirm({
      title: item ? `Delete “${item.name}” for good?` : whose === "all" ? "Empty everyone’s recycle bin?" : "Empty your recycle bin?",
      description: `${item ? "This" : shown?.more ? "Everything in it" : `${count(theirs.length, "item", "items")}${size}`} will also be deleted from the storage provider. This can’t be undone.`,
      confirmLabel: item ? "Delete for good" : "Empty it",
      destructive: true,
    });
    if (!ok) return;
    setBusy(item ? item.id : "all");
    // Every file is deleted from its provider, which can take a while.
    const id = toast.loading(item ? `Deleting ${item.name}…` : "Emptying the recycle bin…");
    try {
      await (item ? api.purge(item.id) : api.emptyTrash(whose === "all"));
      toast.success(item ? `Deleted ${item.name} for good` : "The recycle bin is empty", { id });
    } catch (e) {
      toast.error(item ? `Couldn’t delete ${item.name}` : "Couldn’t delete everything", { id, description: e instanceof ApiError ? e.message : undefined });
    }
    await reload();
    setBusy(null);
  }

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          <h1 className="text-2xl font-semibold tracking-tight">Recycle bin</h1>
          <p className="min-h-5 text-sm text-muted-foreground">
            {days === null ? ""
              : days === 0 ? "The recycle bin is off, so deleting is permanent now. What’s still here can be restored until its date."
              : `What you delete can be restored for ${count(days, "day", "days")}. After that it’s deleted for good.`}
          </p>
        </div>
        {theirs.length > 0 && (
          <Button variant="outline" size="sm" disabled={busy !== null} onClick={() => purge(null)}>
            <Trash2 className="h-4 w-4" />
            Empty recycle bin
          </Button>
        )}
      </div>

      {seesAll && (
        <Segmented
          label="Whose deleted files"
          value={whose}
          onChange={setWhose}
          options={[{ value: "mine", label: "Mine" }, { value: "all", label: "Everyone’s" }]}
        />
      )}

      {error && <p role="alert" className="text-sm text-destructive">{error}</p>}

      {!shown ? !error && (
        <div className="space-y-2 rounded-lg border p-3">
          {Array.from({ length: 4 }).map((_, i) => <Skeleton key={i} className="h-10 w-full" />)}
        </div>
      ) : items.length === 0 ? (
        <div className="flex flex-col items-center gap-3 rounded-lg border border-dashed px-4 py-16 text-center">
          <div className="flex h-12 w-12 items-center justify-center rounded-full bg-muted">
            <Trash2 className="h-6 w-6 text-muted-foreground" />
          </div>
          <div>
            <p className="text-sm font-medium">The recycle bin is empty</p>
            <p className="text-sm text-muted-foreground">
              {days === 0 ? "Deleted files don’t come here while it’s off." : "Files and folders you delete show up here."}
            </p>
          </div>
        </div>
      ) : (
        <div className="rounded-lg border">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>Name</TableHead>
                <TableHead className="hidden w-24 lg:table-cell">Size</TableHead>
                <TableHead className="hidden w-48 md:table-cell">Deleted</TableHead>
                <TableHead className="hidden w-36 sm:table-cell">Deleted for good</TableHead>
                <TableHead className="w-24 sm:w-40" />
              </TableRow>
            </TableHeader>
            <TableBody>
              {items.map((item) => {
                const { Icon, tint } = fileIcon(item);
                const by = item.deleted_by && (item.deleted_by === user?.email ? "you" : item.deleted_by);
                const until = (
                  <span
                    title={new Date(item.expires_at).toLocaleString()}
                    className={cn(Date.parse(item.expires_at) - Date.now() < SOON && "text-destructive")}
                  >
                    {Date.now() - Date.parse(item.expires_at) > OVERDUE ? "overdue, tried every hour" : formatUntil(item.expires_at)}
                  </span>
                );
                return (
                  <TableRow key={item.id}>
                    <TableCell>
                      <div className="flex items-start gap-2.5">
                        <Icon className={cn("mt-0.5 h-4 w-4 shrink-0", tint)} />
                        <div className="min-w-0 [overflow-wrap:anywhere]">
                          <p className="font-medium">{item.name}</p>
                          <p className="text-xs text-muted-foreground">
                            Goes back to {item.folder ?? home(item)}
                            {item.is_dir && ` · ${count(item.files, "file", "files")}`}
                            {item.folder && item.owner && item.owner !== user?.email && ` · belongs to ${item.owner}`}
                          </p>
                          <p className="text-xs text-muted-foreground sm:hidden">Deleted for good {until}</p>
                        </div>
                      </div>
                    </TableCell>
                    <TableCell className="hidden whitespace-nowrap tabular-nums text-muted-foreground lg:table-cell">{formatBytes(item.size_bytes)}</TableCell>
                    <TableCell className="hidden text-muted-foreground [overflow-wrap:anywhere] md:table-cell">
                      <span title={new Date(item.deleted_at).toLocaleString()}>{formatAgo(item.deleted_at)}</span>
                      {by && ` by ${by}`}
                    </TableCell>
                    <TableCell className="hidden text-muted-foreground sm:table-cell">{until}</TableCell>
                    <TableCell>
                      <div className="flex items-center justify-end gap-1">
                        <Button
                          variant="outline" size="sm" className="h-10 w-10 px-0 sm:h-8 sm:w-auto sm:px-3"
                          aria-label={`Restore ${item.name}`} disabled={busy !== null} onClick={() => restore(item)}
                        >
                          {busy === item.id ? <Loader2 className="h-4 w-4 animate-spin" /> : <ArchiveRestore className="h-4 w-4" />}
                          <span className="hidden sm:inline">Restore</span>
                        </Button>
                        {item.can_purge && (
                          <Button
                            variant="ghost" size="icon" className="h-10 w-10 text-muted-foreground hover:text-destructive sm:h-8 sm:w-8"
                            title="Delete for good" aria-label={`Delete ${item.name} for good`} disabled={busy !== null} onClick={() => purge(item)}
                          >
                            <Trash2 className="h-4 w-4" />
                          </Button>
                        )}
                      </div>
                    </TableCell>
                  </TableRow>
                );
              })}
            </TableBody>
          </Table>
        </div>
      )}

      {shown?.more && (
        <div className="flex justify-center">
          <Button variant="outline" size="sm" disabled={busy !== null} onClick={() => load(items)}>Load more</Button>
        </div>
      )}
    </div>
  );
}
