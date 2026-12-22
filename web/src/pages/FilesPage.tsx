import { useCallback, useEffect, useRef, useState } from "react";
import {
  Upload, FolderPlus, MoreVertical, Download, Pencil, Trash2, ChevronRight,
  Loader2, Search, LayoutGrid, List, FolderOpen, X, Link2, Eye, Cloud,
} from "lucide-react";
import { toast } from "sonner";
import { api, ApiError, isDiscovered, isDownloadable, type Account, type FileNode } from "@/lib/api";
import { formatAgo, providerTitle } from "@/lib/providers";
import { useAuth } from "@/lib/auth";
import { useConfirm } from "@/components/ConfirmDialog";
import { usePrompt } from "@/components/PromptDialog";
import { ShareDialog } from "@/components/ShareDialog";
import { PreviewDialog } from "@/components/PreviewDialog";
import { fileIcon } from "@/lib/fileIcon";
import { formatBytes, cn } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Progress } from "@/components/ui/progress";
import { Card, CardContent } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import {
  Table, TableBody, TableCell, TableHead, TableHeader, TableRow,
} from "@/components/ui/table";
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem,
  DropdownMenuSeparator, DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";

interface Crumb {
  id: number | null;
  name: string;
  /** Inside content indexed from a provider (read-only in UniDisk). */
  discovered?: boolean;
  accountId?: number;
  /** When the indexed account was last scanned. */
  syncedAt?: string;
}
interface UploadState {
  name: string;
  loaded: number;
  total: number;
  bps: number;
}
type ViewMode = "list" | "grid";

// Folders are fetched in pages so an indexed provider folder with tens of
// thousands of entries doesn't arrive as one huge response.
const PAGE_SIZE = 500;

export function FilesPage() {
  const { can } = useAuth();
  const confirm = useConfirm();
  const prompt = usePrompt();
  const [path, setPath] = useState<Crumb[]>([{ id: null, name: "Home" }]);
  const [items, setItems] = useState<FileNode[]>([]);
  const [hasMore, setHasMore] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);
  const [accounts, setAccounts] = useState<Record<number, Account>>({});
  // The folder whose contents `items` holds. A refresh of the same folder
  // (after an upload, rename, delete) keeps its rows on screen instead of
  // flashing a skeleton and replaying every row's entrance; only a new
  // folder shows the skeleton.
  const [loadedFolder, setLoadedFolder] = useState<number | null | undefined>(undefined);
  const loadedRef = useRef<number | null | undefined>(undefined);
  const shownCount = useRef(0);
  const [error, setError] = useState<string | null>(null);
  const [uploads, setUploads] = useState<UploadState[]>([]);
  const [downloading, setDownloading] = useState<Record<number, string>>({});
  const [view, setView] = useState<ViewMode>(
    () => (localStorage.getItem("unidisk_view") as ViewMode) || "list"
  );
  const [query, setQuery] = useState("");
  const [results, setResults] = useState<FileNode[] | null>(null);
  const [dragging, setDragging] = useState(false);
  const [shareFile, setShareFile] = useState<FileNode | null>(null);
  const [previewFile, setPreviewFile] = useState<FileNode | null>(null);
  const fileInput = useRef<HTMLInputElement>(null);
  const dragDepth = useRef(0);

  const current = path[path.length - 1];
  // The folder on screen, for discarding responses that arrive after the
  // user has moved on.
  const shownFolder = useRef(current.id);
  shownFolder.current = current.id;

  const load = useCallback(() => {
    setError(null);
    const folder = current.id;
    // A refresh re-reads as many rows as are shown, so rows added with
    // "Load more" don't silently disappear.
    const limit = loadedRef.current === folder ? Math.max(PAGE_SIZE, shownCount.current) : PAGE_SIZE;
    api
      .files(folder, { limit, offset: 0 })
      .then((page) => {
        if (shownFolder.current !== folder) return;
        setItems(page);
        loadedRef.current = folder;
        setLoadedFolder(folder);
        setHasMore(page.length === limit);
      })
      .catch((e) => {
        if (shownFolder.current !== folder) return;
        setError(e instanceof ApiError ? e.message : String(e));
        // A failed refresh keeps what's shown; a failed open must not show
        // the previous folder's rows under this one's name.
        if (loadedRef.current !== folder) {
          setItems([]);
          setHasMore(false);
        }
        loadedRef.current = folder;
        setLoadedFolder(folder);
      });
  }, [current.id]);

  useEffect(load, [load]);

  async function loadMore() {
    const folder = current.id;
    setLoadingMore(true);
    try {
      const page = await api.files(folder, { limit: PAGE_SIZE, offset: items.length });
      if (shownFolder.current !== folder) return;
      // A scan can add or rename entries between pages, shifting offsets;
      // never show the same entry twice.
      setItems((prev) => {
        const seen = new Set(prev.map((f) => f.id));
        return [...prev, ...page.filter((f) => !seen.has(f.id))];
      });
      setHasMore(page.length === PAGE_SIZE);
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : "Could not load more files");
    } finally {
      setLoadingMore(false);
    }
  }

  // Accounts, to say which provider an indexed item lives in.
  useEffect(() => {
    api
      .accounts()
      .then((list) => setAccounts(Object.fromEntries(list.map((a) => [a.id, a]))))
      .catch(() => setAccounts({}));
  }, []);

  // Debounced search across the whole pool.
  useEffect(() => {
    const q = query.trim();
    if (!q) {
      setResults(null);
      return;
    }
    const t = setTimeout(() => {
      api.searchFiles(q).then(setResults).catch(() => setResults([]));
    }, 250);
    return () => clearTimeout(t);
  }, [query]);

  function setViewMode(v: ViewMode) {
    setView(v);
    localStorage.setItem("unidisk_view", v);
  }

  function openFolder(node: FileNode) {
    const discovered = isDiscovered(node);
    setPath([
      ...path,
      {
        id: node.id,
        name: node.name,
        discovered,
        accountId: discovered ? node.account_id : undefined,
        syncedAt: discovered ? (node.last_synced_at ?? current.syncedAt) : undefined,
      },
    ]);
  }
  function goTo(index: number) {
    setPath(path.slice(0, index + 1));
  }

  async function uploadFiles(files: File[]) {
    setError(null);
    try {
      for (const f of files) {
        setUploads((u) => [...u, { name: f.name, loaded: 0, total: f.size, bps: 0 }]);
        await api.upload(f, current.id, ({ loaded, total, bps }) => {
          setUploads((u) => u.map((it) => (it.name === f.name ? { ...it, loaded, total, bps } : it)));
        });
        setUploads((u) => u.filter((it) => it.name !== f.name));
        toast.success(`Uploaded ${f.name}`);
      }
      load();
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Upload failed");
      setUploads([]);
    }
  }

  async function onPick(e: React.ChangeEvent<HTMLInputElement>) {
    const files = e.target.files;
    if (files && files.length) await uploadFiles(Array.from(files));
    if (fileInput.current) fileInput.current.value = "";
  }

  // Drag-and-drop handlers (depth counter avoids flicker over child elements).
  function onDragEnter(e: React.DragEvent) {
    if (!canAddHere) return;
    e.preventDefault();
    dragDepth.current += 1;
    if (e.dataTransfer.types.includes("Files")) setDragging(true);
  }
  function onDragLeave(e: React.DragEvent) {
    e.preventDefault();
    dragDepth.current -= 1;
    if (dragDepth.current <= 0) setDragging(false);
  }
  function onDrop(e: React.DragEvent) {
    e.preventDefault();
    dragDepth.current = 0;
    setDragging(false);
    if (!canAddHere) return;
    const files = Array.from(e.dataTransfer.files);
    if (files.length) uploadFiles(files);
  }

  async function download(node: FileNode) {
    setDownloading((d) => ({ ...d, [node.id]: "Preparing…" }));
    try {
      await api.download(node.id, node.name, ({ loaded, total }) => {
        const label = total > 0 ? `${Math.round((loaded / total) * 100)}%` : formatBytes(loaded);
        setDownloading((d) => ({ ...d, [node.id]: label }));
      });
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : "Download failed");
    } finally {
      setDownloading((d) => {
        const next = { ...d };
        delete next[node.id];
        return next;
      });
    }
  }

  async function newFolder() {
    const name = await prompt({
      title: "New folder",
      label: "Folder name",
      placeholder: "e.g. Documents",
      confirmLabel: "Create",
    });
    if (!name) return;
    try {
      await api.createFolder(name, current.id);
      toast.success("Folder created");
      load();
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Could not create folder");
    }
  }

  async function rename(node: FileNode) {
    const name = await prompt({
      title: `Rename ${node.is_dir ? "folder" : "file"}`,
      label: "New name",
      defaultValue: node.name,
      confirmLabel: "Rename",
    });
    if (!name || name === node.name) return;
    try {
      await api.renameFile(node.id, name);
      toast.success("Renamed");
      load();
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : "Rename failed");
    }
  }

  async function remove(node: FileNode) {
    const ok = await confirm({
      title: `Delete "${node.name}"?`,
      description: node.is_dir
        ? "This deletes the folder and everything inside it."
        : "This removes the file from its provider.",
      confirmLabel: "Delete",
      destructive: true,
    });
    if (!ok) return;
    try {
      await api.deleteFile(node.id);
      toast.success("Deleted");
      load();
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : "Delete failed");
    }
  }

  const canUpload = can("files.upload");
  const canDownload = can("files.download");
  const canDelete = can("files.delete");
  // Indexed provider content mirrors the provider and can't be changed here.
  const readOnly = !!current.discovered;
  const canAddHere = canUpload && !readOnly;
  const sourceAccount = current.accountId != null ? accounts[current.accountId] : undefined;
  const uploading = uploads.length > 0;
  const searching = results !== null;
  const shown = searching ? results! : items;
  shownCount.current = items.length;
  const today = new Date().toDateString();

  const rowActions = (node: FileNode) => {
    const dl = downloading[node.id];
    const discovered = isDiscovered(node);
    const fetchable = canDownload && isDownloadable(node);
    const mutable = !discovered;
    if (!dl && !fetchable && !(mutable && (canUpload || canDelete))) {
      return null; // nothing this user can do with it
    }
    if (dl) {
      return (
        <div className="flex items-center justify-end gap-1.5 text-xs text-muted-foreground">
          <Loader2 className="h-3.5 w-3.5 animate-spin" />
          {dl}
        </div>
      );
    }
    return (
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button variant="ghost" size="icon" className="h-10 w-10 sm:h-7 sm:w-7" aria-label={`Actions for ${node.name}`}>
            <MoreVertical className="h-4 w-4" />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end">
          {fetchable && (
            <DropdownMenuItem onSelect={() => setPreviewFile(node)}>
              <Eye className="h-4 w-4" />
              View
            </DropdownMenuItem>
          )}
          {fetchable && (
            <DropdownMenuItem onSelect={() => download(node)}>
              <Download className="h-4 w-4" />
              Download
            </DropdownMenuItem>
          )}
          {fetchable && (
            <DropdownMenuItem onSelect={() => setShareFile(node)}>
              <Link2 className="h-4 w-4" />
              Share link
            </DropdownMenuItem>
          )}
          {mutable && canUpload && (
            <DropdownMenuItem onSelect={() => rename(node)}>
              <Pencil className="h-4 w-4" />
              Rename
            </DropdownMenuItem>
          )}
          {mutable && canDelete && (
            <>
              {fetchable && <DropdownMenuSeparator />}
              <DropdownMenuItem
                className="text-destructive focus:text-destructive"
                onSelect={() => remove(node)}
              >
                <Trash2 className="h-4 w-4" />
                Delete
              </DropdownMenuItem>
            </>
          )}
        </DropdownMenuContent>
      </DropdownMenu>
    );
  };

  return (
    <div
      className="relative space-y-5"
      onDragEnter={onDragEnter}
      onDragOver={(e) => canAddHere && e.preventDefault()}
      onDragLeave={onDragLeave}
      onDrop={onDrop}
    >
      {/* Drop overlay */}
      {dragging && (
        <div className="pointer-events-none absolute inset-0 z-20 flex items-center justify-center rounded-xl border-2 border-dashed border-brand/70 bg-background/80 backdrop-blur-sm animate-in fade-in-0 zoom-in-[0.99] duration-150">
          <div className="flex flex-col items-center gap-2">
            <Upload className="h-8 w-8 text-brand" />
            <p className="text-sm font-medium">Drop files to upload</p>
          </div>
        </div>
      )}

      {/* Toolbar */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex min-w-0 flex-wrap items-center gap-1 text-sm [overflow-wrap:anywhere]">
          {searching ? (
            <span className="text-muted-foreground">
              Search results for “{query.trim()}”
            </span>
          ) : (
            path.map((c, i) => (
              <span key={i} className="flex items-center gap-1">
                {i > 0 && <ChevronRight className="h-4 w-4 text-muted-foreground" />}
                <button
                  onClick={() => goTo(i)}
                  className={
                    i === path.length - 1
                      ? "font-medium"
                      : "text-muted-foreground hover:text-foreground"
                  }
                >
                  {c.name}
                </button>
              </span>
            ))
          )}
        </div>

        <div className="flex w-full flex-wrap items-center gap-2 sm:w-auto">
          <div className="relative w-full sm:w-auto">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground" />
            <Input
              placeholder="Search files…"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              className="h-9 w-full pl-8 pr-8 sm:w-44"
            />
            {query && (
              <button
                onClick={() => setQuery("")}
                aria-label="Clear search"
                className="absolute right-1 top-1/2 -translate-y-1/2 rounded p-1.5 text-muted-foreground hover:text-foreground"
              >
                <X className="h-3.5 w-3.5" />
              </button>
            )}
          </div>

          <div className="flex rounded-md border">
            <Button
              variant={view === "list" ? "secondary" : "ghost"}
              size="icon" className="h-9 w-9 rounded-r-none"
              onClick={() => setViewMode("list")}
            >
              <List className="h-4 w-4" />
            </Button>
            <Button
              variant={view === "grid" ? "secondary" : "ghost"}
              size="icon" className="h-9 w-9 rounded-l-none"
              onClick={() => setViewMode("grid")}
            >
              <LayoutGrid className="h-4 w-4" />
            </Button>
          </div>

          {canAddHere && !searching && (
            <>
              <Button variant="outline" size="sm" onClick={newFolder} aria-label="New folder">
                <FolderPlus className="h-4 w-4" />
                <span className="hidden sm:inline">New folder</span>
              </Button>
              <Button size="sm" disabled={uploading} onClick={() => fileInput.current?.click()}>
                <Upload className="h-4 w-4" />
                {uploading ? "Uploading…" : "Upload"}
              </Button>
              <input ref={fileInput} type="file" multiple className="hidden" onChange={onPick} />
            </>
          )}
        </div>
      </div>

      {readOnly && !searching && (
        <p className="flex items-center gap-1.5 text-xs text-muted-foreground">
          <Cloud className="h-3.5 w-3.5" />
          Indexed from {providerTitle(sourceAccount?.provider)}
          {sourceAccount ? ` (${sourceAccount.display_name})` : ""} · read-only in UniDisk
          {current.syncedAt ? ` · last scanned ${formatAgo(current.syncedAt)}` : ""}
        </p>
      )}

      {error && <p className="text-sm text-destructive">{error}</p>}

      {/* Active uploads */}
      {uploads.map((u) => {
        const pct = u.total > 0 ? (u.loaded / u.total) * 100 : 0;
        // Nothing reported yet (an empty file never reports any).
        const waiting = u.loaded === 0;
        return (
          <Card key={u.name} className="animate-row-in">
            <CardContent className="space-y-2 p-4">
              <div className="flex items-center justify-between text-sm">
                <span className="truncate font-medium">{u.name}</span>
                <span className="shrink-0 tabular-nums text-muted-foreground">
                  {waiting
                    ? u.total > 0 ? "Starting…" : "Uploading…"
                    : `${Math.round(pct)}% · ${formatBytes(u.bps)}/s`}
                </span>
              </div>
              <Progress
                value={pct}
                indeterminate={waiting}
                indicatorClassName="bg-brand"
                aria-label={`Uploading ${u.name}`}
              />
              <p className="text-xs tabular-nums text-muted-foreground">
                {formatBytes(u.loaded)} of {formatBytes(u.total)}
              </p>
            </CardContent>
          </Card>
        );
      })}

      {/* Content */}
      {loadedFolder !== current.id && !searching ? (
        <LoadingState view={view} />
      ) : shown.length === 0 ? (
        // After a failed load the error says what happened; "empty" would be wrong.
        error && !searching ? null : (
          <EmptyState searching={searching} readOnly={readOnly} canUpload={canAddHere && !searching} onUpload={() => fileInput.current?.click()} />
        )
      ) : view === "grid" ? (
        <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-4">
          {shown.map((node, i) => {
            const { Icon, tint } = fileIcon(node);
            return (
              <div
                key={node.id}
                className="animate-row-in group relative flex flex-col items-center gap-2 rounded-lg border p-4 text-center transition-colors duration-150 hover:border-foreground/20 hover:bg-accent/40"
                style={rowDelay(i)}
              >
                <button
                  className="flex flex-col items-center gap-2"
                  onClick={() => (node.is_dir ? openFolder(node) : canDownload && isDownloadable(node) && setPreviewFile(node))}
                >
                  <Icon className={cn("h-10 w-10 transition-transform duration-200 ease-out motion-safe:group-hover:-translate-y-0.5", tint)} />
                  <span className="line-clamp-2 break-all text-sm font-medium">{node.name}</span>
                  <span className="text-xs text-muted-foreground">
                    {node.is_dir ? "Folder" : !isDownloadable(node) && node.size_bytes === 0 ? "—" : formatBytes(node.size_bytes)}
                  </span>
                  <ItemNote node={node} insideIndex={readOnly && !searching} accounts={accounts} />
                </button>
                <div className="absolute right-1 top-1 opacity-0 transition-opacity duration-150 focus-within:opacity-100 group-hover:opacity-100 has-[[data-state=open]]:opacity-100">
                  {rowActions(node)}
                </div>
              </div>
            );
          })}
        </div>
      ) : (
        <div className="rounded-lg border">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>Name</TableHead>
                <TableHead className="w-32">Size</TableHead>
                <TableHead className="hidden w-44 sm:table-cell">Modified</TableHead>
                <TableHead className="w-12" />
              </TableRow>
            </TableHeader>
            <TableBody>
              {shown.map((node, i) => {
                const { Icon, tint } = fileIcon(node);
                return (
                  <TableRow key={node.id} className="animate-row-in" style={rowDelay(i)}>
                    <TableCell>
                      <button
                        className="flex items-center gap-2.5 text-left font-medium hover:underline"
                        onClick={() => (node.is_dir ? openFolder(node) : canDownload && isDownloadable(node) && setPreviewFile(node))}
                      >
                        <Icon className={cn("h-4 w-4 shrink-0", tint)} />
                        <span className="[overflow-wrap:anywhere]">
                          {node.name}
                          <ItemNote node={node} insideIndex={readOnly && !searching} accounts={accounts} block />
                          {/* The Modified column is hidden on phones. */}
                          <span className="block text-xs font-normal text-muted-foreground sm:hidden">
                            <Modified iso={node.provider_modified_at ?? node.updated_at} today={today} />
                          </span>
                        </span>
                      </button>
                    </TableCell>
                    <TableCell className="tabular-nums text-muted-foreground">
                      {node.is_dir || (!isDownloadable(node) && node.size_bytes === 0) ? "—" : formatBytes(node.size_bytes)}
                    </TableCell>
                    <TableCell className="hidden tabular-nums text-muted-foreground sm:table-cell">
                      <Modified iso={node.provider_modified_at ?? node.updated_at} today={today} />
                    </TableCell>
                    <TableCell>{rowActions(node)}</TableCell>
                  </TableRow>
                );
              })}
            </TableBody>
          </Table>
        </div>
      )}

      {hasMore && !searching && loadedFolder === current.id && (
        <div className="flex justify-center">
          <Button variant="outline" size="sm" onClick={loadMore} disabled={loadingMore}>
            {loadingMore && <Loader2 className="h-4 w-4 animate-spin" />}
            Load more
          </Button>
        </div>
      )}

      <ShareDialog
        file={shareFile}
        open={shareFile !== null}
        onOpenChange={(o) => { if (!o) setShareFile(null); }}
      />
      <PreviewDialog
        file={previewFile}
        open={previewFile !== null}
        onOpenChange={(o) => { if (!o) setPreviewFile(null); }}
      />
    </div>
  );
}

// Stagger rows a little, top first; capped so long folders don't wait.
function rowDelay(i: number): React.CSSProperties {
  return { animationDelay: `${Math.min(i * 18, 160)}ms` };
}

// Dates follow the browser's locale, including the word for "today".
const dateFmt = new Intl.DateTimeFormat(undefined, { dateStyle: "medium" });
const timeFmt = new Intl.DateTimeFormat(undefined, { timeStyle: "short" });
const fullFmt = new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" });
const todayWord = (() => {
  const w = new Intl.RelativeTimeFormat(undefined, { numeric: "auto" }).format(0, "day");
  return w.charAt(0).toLocaleUpperCase() + w.slice(1);
})();

/**
 * Modified shows a time for today's changes and a date otherwise, with the
 * full date and time on hover. `today` is computed once per render, not
 * once per row.
 */
function Modified({ iso, today }: { iso: string; today: string }) {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return <>—</>;
  const label = d.toDateString() === today ? `${todayWord}, ${timeFmt.format(d)}` : dateFmt.format(d);
  return (
    <time dateTime={d.toISOString()} title={fullFmt.format(d)}>
      {label}
    </time>
  );
}

function LoadingState({ view }: { view: ViewMode }) {
  if (view === "grid") {
    return (
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-4">
        {Array.from({ length: 8 }).map((_, i) => (
          <Skeleton key={i} className="h-28 w-full" />
        ))}
      </div>
    );
  }
  return (
    <div className="space-y-2 rounded-lg border p-3">
      {Array.from({ length: 6 }).map((_, i) => (
        <Skeleton key={i} className="h-9 w-full" />
      ))}
    </div>
  );
}

/**
 * ItemNote is the quiet second line under an item's name: which provider an
 * indexed item comes from (when that isn't already clear from the folder
 * being browsed), and whether it has no downloadable content.
 */
function ItemNote({
  node, insideIndex, accounts, block,
}: { node: FileNode; insideIndex: boolean; accounts: Record<number, Account>; block?: boolean }) {
  const notes: string[] = [];
  if (isDiscovered(node) && !insideIndex) {
    // Until accounts have loaded, say only that it's indexed.
    const acct = node.account_id != null ? accounts[node.account_id] : undefined;
    if (node.parent_id == null && node.is_dir) {
      notes.push(acct ? `${providerTitle(acct.provider)} · indexed` : "indexed");
    } else {
      notes.push(acct ? `in ${providerTitle(acct.provider)}` : "indexed");
    }
  }
  if (!node.is_dir && !isDownloadable(node)) notes.push("no downloadable content");
  if (notes.length === 0) return null;
  return (
    <span className={cn("text-xs font-normal text-muted-foreground", block && "block")}>
      {notes.join(" · ")}
    </span>
  );
}

function EmptyState({
  searching, readOnly, canUpload, onUpload,
}: { searching: boolean; readOnly: boolean; canUpload: boolean; onUpload: () => void }) {
  return (
    <div className="flex flex-col items-center gap-3 rounded-lg border border-dashed py-16 text-center">
      <div className="flex h-12 w-12 items-center justify-center rounded-full bg-muted">
        {searching ? <Search className="h-6 w-6 text-muted-foreground" /> : <FolderOpen className="h-6 w-6 text-muted-foreground" />}
      </div>
      <div>
        <p className="text-sm font-medium">{searching ? "No matching files" : "This folder is empty"}</p>
        <p className="text-sm text-muted-foreground">
          {searching
            ? "Try a different search term."
            : readOnly
              ? "This folder is empty in the provider too."
              : canUpload
                ? "Drag files here or use the upload button."
                : "Nothing here yet."}
        </p>
      </div>
      {canUpload && !searching && (
        <Button size="sm" variant="outline" onClick={onUpload}>
          <Upload className="h-4 w-4" />
          Upload files
        </Button>
      )}
    </div>
  );
}
