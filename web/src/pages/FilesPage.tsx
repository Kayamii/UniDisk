import { useCallback, useEffect, useRef, useState } from "react";
import { Link, useLocation, useNavigate } from "react-router";
import {
  Upload, FolderPlus, FolderDown, MoreVertical, Download, Pencil, Trash2, ChevronRight,
  Loader2, Search, LayoutGrid, List, FolderOpen, X, Link2, Eye, Cloud, Share2, Users, Lock, SlidersHorizontal, FolderInput, ArrowDown, ArrowUp, Clock, Star, History, Inbox, Shrink,
} from "lucide-react";
import { toast } from "sonner";
import {
  api, ApiError, isDiscovered, isDownloadable,
  type AccountRef, type FileAccess, type FileNode, type NameConflict, type Page, type RecentItem, type SharedItem, type UploadChoice, type Visibility,
} from "@/lib/api";
import { formatAgo, providerTitle } from "@/lib/providers";
import { useAuth } from "@/lib/auth";
import { useFavorites } from "@/lib/favorites";
import { filesChanged, useFilesChanged } from "@/lib/filesChanged";
import { useUploads } from "@/lib/uploads";
import {
  COLUMN_SORTS, hasFilters, isAscending, listingParams, NO_FILTERS, savedSort,
  type FolderSort, type SearchFilters,
} from "@/lib/search";
import { useFileSearch } from "@/lib/useFileSearch";
import { useSelection } from "@/lib/useSelection";
import { canMoveTo, itemsLabel, MAX_MOVE, moveEffects, type Crumb } from "@/lib/move";
import { FolderControls, SearchFilterBar, TYPES } from "@/components/SearchFilterBar";
import { useConfirm } from "@/components/ConfirmDialog";
import { usePrompt } from "@/components/PromptDialog";
import { RequestDialog } from "@/components/RequestDialog";
import { NewItemDialog, type NewItem } from "@/components/NewItemDialog";
import { ConflictDialog, type ConflictChoice } from "@/components/ConflictDialog";
import { CompressDialog } from "@/components/CompressDialog";
import { VersionsDialog } from "@/components/VersionsDialog";
import { ShareDialog } from "@/components/ShareDialog";
import { MoveDialog } from "@/components/MoveDialog";
import { PreviewDialog } from "@/components/PreviewDialog";
import { fileIcon } from "@/lib/fileIcon";
import { formatBytes, cn } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Segmented } from "@/components/ui/segmented";
import { Skeleton } from "@/components/ui/skeleton";
import {
  Table, TableBody, TableCell, TableHead, TableHeader, TableRow,
} from "@/components/ui/table";
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem,
  DropdownMenuSeparator, DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";

/** Navigation state that opens a folder on arrival. */
interface OpenFolder {
  open: Crumb[];
}
/** A listed item; the sharing fields come with the shared lists, the folders it's in with items from everywhere. */
type Item = FileNode & Partial<SharedItem> & Partial<Pick<RecentItem, "path" | "used" | "used_at">>;
/** What the top level shows. */
type RootView = "mine" | "all" | "with-me" | "by-me" | "recent" | "favorites";
type Scope = "mine" | "shared" | "recent" | "favorites";
const TITLE: Record<Scope, string> = { mine: "Home", shared: "Shared with me", recent: "Recent", favorites: "Favorites" };
type ViewMode = "list" | "grid";
/** Files to upload, some with names that are taken where they go. */
interface Clash { files: File[]; folder: number | null; taken: NameConflict[] }

// Folders are fetched in pages so an indexed provider folder with tens of
// thousands of entries doesn't arrive as one huge response.
const PAGE_SIZE = 500;
/** The most rows one request may ask for: in a folder, and in the shared lists. */
const MAX_PAGE = 5000;
const MAX_SHARED_PAGE = 1000;

const isFileDrag = (e: { dataTransfer: DataTransfer | null }) => !!e.dataTransfer?.types.includes("Files");

function fetchItems(folder: number | null, root: RootView, page: Page, listing: Record<string, string>): Promise<Item[]> {
  if (folder == null && root === "with-me") return api.sharedWithMe(page);
  if (folder == null && root === "by-me") return api.sharedByMe(page);
  if (folder == null && root === "recent") return api.recentFiles();
  if (folder == null && root === "favorites") return api.favorites(listing);
  return api.files(folder, page, root === "mine", listing);
}

/**
 * FilesPage browses the user's own files, or (scope "shared") what others
 * share with them and what they share, or their recent files or favorites.
 */
export function FilesPage({ scope }: { scope: Scope }) {
  const { can, user } = useAuth();
  const confirm = useConfirm();
  const prompt = usePrompt();
  const arrival = useLocation().state as "by-me" | OpenFolder | null;
  // Set by links straight to "Shared by me".
  const showSharedByMe = arrival === "by-me";
  // Set when coming from a search result: the folders down to the one to open.
  const opened = arrival !== null && typeof arrival === "object" ? arrival.open : null;
  const [path, setPath] = useState<Crumb[]>(
    [{ id: null, name: TITLE[scope] }, ...(opened ?? [])]);
  const seesAll = can("files.all");
  const navigate = useNavigate();
  const [root, setRoot] = useState<RootView>(() =>
    scope === "recent" || scope === "favorites" ? scope
      : scope === "shared" ? (showSharedByMe ? "by-me" : "with-me")
      : seesAll && opened ? "all"
      : seesAll && localStorage.getItem("unidisk_root") !== "mine" ? "all" : "mine");
  const [items, setItems] = useState<Item[]>([]);
  const [hasMore, setHasMore] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);
  const [accounts, setAccounts] = useState<Record<number, AccountRef>>({});
  // The folder whose contents `items` holds. A refresh of the same folder
  // (after an upload, rename, delete) keeps its rows on screen instead of
  // flashing a skeleton and replaying every row's entrance; only a new
  // folder (or another view of the top level) shows the skeleton.
  // The same goes for the order and type they were asked for in: `listing`.
  const [loaded, setLoaded] = useState<{ place: number | RootView; listing: string } | null>(null);
  const loadedRef = useRef(loaded);
  loadedRef.current = loaded;
  const [loading, setLoading] = useState(false);
  const shownCount = useRef(0);
  const [error, setError] = useState<string | null>(null);
  const [downloading, setDownloading] = useState<Record<number, string>>({});
  const [view, setView] = useState<ViewMode>(
    () => (localStorage.getItem("unidisk_view") as ViewMode) || "list"
  );
  const [sort, setSort] = useState<FolderSort>(savedSort);
  // What the folder on screen is narrowed down to; another one shows everything.
  const [onlyType, setOnlyType] = useState<{ place: number | RootView; type: SearchFilters["type"] } | null>(null);
  const [query, setQuery] = useState("");
  const [filters, setFilters] = useState<SearchFilters>(NO_FILTERS);
  // null: whenever something is searched for.
  const [showFilters, setShowFilters] = useState<boolean | null>(null);
  const search = useFileSearch(query, filters);
  const [dragging, setDragging] = useState(false);
  const [shareFile, setShareFile] = useState<FileNode | null>(null);
  const [requestInto, setRequestInto] = useState<FileNode | null>(null);
  const [previewFile, setPreviewFile] = useState<FileNode | null>(null);
  // Items the move dialog is open for, and those being dragged.
  const [toMove, setToMove] = useState<Item[] | null>(null);
  const [dragged, setDragged] = useState<Item[]>([]);
  const [dropOn, setDropOn] = useState<number | null | undefined>(undefined);
  const [versionsOf, setVersionsOf] = useState<FileNode | null>(null);
  const [toCompress, setToCompress] = useState<FileNode | null>(null);
  const [newItem, setNewItem] = useState<NewItem | null>(null);
  const [clash, setClash] = useState<Clash | null>(null);
  // Whether the names of files to upload are being checked.
  const [checking, setChecking] = useState(false);
  const checkingRef = useRef(false);
  const left = useRef(false);
  useEffect(() => {
    left.current = false;
    return () => { left.current = true; };
  }, []);
  // For the files in newItem.
  const [choices, setChoices] = useState<Map<File, UploadChoice>>();
  const [defaultMode, setDefaultMode] = useState<"private" | "everyone">("private");
  const fileInput = useRef<HTMLInputElement>(null);
  const dragDepth = useRef(0);

  const current = path[path.length - 1];
  const atRoot = current.id == null;
  // What's on screen, for discarding responses that arrive after the user
  // has moved on.
  const place: number | RootView = current.id ?? root;
  const shownPlace = useRef(place);
  shownPlace.current = place;
  const lastLoad = useRef(0);
  if (onlyType && onlyType.place !== place) setOnlyType(null);
  const type = onlyType?.place === place ? onlyType.type : "any";
  const listing = `${place} ${sort} ${type}`;
  // What's asked for isn't what `items` holds, yet.
  const pending = loaded?.listing !== listing;

  const load = useCallback(() => {
    const folder = current.id ?? root;
    // Called late (a share saved after the user moved on): not this place's.
    if (shownPlace.current !== folder) return;
    const run = ++lastLoad.current;
    const outdated = () => shownPlace.current !== folder || lastLoad.current !== run;
    const done = () => {
      setLoaded({ place: folder, listing });
      setLoading(false);
    };
    setLoading(true);
    // A refresh re-reads as many rows as are shown, so rows added with
    // "Load more" don't silently disappear.
    const limit = loadedRef.current?.place === folder
      ? Math.min(folder === "with-me" || folder === "by-me" ? MAX_SHARED_PAGE : MAX_PAGE,
        Math.max(PAGE_SIZE, shownCount.current))
      : PAGE_SIZE;
    fetchItems(current.id, root, { limit, offset: 0 }, listingParams(sort, type))
      .then((page) => {
        if (outdated()) return;
        setItems(page);
        setError(null);
        done();
        // Recent files and favorites come as a whole.
        setHasMore(page.length === limit && folder !== "recent" && folder !== "favorites");
      })
      .catch((e) => {
        if (outdated()) return;
        setError(e instanceof ApiError ? e.message : String(e));
        // A failed refresh keeps what's shown; a failed open must not show
        // the previous folder's rows under this one's name, nor rows of
        // another order or type under the one chosen now.
        if (loadedRef.current?.listing !== listing) {
          setItems([]);
          setHasMore(false);
        }
        done();
      });
  }, [current.id, root, sort, type, listing]);

  useEffect(load, [load]);

  // The instance's default for "who can see it" on new top-level items, and
  // whether there is a recycle bin.
  useEffect(() => {
    api.getSettings().then((s) => setDefaultMode(s.default_upload_visibility)).catch(() => {});
  }, []);

  async function loadMore() {
    const from = place;
    const run = lastLoad.current;
    setLoadingMore(true);
    try {
      const page = await fetchItems(current.id, root, { limit: PAGE_SIZE, offset: items.length }, listingParams(sort, type));
      // Moved on, or the list was re-read meanwhile (so offsets changed).
      if (shownPlace.current !== from || lastLoad.current !== run) return;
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
      .accountRefs()
      .then((list) => setAccounts(Object.fromEntries(list.map((a) => [a.id, a]))))
      .catch(() => setAccounts({}));
  }, []);

  /** Refreshes what's on screen after a change. */
  function refresh() {
    load();
    search.again();
  }

  // An item removed from the favorites stays listed until the next refresh, so
  // a wrong click can be undone.
  const { isFavorite, toggle: toggleFavorite } = useFavorites(refresh);

  // Uploads run above this page (see UploadsProvider); show what they added.
  const { finished, upload } = useUploads();
  const seenFinished = useRef(finished);
  const latestRefresh = useRef(refresh);
  latestRefresh.current = refresh;
  useEffect(() => {
    if (seenFinished.current === finished) return;
    seenFinished.current = finished;
    latestRefresh.current();
  }, [finished]);
  useFilesChanged(refresh);

  function setViewMode(v: ViewMode) {
    setView(v);
    localStorage.setItem("unidisk_view", v);
  }

  function changeSort(s: FolderSort) {
    setSort(s);
    localStorage.setItem("unidisk_sort", s);
  }

  function changeRoot(v: RootView) {
    setRoot(v);
    if (scope === "mine") localStorage.setItem("unidisk_root", v);
  }

  /**
   * Leaves a list of items from everywhere for a folder: on Files for what the user owns or manages,
   * otherwise under Shared with me. Arriving there starts the page afresh.
   */
  function leaveFor(node: Item, open: Crumb[]) {
    navigate(node.access === "full" ? "/" : "/shared", { state: { open } satisfies OpenFolder });
  }

  function crumbFor(node: Item): Crumb {
    const discovered = isDiscovered(node);
    return {
      id: node.id,
      name: node.name,
      access: node.access,
      shared: node.shared,
      discovered,
      accountId: discovered ? node.account_id : undefined,
      syncedAt: discovered ? (node.last_synced_at ?? current.syncedAt) : undefined,
    };
  }
  /** The folders down to a listed one, itself included. */
  const trailTo = (node: Item) => [...(scattered ? crumbsTo(node) : path.slice(1)), crumbFor(node)];

  function openFolder(node: Item) {
    if (scattered) leaveFor(node, trailTo(node));
    else setPath([...path, crumbFor(node)]);
  }
  function goTo(index: number) {
    setPath(path.slice(0, index + 1));
  }

  async function startUpload(files: File[]) {
    const folder = current.id;
    if (checkingRef.current) { // dropped, as the button is off
      toast.error("These files weren’t added", { description: "The ones before them were still being checked. Drop them again." });
      return;
    }
    checkingRef.current = true;
    setChecking(true);
    let failed: string | null = null;
    const taken = await api.conflicts(folder, files.map((f) => f.name)).catch((e) => {
      failed = e instanceof ApiError ? e.message : "The server couldn’t be reached.";
      return [];
    });
    checkingRef.current = false;
    if (left.current) {
      // Nobody to ask any more.
      if (folder != null) upload(files, folder);
      else toast.error("Nothing was uploaded", { description: "You left the page before choosing who can see the files." });
      return;
    }
    setChecking(false);
    // In a folder, the upload itself says if a name is taken. At the top level
    // it would add a second item of that name.
    if (failed != null && folder == null) toast.error("Nothing was uploaded", { description: failed });
    else if (taken.length > 0) setClash({ files, folder, taken });
    else send(files, folder);
  }

  function resolveClash({ files, folder, taken }: Clash, choice: ConflictChoice) {
    setClash(null);
    const byName = new Map(taken.map((t) => [t.name, t]));
    const how = new Map<File, UploadChoice>();
    for (const f of files) {
      const there = byName.get(f.name);
      if (there) how.set(f, choice === "replace" && !there.is_dir ? { replace: there.id } : { rename: true });
    }
    send(choice === "skip" ? files.filter((f) => !byName.has(f.name)) : files, folder, how);
  }

  /** At the top level, new files first ask who can see them. */
  function send(files: File[], folder: number | null, how?: Map<File, UploadChoice>) {
    // Replaced ones aren't asked about: they stay shared as they are.
    const asked = files.filter((f) => folder == null && how?.get(f)?.replace == null);
    const rest = files.filter((f) => !asked.includes(f));
    if (rest.length > 0) upload(rest, folder, undefined, how);
    if (asked.length > 0) {
      setChoices(how);
      setNewItem({ files: asked });
    }
  }

  function onPick(e: React.ChangeEvent<HTMLInputElement>) {
    const files = Array.from(e.target.files ?? []);
    e.target.value = ""; // so the same file can be picked again
    if (files.length) startUpload(files);
  }

  // Drag-and-drop. The depth counter avoids flicker over child elements.
  // Events also arrive from dialogs rendered elsewhere on the page: ignored.
  const onPage = (e: React.DragEvent) => isFileDrag(e) && e.currentTarget.contains(e.target as Node);
  function onDragEnter(e: React.DragEvent) {
    if (!onPage(e)) return;
    e.preventDefault();
    dragDepth.current += 1;
    setDragging(true);
  }
  function onDragLeave(e: React.DragEvent) {
    if (!onPage(e)) return;
    dragDepth.current -= 1;
    if (dragDepth.current <= 0) setDragging(false);
  }
  function onDrop(e: React.DragEvent) {
    if (!onPage(e)) return;
    e.preventDefault();
    dragDepth.current = 0;
    setDragging(false);
    if (!canDrop) return;
    const files = Array.from(e.dataTransfer.files);
    if (files.length) startUpload(files);
  }
  // Files dropped where nothing takes them would make the browser open them,
  // leaving the app.
  useEffect(() => {
    const refuse = (e: DragEvent) => {
      if (e.defaultPrevented || !isFileDrag(e)) return;
      e.preventDefault();
      e.dataTransfer!.dropEffect = "none";
    };
    window.addEventListener("dragover", refuse);
    window.addEventListener("drop", refuse);
    return () => {
      window.removeEventListener("dragover", refuse);
      window.removeEventListener("drop", refuse);
    };
  }, []);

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
      if (root === "recent") load(); // it's the latest now
    }
  }

  async function downloadFolder(node: FileNode) {
    setDownloading((d) => ({ ...d, [node.id]: "Preparing…" }));
    try {
      await api.downloadFolder(node.id, node.name);
      toast.success(`Downloading ${node.name}.zip`, { description: "Your browser shows how far it is." });
    } catch (e) {
      toast.error(`Couldn’t download ${node.name}`, { description: e instanceof ApiError ? e.message : undefined });
    } finally {
      setDownloading(({ [node.id]: _, ...others }) => others);
    }
  }

  async function createFolder(name: string, visibility?: Visibility) {
    try {
      await api.createFolder(name, current.id, visibility);
      toast.success("Folder created");
      refresh();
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
      refresh();
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : "Rename failed");
    }
  }

  /** Moves items to the last folder of `to` (empty for the top level). Rejects if refused. */
  async function move(nodes: Item[], to: Crumb[]) {
    const dest = to.at(-1);
    await api.moveFiles(nodes.map((n) => n.id), dest?.id ?? null);
    const theirs = dest != null && dest.access !== "full";
    toast.success(`Moved ${itemsLabel(nodes)} to ${dest?.name ?? "Home"}`, {
      action: { label: "Show", onClick: () => navigate(theirs ? "/shared" : "/", { state: { open: to } satisfies OpenFolder }) },
    });
    selection.clear();
    latestRefresh.current();
  }

  function tooMany(nodes: Item[]): boolean {
    if (nodes.length <= MAX_MOVE) return false;
    toast.error(`Up to ${MAX_MOVE.toLocaleString()} items can be moved at once`, { description: `${nodes.length.toLocaleString()} are selected.` });
    return true;
  }

  /** A drop moves right away, unless that changes something for people. */
  async function dropInto(nodes: Item[], to: Crumb[]) {
    const dest = to.at(-1) ?? path[0];
    if (tooMany(nodes)) return;
    try {
      const effects = await moveEffects(nodes, dest, user?.email);
      if (effects.length > 0 && !(await confirm({
        title: `Move ${itemsLabel(nodes)} to ${dest.name}?`,
        description: effects.join(" "),
        confirmLabel: nodes.length === 1 ? "Move" : `Move ${itemsLabel(nodes)}`,
      }))) return;
      await move(nodes, to);
    } catch (e) {
      toast.error(`Couldn’t move ${itemsLabel(nodes)}`, { description: e instanceof ApiError ? e.message : undefined });
    }
  }

  function startDrag(e: React.DragEvent, node: Item) {
    const nodes = selection.has(node.id) ? selection.selected : [node];
    e.dataTransfer.effectAllowed = "move";
    e.dataTransfer.setData(ITEM_DRAG, "");
    const chip = document.createElement("div");
    chip.textContent = nodes.length === 1 ? node.name : itemsLabel(nodes);
    chip.className = "fixed -top-96 left-0 max-w-64 truncate rounded-md border bg-popover px-3 py-1.5 text-sm font-medium text-popover-foreground";
    document.body.append(chip);
    e.dataTransfer.setDragImage(chip, -12, -8);
    setTimeout(() => chip.remove());
    setDragged(nodes);
  }
  function endDrag() {
    setDragged([]);
    setDropOn(undefined);
  }

  /** Makes a row or breadcrumb take dragged items, if they may go there. */
  function dropTarget(dest: Crumb, to: () => Crumb[]) {
    if (!canMoveTo(dragged, dest) || (dest.id == null && root !== "all" && root !== "mine")) return {};
    return {
      onDragOver: (e: React.DragEvent) => {
        e.preventDefault();
        e.dataTransfer.dropEffect = "move";
        if (dropOn !== dest.id) setDropOn(dest.id);
      },
      onDragLeave: (e: React.DragEvent) => {
        if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setDropOn((on) => (on === dest.id ? undefined : on));
      },
      onDrop: (e: React.DragEvent) => {
        e.preventDefault();
        const nodes = dragged;
        endDrag();
        void dropInto(nodes, to());
      },
    };
  }

  async function remove(node: FileNode) {
    try {
      await api.deleteFile(node.id, true);
      toast.success(`Moved “${node.name}” to the recycle bin`, {
        action: { label: "Undo", onClick: () => undo(node) },
      });
    } catch (e) {
      // Refused if the recycle bin is off: then it's permanent, so ask.
      const settings = e instanceof ApiError && e.status === 409 ? await api.getSettings().catch(() => null) : null;
      if (settings?.trash_retention_days === 0) return removeForGood(node);
      toast.error(`Couldn’t delete ${node.name}`, { description: e instanceof ApiError ? e.message : undefined });
    }
    latestRefresh.current();
  }

  async function undo(node: FileNode) {
    try {
      const { name } = await api.restore(node.id);
      toast.success(name === node.name ? `“${name}” is back` : `“${node.name}” is back as “${name}”`);
    } catch (e) {
      toast.error(`Couldn’t restore ${node.name}`, { description: e instanceof ApiError ? e.message : undefined });
    }
    filesChanged(); // the message outlives this page
  }

  async function removeForGood(node: FileNode) {
    const ok = await confirm({
      title: `Delete "${node.name}"?`,
      description: node.is_dir
        ? "This deletes the folder and everything inside it for good, also from the storage provider."
        : "This deletes the file for good, also from its storage provider.",
      confirmLabel: "Delete",
      destructive: true,
    });
    if (!ok) return;
    // A big folder takes a while: every file is deleted from its provider.
    const id = toast.loading(`Deleting ${node.name}…`);
    try {
      await api.deleteFile(node.id);
      toast.success(`Deleted ${node.name}`, { id });
    } catch (e) {
      toast.error(`Couldn’t delete ${node.name}`, { id, description: e instanceof ApiError ? e.message : undefined });
    }
    latestRefresh.current(); // also after a failure: part of a folder may be gone
  }

  const filtersOpen = showFilters ?? (query.trim() !== "" || hasFilters(filters));
  const canUpload = can("files.upload");
  const canDownload = can("files.download");
  const canDelete = can("files.delete");
  // Indexed provider content mirrors the provider and can't be changed here.
  const readOnly = !!current.discovered;
  const searching = search.results !== null;
  // Items from everywhere: each says which folder it's in.
  const scattered = searching || root === "recent" || root === "favorites";
  const canAddHere = canUpload && !readOnly
    && (atRoot ? scope === "mine" : current.access === "edit" || current.access === "full");
  // Search results come from everywhere: there is no "here" to drop into.
  const canDrop = canAddHere && !searching;
  const sourceAccount = current.accountId != null ? accounts[current.accountId] : undefined;
  const shown: Item[] = search.results?.items ?? items;
  // One more column (a line on phones) where the top level needs it.
  const extra = !atRoot || searching ? undefined : EXTRA_COLUMN[root];
  const extraText = (node: Item) => extra?.text(node, (email) => (email === user?.email ? "You" : email), canUpload);
  // In the shared lists and inside a shared folder everything is shared,
  // which the page already says: marking every row would only be noise.
  const markShared = scattered || (atRoot ? scope === "mine" : !current.shared);
  shownCount.current = items.length;
  // What's shared is listed by when it was shared, recent files by when they were used.
  const sortable = searching || !atRoot || root === "mine" || root === "all" || root === "favorites";
  const byUse = root === "recent" && !searching;
  const order: FolderSort = searching ? filters.sort : sort;
  const nothingToSort = !pending && !error && items.length === 0 && type === "any";
  const movable = (node: Item) => canUpload && !!node.can_modify;
  const choosable = shown.filter(movable);
  const selection = useSelection(choosable, searching ? "search" : `${place} ${type}`);
  const picking = selection.selected.length > 0;

  /** Opens an item; with Ctrl, Cmd or Shift held, selects it instead. */
  function activate(e: React.MouseEvent, node: Item) {
    if (movable(node) && (e.ctrlKey || e.metaKey || e.shiftKey)) selection.toggle(node.id, e.shiftKey);
    else if (node.is_dir) openFolder(node);
    else if (canDownload && isDownloadable(node)) setPreviewFile(node);
  }

  /** What a row or tile needs to be dragged and dropped on. */
  const dragProps = (node: Item) => ({
    ...(movable(node) && {
      draggable: true,
      onDragStart: (e: React.DragEvent) => startDrag(e, node),
      onDragEnd: endDrag,
    }),
    ...(node.is_dir && dropTarget(crumbFor(node), () => trailTo(node))),
  });
  const dragStyle = (node: Item) => cn(
    dragged.some((d) => d.id === node.id) && "opacity-50",
    dropOn === node.id && "bg-brand/10 ring-2 ring-inset ring-brand hover:bg-brand/10",
  );
  const tick = (node: Item, className?: string) => movable(node) && (
    <input
      type="checkbox"
      aria-label={`Select ${node.name}`}
      checked={selection.has(node.id)}
      onChange={(e) => selection.toggle(node.id, (e.nativeEvent as MouseEvent).shiftKey)}
      className={cn(CHECKBOX, !picking && REVEAL, className)}
    />
  );
  const sortBy = !sortable ? undefined
    : (s: SearchFilters["sort"]) => (searching ? setFilters({ ...filters, sort: s }) : changeSort(s));
  const today = new Date().toDateString();

  const rowActions = (node: Item) => {
    const dl = downloading[node.id];
    const fetchable = canDownload && isDownloadable(node);
    const mutable = !!node.can_modify;
    const shareable = canUpload && node.access === "full";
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
          {canDownload && node.is_dir && (
            <DropdownMenuItem onSelect={() => downloadFolder(node)}>
              <FolderDown className="h-4 w-4" />
              Download as ZIP
            </DropdownMenuItem>
          )}
          {(shareable || fetchable || (canDownload && node.is_dir)) && (
            <DropdownMenuItem onSelect={() => setShareFile(node)}>
              {shareable ? <Share2 className="h-4 w-4" /> : <Link2 className="h-4 w-4" />}
              {shareable ? "Share" : "Public link"}
            </DropdownMenuItem>
          )}
          {node.is_dir && canUpload && node.origin !== "discovered" && (node.access === "full" || node.access === "edit") && (
            <DropdownMenuItem onSelect={() => setRequestInto(node)}>
              <Inbox className="h-4 w-4" />
              Request files
            </DropdownMenuItem>
          )}
          <DropdownMenuItem onSelect={() => toggleFavorite(node)}>
            <Star className={cn("h-4 w-4", isFavorite(node) && STARRED)} />
            {isFavorite(node) ? "Remove from favorites" : "Add to favorites"}
          </DropdownMenuItem>
          {mutable && !node.is_dir && (
            <DropdownMenuItem onSelect={() => setVersionsOf(node)}>
              <History className="h-4 w-4" />
              Version history
            </DropdownMenuItem>
          )}
          {can("providers.manage") && node.origin !== "discovered" && (
            <DropdownMenuItem onSelect={() => setToCompress(node)}>
              <Shrink className="h-4 w-4" />
              Compress
            </DropdownMenuItem>
          )}
          {mutable && canUpload && (
            <DropdownMenuItem onSelect={() => rename(node)}>
              <Pencil className="h-4 w-4" />
              Rename
            </DropdownMenuItem>
          )}
          {movable(node) && (
            <DropdownMenuItem onSelect={() => setToMove([node])}>
              <FolderInput className="h-4 w-4" />
              Move to…
            </DropdownMenuItem>
          )}
          {mutable && canDelete && (
            <>
              <DropdownMenuSeparator />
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

  // On phones the menu has it, and the star shows on favorites only. A tile has
  // no room for a button there: see FavoriteMark.
  const star = (node: Item, tile = false) => (
    <button
      type="button"
      aria-pressed={isFavorite(node)}
      aria-label={`Favorite ${node.name}`}
      title={isFavorite(node) ? "Remove from favorites" : "Add to favorites"}
      onClick={() => toggleFavorite(node)}
      className={cn(
        "h-10 w-8 shrink-0 items-center justify-center rounded-md text-muted-foreground transition-opacity duration-150 hover:text-foreground focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring sm:h-7 sm:w-7",
        isFavorite(node) ? (tile ? "hidden sm:inline-flex" : "inline-flex") : cn("hidden sm:inline-flex", REVEAL),
      )}
    >
      <Star className={cn("h-4 w-4", isFavorite(node) && STARRED)} />
    </button>
  );

  return (
    <div
      className="relative space-y-5"
      onDragEnter={onDragEnter}
      onDragOver={(e) => canDrop && onPage(e) && e.preventDefault()}
      onDragLeave={onDragLeave}
      onDrop={onDrop}
    >
      {/* Drop overlay */}
      {dragging && canDrop && (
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
          {!searching && atRoot && scope === "shared" ? (
            <Segmented
              label="Shared files"
              value={root}
              onChange={changeRoot}
              options={[{ value: "with-me", label: "Shared with me" }, { value: "by-me", label: "Shared by me" }]}
            />
          ) : !searching && atRoot && scope === "mine" && seesAll ? (
            <Segmented
              label="Whose files"
              value={root}
              onChange={changeRoot}
              options={[{ value: "all", label: "Everyone’s files" }, { value: "mine", label: "My files" }]}
            />
          ) : searching ? (
            <span className="text-muted-foreground">
              <span role="status">
                {search.results?.error && shown.length === 0 ? "Search" : countLabel(shown.length, !!search.results?.next)}
                {search.results?.query && ` for “${search.results.query}”`}
              </span>
              {search.loading && <Loader2 className="ml-2 inline h-3.5 w-3.5 animate-spin" aria-label="Searching" />}
            </span>
          ) : (
            path.map((c, i) => (
              <span key={i} className="flex items-center gap-1">
                {i > 0 && <ChevronRight className="h-4 w-4 text-muted-foreground" />}
                <button
                  onClick={() => goTo(i)}
                  className={cn(
                    "-mx-1 rounded px-1",
                    i === path.length - 1 ? "font-medium" : "text-muted-foreground hover:text-foreground",
                    dropOn === c.id && "bg-brand/10 text-foreground ring-2 ring-brand",
                  )}
                  {...dropTarget(c, () => path.slice(1, i + 1))}
                >
                  {i === 0 && root === "by-me" ? "Shared by me" : c.name}
                </button>
              </span>
            ))
          )}
        </div>

        <div className="flex w-full flex-wrap items-center gap-2 sm:w-auto">
          <div className="relative min-w-0 flex-1 basis-full sm:flex-none sm:basis-auto">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground" />
            <Input
              placeholder="Search files…"
              aria-label="Search files and folders"
              maxLength={200}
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
          <Button
            variant={filtersOpen ? "secondary" : "outline"}
            size="icon"
            className="h-9 w-9"
            aria-label="Search filters"
            title="Search filters"
            aria-expanded={filtersOpen}
            onClick={() => {
              // Closing takes the filters with it: none should apply unseen.
              if (filtersOpen) setFilters(NO_FILTERS);
              setShowFilters(!filtersOpen);
            }}
          >
            <SlidersHorizontal className="h-4 w-4" />
          </Button>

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
              <Button variant="outline" size="sm" onClick={() => setNewItem({ folder: true })} aria-label="New folder">
                <FolderPlus className="h-4 w-4" />
                <span className="hidden sm:inline">New folder</span>
              </Button>
              <Button size="sm" disabled={checking} onClick={() => fileInput.current?.click()}>
                {checking ? <Loader2 className="h-4 w-4 animate-spin" /> : <Upload className="h-4 w-4" />}
                Upload
              </Button>
              <input ref={fileInput} type="file" multiple className="hidden" onChange={onPick} />
            </>
          )}
        </div>
      </div>

      {filtersOpen && (
        <SearchFilterBar filters={filters} onChange={setFilters} accounts={Object.values(accounts)} />
      )}

      {!searching && (!atRoot || (sortable && !nothingToSort)) && (
        <div className="flex flex-wrap items-center gap-x-4 gap-y-3">
          {!atRoot && (
            <div className="min-w-0 flex-1 basis-64 space-y-2">
              <FolderAccess key={current.id} folder={current} />
              {readOnly && (
                <p className="flex items-start gap-1.5 text-xs text-muted-foreground">
                  <Cloud className="mt-px h-3.5 w-3.5 shrink-0" />
                  <span>
                    Indexed from {providerTitle(sourceAccount?.provider)}
                    {sourceAccount?.display_name ? ` (${sourceAccount.display_name})` : ""} · read-only in UniDisk
                    {current.syncedAt ? ` · last scanned ${formatAgo(current.syncedAt)}` : ""}
                  </span>
                </p>
              )}
            </div>
          )}
          {!nothingToSort && (
            <FolderControls sort={sort} onSort={changeSort} type={type} onType={(t) => setOnlyType({ place, type: t })} />
          )}
        </div>
      )}

      {byUse && items.length > 0 && (
        <p className="flex items-start gap-1.5 text-xs text-muted-foreground">
          <Lock className="mt-px h-3.5 w-3.5 shrink-0" />
          The files you last opened, downloaded or uploaded. Only you see this list.
        </p>
      )}

      {(searching ? search.results?.error : !pending && error) && (
        <p role="alert" className="text-sm text-destructive">{searching ? search.results?.error : error}</p>
      )}

      {/* Content */}
      {!searching && (loaded?.place !== place || (pending && items.length === 0)) ? (
        <LoadingState view={view} />
      ) : shown.length === 0 ? (
        // After a failed load the error says what happened; "empty" would be wrong.
        (searching ? search.results?.error || search.results?.next || search.loading : error) ? null
        : !searching && type !== "any" ? (
          <div className="flex flex-col items-center gap-3 rounded-lg border border-dashed px-4 py-16 text-center">
            <div>
              <p className="text-sm font-medium">No {TYPES.find(([t]) => t === type)?.[1].toLowerCase()} {root === "favorites" ? "among your favorites" : "in this folder"}</p>
              <p className="text-sm text-muted-foreground">To look in every folder, use the search filters.</p>
            </div>
            <Button size="sm" variant="outline" onClick={() => setOnlyType(null)}>Show everything</Button>
          </div>
        ) : (
          <EmptyState
            place={searching ? "search" : !atRoot ? (readOnly ? "indexed" : "folder") : root}
            canUpload={canAddHere && !searching}
            canShare={canUpload}
            onUpload={() => fileInput.current?.click()}
          />
        )
      ) : view === "grid" ? (
        <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-4">
          {shown.map((node, i) => {
            const { Icon, tint } = fileIcon(node);
            return (
              <div
                key={node.id}
                className={cn(
                  "animate-row-in group relative flex flex-col items-center gap-2 rounded-lg border p-4 text-center transition-colors duration-150 hover:border-foreground/20 hover:bg-accent/40",
                  selection.has(node.id) && "border-brand/60 bg-brand/5 hover:border-brand/60",
                  dragStyle(node),
                )}
                style={rowDelay(i)}
                {...dragProps(node)}
              >
                {tick(node, "absolute left-3 top-3")}
                <button
                  className="flex flex-col items-center gap-2"
                  onClick={(e) => activate(e, node)}
                >
                  <Icon className={cn("h-10 w-10 transition-transform duration-200 ease-out motion-safe:group-hover:-translate-y-0.5", tint)} />
                  <span className="line-clamp-2 break-all text-sm font-medium">
                    {node.name}
                    {markShared && node.shared && <SharedMark />}
                    {isFavorite(node) && <FavoriteMark />}
                  </span>
                  <span className="text-xs text-muted-foreground">
                    {node.is_dir ? "Folder" : !isDownloadable(node) && node.size_bytes === 0 ? "—" : formatBytes(node.size_bytes)}
                  </span>
                  {byUse && <span className="text-xs text-muted-foreground"><LastUse node={node} today={today} /></span>}
                  <ItemNote node={node} insideIndex={readOnly || scattered} accounts={accounts} />
                  {extra && (
                    <span className="line-clamp-2 text-xs text-muted-foreground [overflow-wrap:anywhere]">{extraText(node)}</span>
                  )}
                </button>
                {scattered && <Location node={node} onOpen={() => leaveFor(node, crumbsTo(node))} className="justify-center" />}
                <div className="absolute right-1 top-1 flex items-center">
                  {star(node, true)}
                  <div className="opacity-100 sm:opacity-0 transition-opacity duration-150 focus-within:opacity-100 group-hover:opacity-100 has-[[data-state=open]]:opacity-100">
                    {rowActions(node)}
                  </div>
                </div>
              </div>
            );
          })}
        </div>
      ) : (
        <div className="rounded-lg border">
          <Table>
            <TableHeader>
              <TableRow className="group">
                {choosable.length > 0 && (
                  <TableHead className="w-10 pr-0">
                    <input
                      type="checkbox"
                      aria-label="Select all"
                      checked={selection.selected.length === choosable.length}
                      ref={(el) => { if (el) el.indeterminate = picking && selection.selected.length < choosable.length; }}
                      onChange={selection.toggleAll}
                      className={cn(CHECKBOX, !picking && REVEAL)}
                    />
                  </TableHead>
                )}
                <SortHead column="name" title="Name" order={order} onOrder={sortBy} />
                {extra && <TableHead className="hidden w-56 md:table-cell">{extra.title}</TableHead>}
                <SortHead column="size" title="Size" order={order} onOrder={sortBy} className="hidden w-32 sm:table-cell" />
                {byUse ? <TableHead className="hidden w-60 sm:table-cell">Last used</TableHead>
                  : <SortHead column="modified" title="Modified" order={order} onOrder={sortBy} className="hidden w-44 sm:table-cell" />}
                <TableHead className="w-12 sm:w-24" />
              </TableRow>
            </TableHeader>
            <TableBody>
              {shown.map((node, i) => {
                const { Icon, tint } = fileIcon(node);
                return (
                  <TableRow
                    key={node.id}
                    data-state={selection.has(node.id) ? "selected" : undefined}
                    className={cn("animate-row-in group", dragStyle(node))}
                    style={rowDelay(i)}
                    {...dragProps(node)}
                  >
                    {choosable.length > 0 && <TableCell className="w-10 pr-0">{tick(node)}</TableCell>}
                    <TableCell>
                      <button
                        className="flex items-center gap-2.5 text-left font-medium hover:underline"
                        onClick={(e) => activate(e, node)}
                      >
                        <Icon className={cn("h-4 w-4 shrink-0", tint)} />
                        <span className="[overflow-wrap:anywhere]">
                          {node.name}
                          {markShared && node.shared && <SharedMark />}
                          <ItemNote node={node} insideIndex={readOnly || scattered} accounts={accounts} block />
                          {extra && (
                            <span className="block text-xs font-normal text-muted-foreground md:hidden">{extraText(node)}</span>
                          )}
                          {/* The Size and Modified columns are hidden on phones. */}
                          <span className="block text-xs font-normal text-muted-foreground sm:hidden">
                            {sizeOf(node) && `${sizeOf(node)} · `}
                            {byUse ? <LastUse node={node} today={today} />
                              : <Modified iso={node.provider_modified_at ?? node.updated_at} today={today} />}
                          </span>
                        </span>
                      </button>
                      {scattered && <Location node={node} onOpen={() => leaveFor(node, crumbsTo(node))} className="pl-[26px]" />}
                    </TableCell>
                    {extra && (
                      <TableCell className="hidden text-muted-foreground [overflow-wrap:anywhere] md:table-cell">{extraText(node)}</TableCell>
                    )}
                    <TableCell className="hidden tabular-nums text-muted-foreground sm:table-cell">
                      {sizeOf(node) ?? "—"}
                    </TableCell>
                    <TableCell className="hidden tabular-nums text-muted-foreground sm:table-cell">
                      {byUse ? <LastUse node={node} today={today} />
                        : <Modified iso={node.provider_modified_at ?? node.updated_at} today={today} />}
                    </TableCell>
                    <TableCell>
                      <div className="flex items-center justify-end">
                        {star(node)}
                        {rowActions(node)}
                      </div>
                    </TableCell>
                  </TableRow>
                );
              })}
            </TableBody>
          </Table>
        </div>
      )}

      {(searching ? search.results?.next : hasMore && loaded?.place === place) && (
        <div className="flex justify-center">
          <Button variant="outline" size="sm" onClick={searching ? search.more : loadMore} disabled={searching ? search.loading : loadingMore || loading}>
            {(searching ? search.loading : loadingMore) && <Loader2 className="h-4 w-4 animate-spin" />}
            {searching && shown.length === 0 ? "Keep looking" : "Load more"}
          </Button>
        </div>
      )}

      {picking && (
        <div className="pointer-events-none sticky bottom-4 z-10 flex justify-center">
          <div className="pointer-events-auto flex items-center gap-2 rounded-lg border bg-popover py-1.5 pl-4 pr-1.5 text-sm shadow-lg animate-in fade-in-0 slide-in-from-bottom-2 duration-150">
            <span role="status" className="mr-1 tabular-nums">{selection.selected.length.toLocaleString()} selected</span>
            <Button size="sm" onClick={() => { if (!tooMany(selection.selected)) setToMove(selection.selected); }}>
              <FolderInput className="h-4 w-4" />
              Move to…
            </Button>
            <Button variant="ghost" size="icon" className="h-9 w-9" aria-label="Clear selection" onClick={selection.clear}>
              <X className="h-4 w-4" />
            </Button>
          </div>
        </div>
      )}

      {toMove && (
        <MoveDialog
          items={toMove}
          from={scattered ? null : path.slice(1)}
          onMove={async (to) => {
            await move(toMove, to);
            setToMove(null);
          }}
          onClose={() => setToMove(null)}
        />
      )}
      {clash && (
        <ConflictDialog
          taken={clash.taken}
          total={clash.files.length}
          onChoose={(choice) => resolveClash(clash, choice)}
          onCancel={() => setClash(null)}
        />
      )}
      {versionsOf && (
        <VersionsDialog file={versionsOf} onClose={() => setVersionsOf(null)} onChanged={refresh} />
      )}
      {toCompress && <CompressDialog key={toCompress.id} file={toCompress} onClose={() => setToCompress(null)} />}
      {newItem && (
        <NewItemDialog
          item={newItem}
          askAudience={atRoot}
          defaultMode={defaultMode}
          onCancel={() => setNewItem(null)}
          onConfirm={(visibility, name) => {
            setNewItem(null);
            if ("files" in newItem) upload(newItem.files, null, visibility, choices);
            else createFolder(name, visibility);
          }}
        />
      )}
      {shareFile && (
        <ShareDialog
          key={shareFile.id}
          file={shareFile}
          onClose={() => setShareFile(null)}
          onChanged={refresh}
        />
      )}
      {requestInto && (
        <RequestDialog folder={requestInto} onClose={() => setRequestInto(null)} />
      )}
      <PreviewDialog
        file={previewFile}
        open={previewFile !== null}
        onOpenChange={(o) => {
          if (o) return;
          setPreviewFile(null);
          if (root === "recent") load(); // it's the latest now
        }}
      />
    </div>
  );
}

/** Marks a drag of items on this page, as opposed to files from outside. */
const ITEM_DRAG = "application/x-unidisk-items";
const CHECKBOX = "h-4 w-4 cursor-pointer align-middle accent-[hsl(var(--brand))] transition-opacity duration-150";

// With a mouse, checkboxes appear on hover until something is selected.
const REVEAL = "[@media(hover:hover)]:opacity-0 [@media(hover:hover)]:focus-visible:opacity-100 [@media(hover:hover)]:group-hover:opacity-100";

const STARRED = "fill-current text-amber-500 [.light_&]:text-amber-600";

const EXTRA_COLUMN: Partial<Record<RootView, {
  title: string;
  /** who() turns the user's own email into "You". */
  text: (n: Item, who: (email?: string) => string | undefined, canUpload: boolean) => string;
}>> = {
  all: { title: "Owner", text: (n, who) => who(n.owner) ?? "" },
  "with-me": {
    title: "Shared by",
    text: (n, who, canUpload) => [who(n.shared_by), canUpload && n.permission === "edit" && "you can edit"].filter(Boolean).join(" · "),
  },
  "by-me": {
    title: "Shared with",
    text: ({ entries = [] }) => entries.slice(0, 2).map((e) => e.name).join(", ")
      + (entries.length > 2 ? ` and ${entries.length - 2} more` : ""),
  },
};

/** SortHead is a column's title; clicking it orders by the column, and again turns that round. */
function SortHead({ column, title, order, onOrder, className }: {
  column: keyof typeof COLUMN_SORTS; title: string; order: FolderSort;
  /** Absent where the order is fixed. */
  onOrder?: (s: SearchFilters["sort"]) => void;
  className?: string;
}) {
  if (!onOrder) return <TableHead className={className}>{title}</TableHead>;
  const [first, second] = COLUMN_SORTS[column];
  const active = order === first || order === second;
  const Arrow = isAscending(order) ? ArrowUp : ArrowDown;
  return (
    <TableHead className={className} aria-sort={active ? (isAscending(order) ? "ascending" : "descending") : undefined}>
      <button
        type="button"
        onClick={() => onOrder(order === first ? second : first)}
        className={cn(
          "-mx-1.5 inline-flex items-center gap-1 rounded px-1.5 py-1 hover:text-foreground focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring",
          active && "text-foreground",
        )}
      >
        {title}
        {active && <Arrow className="h-3.5 w-3.5" aria-hidden />}
      </button>
    </TableHead>
  );
}

/** An item's size, unless it's a folder or the provider doesn't tell. */
const sizeOf = (node: Item) =>
  node.is_dir || (!isDownloadable(node) && node.size_bytes === 0) ? undefined : formatBytes(node.size_bytes);

function countLabel(n: number, more: boolean): string {
  if (n === 0) return more ? "Nothing found so far" : "No results";
  return more ? `${n.toLocaleString()}+ results` : n === 1 ? "1 result" : `${n.toLocaleString()} results`;
}

/** The folders a search result is in, as the path to browse them. */
function crumbsTo(node: Item): Crumb[] {
  // Only indexed folders hold indexed items, and nothing else.
  const discovered = isDiscovered(node);
  return (node.path ?? []).map((f) => ({ ...f, discovered, accountId: discovered ? node.account_id : undefined }));
}

/** Location says where an item from anywhere is, and opens that folder. */
function Location({ node, onOpen, className }: { node: Item; onOpen: () => void; className?: string }) {
  const names = node.path?.length ? node.path.map((f) => f.name) : [node.access === "full" ? "Home" : "Shared with me"];
  const where = names.join(" / ");
  return (
    <button
      onClick={onOpen}
      title={`Open ${where}`}
      className={cn("mt-0.5 flex max-w-full items-start text-left text-xs text-muted-foreground hover:text-foreground hover:underline", className)}
    >
      <span className="[overflow-wrap:anywhere]">in {where}</span>
    </button>
  );
}

/** SharedMark sits after the name of an item its owner has shared. */
function SharedMark() {
  return (
    <span title="Shared" className="ml-1.5 inline-block align-[-2px] text-muted-foreground">
      <Users className="h-3.5 w-3.5" aria-hidden />
      <span className="sr-only">Shared</span>
    </span>
  );
}

/** FavoriteMark stands for the star button on a phone's tiles. */
function FavoriteMark() {
  return (
    <span title="Favorite" className="ml-1.5 inline-block align-[-2px] sm:hidden">
      <Star className={cn("h-3.5 w-3.5", STARRED)} aria-hidden />
      <span className="sr-only">Favorite</span>
    </span>
  );
}

/**
 * FolderAccess says, inside a folder, what sharing means there: who can open
 * what's in it, or what someone it's shared with can do.
 */
function FolderAccess({ folder }: { folder: Crumb }) {
  const { user, can } = useAuth();
  const [access, setAccess] = useState<FileAccess | "failed" | null>(null);
  const manage = folder.access === "full";
  useEffect(() => {
    if (!manage || folder.id == null) return;
    let stale = false;
    api.fileAccess(folder.id)
      .then((a) => { if (!stale) setAccess(a); })
      .catch(() => { if (!stale) setAccess("failed"); });
    return () => { stale = true; };
  }, [folder.id, manage]);

  let Icon = Users;
  let text: string;
  if (!manage) {
    text = folder.access === "edit" && can("files.upload")
      ? "Shared with you. You can add things here and change what’s inside."
      : "Shared with you to view.";
  } else if (access === null) {
    text = ""; // keeps the line's place while it loads
  } else if (access === "failed") {
    text = "Couldn’t check who can open this folder.";
  } else {
    const others = !!access.owner && access.owner !== user?.email;
    const shares = [...access.entries, ...access.inherited];
    const everyone = shares.some((e) => e.principal_kind === "everyone");
    const names = [...new Set(shares.map((e) => e.name))];
    const added = folder.discovered ? "" : " So is anything added here.";
    if (everyone) text = `Open to everyone.${added}`;
    else if (names.length > 0) {
      text = `Open to ${names.slice(0, 3).join(", ")}${names.length > 3 ? ` and ${names.length - 3} more` : ""}.${added}`;
    } else {
      Icon = Lock;
      text = "This folder isn’t shared. Things inside can still be shared one by one.";
    }
    if (others) text = `Belongs to ${access.owner}. ${text}`;
  }
  return (
    <p className="flex min-h-4 items-start gap-1.5 text-xs text-muted-foreground [overflow-wrap:anywhere]">
      {text && <Icon className="mt-px h-3.5 w-3.5 shrink-0" />}
      {text}
    </p>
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

const USED = { opened: "Opened", downloaded: "Downloaded", uploaded: "Uploaded" };

/** What the user last did with a recent file, and when. */
function LastUse({ node, today }: { node: Item; today: string }) {
  if (!node.used || !node.used_at) return null;
  return <>{USED[node.used]} · <Modified iso={node.used_at} today={today} /></>;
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
}: { node: FileNode; insideIndex: boolean; accounts: Record<number, AccountRef>; block?: boolean }) {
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

const EMPTY: Record<RootView | "search" | "indexed" | "folder", { title: string; text: string }> = {
  search: { title: "No matching files", text: "Try fewer words or other filters." },
  indexed: { title: "This folder is empty", text: "This folder is empty in the provider too." },
  folder: { title: "This folder is empty", text: "Nothing here yet." },
  all: { title: "No files yet", text: "Files anyone uploads show up here." },
  mine: { title: "You have no files yet", text: "Files others share with you are in Shared with me." },
  "with-me": { title: "Nothing shared with you yet", text: "When someone shares a file or folder with you, it shows up here." },
  "by-me": { title: "You’re not sharing anything", text: "Open a file’s menu and choose Share to let others see it." },
  recent: { title: "Nothing here yet", text: "Files you open, download or upload show up here. Only you see this list." },
  favorites: { title: "No favorites yet", text: "Choose Add to favorites in an item’s menu to find it here." },
};

function EmptyState({
  place, canUpload, canShare, onUpload,
}: { place: keyof typeof EMPTY; canUpload: boolean; canShare: boolean; onUpload: () => void }) {
  const Icon = place === "search" ? Search : place === "with-me" || place === "by-me" ? Users
    : place === "recent" ? Clock : place === "favorites" ? Star : FolderOpen;
  return (
    <div className="flex flex-col items-center gap-3 rounded-lg border border-dashed px-4 py-16 text-center">
      <div className="flex h-12 w-12 items-center justify-center rounded-full bg-muted">
        <Icon className="h-6 w-6 text-muted-foreground" />
      </div>
      <div>
        <p className="text-sm font-medium">{EMPTY[place].title}</p>
        <p className="text-sm text-muted-foreground">
          {canUpload ? "Drag files here or use the upload button."
            : place === "by-me" && !canShare ? "Your role doesn’t allow sharing files."
            : EMPTY[place].text}
        </p>
      </div>
      <div className="flex flex-wrap justify-center gap-2">
        {canUpload && (
          <Button size="sm" variant="outline" onClick={onUpload}>
            <Upload className="h-4 w-4" />
            Upload files
          </Button>
        )}
        {place === "mine" && (
          <Button size="sm" variant={canUpload ? "ghost" : "outline"} asChild>
            <Link to="/shared">See Shared with me</Link>
          </Button>
        )}
      </div>
    </div>
  );
}
