import { useEffect, useRef, useState } from "react";
import { Link } from "react-router";
import { AlertTriangle, HardDrive, OctagonAlert } from "lucide-react";
import { toast } from "sonner";
import { api, ApiError, type AccountSummary, type Compression, type PoolContent, type PoolStats, type Settings, type UserTotal } from "@/lib/api";
import { useAuth } from "@/lib/auth";
import { providerTitle } from "@/lib/providers";
import { cn, formatBytes } from "@/lib/utils";
import { LargestFiles, OriginList, TypeList, count } from "@/components/StorageBreakdown";
import { CompressionResult, useCompressionPolling } from "@/components/CompressDialog";
import { IntegrityNotice } from "@/components/IntegrityNotice";
import { useConfirm } from "@/components/ConfirmDialog";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Segmented } from "@/components/ui/segmented";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { ShareBar, percent } from "@/components/ui/share-bar";
import { Skeleton } from "@/components/ui/skeleton";
import {
  Table, TableBody, TableCell, TableHead, TableHeader, TableRow,
} from "@/components/ui/table";

// An account this full is about to run out, whatever the threshold.
const CRITICAL_PCT = 95;

type FillState = "ok" | "above" | "full";

/** threshold is null when the routing setting couldn't be loaded. */
function fillState(pct: number, threshold: number | null): FillState {
  if (pct >= CRITICAL_PCT) return "full";
  if (threshold != null && pct >= threshold) return "above";
  return "ok";
}

const FILL: Record<FillState, string> = {
  ok: "bg-brand",
  above: "bg-warning",
  full: "bg-critical",
};

const STATE_LABEL: Record<FillState, string> = {
  ok: "",
  above: "Above threshold",
  full: "Almost full",
};

/** Percentage used; can exceed 100 when a provider reports more than the quota. */
function pctOf(a: AccountSummary) {
  return a.quota_bytes > 0 ? (a.used_bytes / a.quota_bytes) * 100 : 0;
}

export function PoolPage() {
  const { can } = useAuth();
  // settings is null if they couldn't be loaded.
  const [data, setData] = useState<{ stats: PoolStats; settings: Settings | null } | null>(null);
  const [error, setError] = useState<string | null>(null);
  // The account under the pointer, highlighted in the bar.
  const [hovered, setHovered] = useState<number | null>(null);

  // Stats and the threshold arrive together, so nothing is drawn (or
  // saved) against a placeholder threshold.
  useEffect(() => {
    Promise.all([api.stats(), api.getSettings().catch(() => null)])
      .then(([stats, settings]) => setData({ stats, settings }))
      .catch((e) => setError(String(e.message ?? e)));
  }, []);

  if (error) return <p className="text-sm text-destructive">{error}</p>;
  if (!data) return <PoolSkeleton />;

  const { stats, settings } = data;
  const threshold = settings?.fill_threshold_pct ?? null;
  // The bar and the headline cover accounts that report a quota; usage on
  // the others is mentioned separately so "used of" never exceeds "of".
  const sized = stats.accounts.filter((a) => a.quota_bytes > 0);
  const unsized = stats.accounts.filter((a) => a.quota_bytes <= 0);
  const used = sized.reduce((n, a) => n + a.used_bytes, 0);
  const total = sized.reduce((n, a) => n + a.quota_bytes, 0);
  // Per account, so one account over its quota doesn't hide another's room.
  const free = sized.reduce((n, a) => n + Math.max(0, a.quota_bytes - a.used_bytes), 0);
  const unsizedUsed = unsized.reduce((n, a) => n + a.used_bytes, 0);
  const showAboveKey = threshold != null && threshold < CRITICAL_PCT;

  return (
    <div className="space-y-8">
      <div>
        <h1 className="text-2xl font-semibold tracking-tight">Storage Pool</h1>
        <p className="text-sm text-muted-foreground">
          Aggregated capacity across {stats.account_count}{" "}
          {stats.account_count === 1 ? "account" : "accounts"}.
        </p>
      </div>

      {stats.accounts.length > 0 && (
        <Card>
          <CardContent className="space-y-5 p-6">
            {sized.length > 0 ? (
              <>
                <div className="flex flex-wrap items-baseline justify-between gap-x-6 gap-y-1">
                  <p className="text-sm text-muted-foreground">
                    <span className="text-3xl font-semibold tracking-tight text-foreground">
                      {formatBytes(used)}
                    </span>{" "}
                    used of {formatBytes(total)}
                  </p>
                  <p className="text-sm text-muted-foreground">
                    <span className="font-medium text-foreground">{formatBytes(free)}</span> free
                  </p>
                </div>

                <PoolBar accounts={sized} threshold={threshold} hovered={hovered} onHover={setHovered} />

                <div className="flex flex-wrap items-center gap-x-5 gap-y-2 text-xs text-muted-foreground">
                  <Key className="bg-brand" label="Has room" />
                  {showAboveKey && (
                    <Key className="bg-warning" label={`Above ${threshold}%: new files go to other accounts first`} />
                  )}
                  <Key className="bg-critical" label={`Over ${CRITICAL_PCT}%: almost full`} />
                  {unsized.length > 0 && (
                    <span>
                      Plus {formatBytes(unsizedUsed)} on {unsized.length}{" "}
                      {unsized.length === 1 ? "account" : "accounts"} without a quota
                    </span>
                  )}
                </div>
              </>
            ) : (
              <div className="space-y-1">
                <p className="text-sm text-muted-foreground">
                  <span className="text-3xl font-semibold tracking-tight text-foreground">
                    {formatBytes(unsizedUsed)}
                  </span>{" "}
                  used
                </p>
                <p className="text-sm text-muted-foreground">
                  {stats.accounts.length === 1 ? "This account doesn't" : "None of these accounts"} report
                  {stats.accounts.length === 1 ? "" : "s"} a storage quota, so the pool&apos;s total size
                  isn&apos;t known.
                </p>
              </div>
            )}
          </CardContent>
        </Card>
      )}

      {can("providers.manage") && <IntegrityNotice accounts={new Map(stats.accounts.map((a) => [a.id, a.display_name]))} />}

      {can("settings.manage") &&
        (settings ? <SettingsCards settings={settings} onSaved={(s) => setData({ stats, settings: s })} /> : (
          <p className="text-sm text-muted-foreground">The storage settings couldn&apos;t be loaded.</p>
        ))}

      <div className="space-y-3">
        <h2 className="text-sm font-medium text-muted-foreground">Accounts</h2>
        {stats.accounts.length === 0 ? (
          <p className="text-sm text-muted-foreground">
            No accounts connected yet. Add one from the Providers page.
          </p>
        ) : (
          <div className="grid gap-3 sm:grid-cols-2">
            {stats.accounts.map((a) => (
              <AccountCard
                key={a.id}
                account={a}
                files={stats.content?.by_account.find((c) => c.account_id === a.id)?.files ?? 0}
                threshold={threshold}
                highlighted={hovered === a.id}
                onHover={setHovered}
              />
            ))}
          </div>
        )}
      </div>

      {!stats.content ? <p className="text-sm text-destructive">Couldn’t load what’s stored.</p>
        : stats.content.files + stats.content.trash.files + stats.content.versions.files + stats.content.waiting.files > 0 && <Stored content={stats.content} />}
      <LargestFiles files={stats.content?.largest ?? []} accounts={new Map(stats.accounts.map((a) => [a.id, a.display_name]))} />

      <UsageByUser />
    </div>
  );
}

/** Stored says what the pool's space is used for. */
function Stored({ content }: { content: PoolContent }) {
  const { can } = useAuth();
  const total = content.logical_bytes;
  const orphans = content.by_account.find((a) => a.account_id === null);
  return (
    <section className="space-y-3">
      <div>
        <h2 className="text-sm font-medium text-muted-foreground">What’s stored</h2>
        <p className="text-xs text-muted-foreground">
          Files uploaded to UniDisk or indexed from a provider. Anything else on the accounts isn’t included.
        </p>
      </div>
      <Card>
        <CardContent className="space-y-6 p-6">
          <p className="text-sm text-muted-foreground">
            <span className="text-3xl font-semibold tracking-tight text-foreground">{formatBytes(total)}</span>{" "}
            in {count(content.files, "file", "files")}
            {content.folders > 0 && <> and {count(content.folders, "folder", "folders")}</>}
          </p>
          <TypeList types={content.by_type} total={total} />
          {content.by_origin.discovered.files > 0 && (
            <div className="border-t pt-6"><OriginList origins={content.by_origin} total={total} /></div>
          )}
          {content.trash.files > 0 && (
            <p className="text-xs text-muted-foreground">
              Another {count(content.trash.files, "file", "files")} ({formatBytes(content.trash.bytes)}) in{" "}
              {can("files.delete")
                ? <Link to="/trash" state={can("files.all") ? "all" : undefined} className="underline underline-offset-4 hover:text-foreground">the recycle bin</Link>
                : "the recycle bin"}{" "}
              also {content.trash.files === 1 ? "takes" : "take"} up space.
            </p>
          )}
          {content.versions.files > 0 && (
            <p className="text-xs text-muted-foreground">
              {count(content.versions.files, "older version", "older versions")} of files{" "}
              {content.versions.files === 1 ? "takes" : "take"} up {formatBytes(content.versions.bytes)} more.
            </p>
          )}
          {content.waiting.files > 0 && (
            <p className="text-xs text-muted-foreground">
              {count(content.waiting.files, "file", "files")} sent for upload requests{" "}
              {content.waiting.files === 1 ? "waits" : "wait"} for review and {content.waiting.files === 1 ? "takes" : "take"} up{" "}
              {formatBytes(content.waiting.bytes)} more.
            </p>
          )}
          {orphans && (
            <p className="text-xs text-muted-foreground">
              {count(orphans.files, "file", "files")} ({formatBytes(orphans.bytes)}) can’t be opened: the account{" "}
              {orphans.files === 1 ? "it was" : "they were"} on is no longer connected.
            </p>
          )}
        </CardContent>
      </Card>
    </section>
  );
}

/** How many users are listed before "Show all". */
const TOP_USERS = 10;

/** UsageByUser says who the space goes to. */
function UsageByUser() {
  const { user } = useAuth();
  const [users, setUsers] = useState<UserTotal[] | null>(null);
  const [failed, setFailed] = useState(false);
  const [all, setAll] = useState(false);
  useEffect(() => {
    api.userStats().then(setUsers).catch(() => setFailed(true));
  }, []);

  const total = users?.reduce((n, u) => n + u.bytes, 0) ?? 0;
  return (
    <section className="space-y-3">
      <div>
        <h2 className="text-sm font-medium text-muted-foreground">Usage by user</h2>
        <p className="text-xs text-muted-foreground">
          What’s in each person’s own folders, whoever added it. Content indexed from providers isn’t counted.
        </p>
      </div>
      {failed ? <p className="text-sm text-destructive">Couldn’t load usage by user.</p> : !users ? <Skeleton className="h-40 rounded-xl" /> : (
        <div className="rounded-lg border">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>User</TableHead>
                <TableHead className="hidden w-24 text-right sm:table-cell">Files</TableHead>
                <TableHead className="w-28 text-right">Stored</TableHead>
                <TableHead className="hidden w-48 sm:table-cell">Share of the total</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {(all ? users : users.slice(0, TOP_USERS)).map((u) => {
                const pct = total > 0 ? (u.bytes / total) * 100 : 0;
                return (
                  <TableRow key={u.user_id}>
                    <TableCell className="font-medium [overflow-wrap:anywhere]">
                      {u.email}{" "}
                      {u.user_id === user?.id && <span className="ml-1 text-xs font-normal text-muted-foreground">(you)</span>}
                    </TableCell>
                    <TableCell className="hidden text-right tabular-nums text-muted-foreground sm:table-cell">{u.files.toLocaleString()}</TableCell>
                    <TableCell className="text-right tabular-nums">{formatBytes(u.bytes)}</TableCell>
                    <TableCell className="hidden sm:table-cell">
                      <span className="flex items-center gap-2.5">
                        <ShareBar pct={pct} />
                        <span className="w-10 text-right text-xs tabular-nums text-muted-foreground">{percent(pct)}</span>
                      </span>
                    </TableCell>
                  </TableRow>
                );
              })}
            </TableBody>
          </Table>
        </div>
      )}
      {users && users.length > TOP_USERS && (
        <Button variant="outline" size="sm" aria-expanded={all} onClick={() => setAll(!all)}>
          {all ? "Show fewer" : `Show all ${users.length} users`}
        </Button>
      )}
    </section>
  );
}

/**
 * PoolBar draws the pool as what it is: the accounts side by side, each
 * segment as wide as its quota and filled as far as it's used. Each
 * segment's details are in its accessible name and in the account list, so
 * the segments aren't separate tab stops.
 */
function PoolBar({
  accounts, threshold, hovered, onHover,
}: {
  accounts: AccountSummary[];
  threshold: number | null;
  hovered: number | null;
  onHover: (id: number | null) => void;
}) {
  const total = accounts.reduce((n, a) => n + a.quota_bytes, 0);
  // Dim the others only for an account that is in the bar.
  const active = accounts.some((a) => a.id === hovered) ? hovered : null;

  // Esc dismisses the tooltip (WCAG 1.4.13).
  useEffect(() => {
    if (hovered == null) return;
    const onKey = (e: KeyboardEvent) => e.key === "Escape" && onHover(null);
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [hovered, onHover]);

  let start = 0;
  return (
    <div
      className={cn("flex h-3 w-full", accounts.length > 40 ? "gap-px" : "gap-0.5")}
      onMouseLeave={() => onHover(null)}
    >
      {accounts.map((a, i) => {
        const share = a.quota_bytes / total;
        // Where the segment's middle sits, to keep its tooltip in the card.
        const mid = start + share / 2;
        start += share;
        const pct = pctOf(a);
        const state = fillState(pct, threshold);
        const stateText = STATE_LABEL[state] ? ` · ${STATE_LABEL[state].toLowerCase()}` : "";
        const detail = `${formatBytes(a.used_bytes)} of ${formatBytes(a.quota_bytes)} · ${Math.round(pct)}%${stateText}`;
        return (
          <div
            key={a.id}
            role="img"
            aria-label={`${a.display_name}: ${detail}`}
            className={cn(
              "relative h-full min-w-[3px] rounded-[3px] bg-secondary transition-opacity duration-200",
              active !== null && active !== a.id && "opacity-40",
            )}
            style={{ flexGrow: share, flexBasis: 0 }}
            onMouseEnter={() => onHover(a.id)}
          >
            <div className="h-full overflow-hidden rounded-[3px]">
              <div
                className={cn("animate-fill-in h-full", FILL[state])}
                style={{ width: `${Math.min(100, pct)}%`, animationDelay: `${Math.min(i * 70, 350)}ms` }}
              />
            </div>
            {hovered === a.id && (
              // Outer: position (its transform must not be animated, or a
              // centred tooltip slides sideways). Inner: the fade-in.
              <div
                aria-hidden
                className={cn(
                  "pointer-events-none absolute bottom-full z-10 mb-2 w-max max-w-56",
                  mid < 1 / 3 ? "left-0" : mid > 2 / 3 ? "right-0" : "left-1/2 -translate-x-1/2",
                )}
              >
                <div className="rounded-md border bg-popover px-2.5 py-1.5 text-xs text-popover-foreground shadow-md animate-in fade-in-0 duration-150 motion-safe:slide-in-from-bottom-1">
                  <p className="font-medium">{a.display_name}</p>
                  <p className="tabular-nums text-muted-foreground">{detail}</p>
                </div>
              </div>
            )}
          </div>
        );
      })}
    </div>
  );
}

function Key({ className, label }: { className: string; label: string }) {
  return (
    <span className="flex items-center gap-1.5">
      <span className={cn("h-2 w-2 rounded-[2px]", className)} />
      {label}
    </span>
  );
}

function AccountCard({
  account: a, files, threshold, highlighted, onHover,
}: {
  account: AccountSummary;
  files: number;
  threshold: number | null;
  highlighted: boolean;
  onHover: (id: number | null) => void;
}) {
  const limited = a.quota_bytes > 0;
  const pct = pctOf(a);
  const state = fillState(pct, threshold);
  const showTick = threshold != null && threshold < 100;
  return (
    <Card
      className={cn("transition-[border-color] duration-200", highlighted && "border-foreground/30")}
      onMouseEnter={() => onHover(a.id)}
      onMouseLeave={() => onHover(null)}
    >
      <CardContent className="space-y-3 p-4">
        <div className="flex items-center gap-3">
          <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-md bg-secondary">
            <HardDrive className="h-4 w-4" />
          </div>
          <div className="min-w-0 flex-1">
            <p className="truncate text-sm font-medium">{a.display_name}</p>
            <p className="text-xs text-muted-foreground">
              {providerTitle(a.provider)}
              {/* Not "0 files": the account may hold some that aren't indexed. */}
              {files > 0 && <> · {count(files, "file", "files")} in UniDisk</>}
            </p>
          </div>
          {limited && <StateBadge state={state} />}
        </div>
        {/* No bar without a quota: there's nothing to fill. */}
        {limited && (
          <div className="relative">
            <div className="h-2 w-full overflow-hidden rounded-full bg-secondary">
              <div
                className={cn("animate-fill-in h-full rounded-full", FILL[state])}
                style={{ width: `${Math.min(100, pct)}%` }}
              />
            </div>
            {showTick && (
              // The routing threshold: past this mark, new files go to other
              // accounts first.
              <span
                aria-hidden
                className="absolute -top-0.5 h-3 w-px bg-foreground/50"
                style={{ left: `calc(${threshold}% - 0.5px)` }}
              />
            )}
          </div>
        )}
        <p className="flex justify-between text-xs text-muted-foreground">
          <span className="tabular-nums">
            {formatBytes(a.used_bytes)} of {limited ? formatBytes(a.quota_bytes) : "unlimited"}
          </span>
          {limited && <span className="tabular-nums">{Math.round(pct)}%</span>}
        </p>
      </CardContent>
    </Card>
  );
}

function StateBadge({ state }: { state: FillState }) {
  if (state === "ok") return null;
  const full = state === "full";
  const Icon = full ? OctagonAlert : AlertTriangle;
  return (
    <span className="flex shrink-0 items-center gap-1 text-xs text-muted-foreground">
      <Icon className={cn("h-3.5 w-3.5", full ? "text-critical" : "text-warning")} />
      {STATE_LABEL[state]}
    </span>
  );
}

function PoolSkeleton() {
  return (
    <div className="space-y-8">
      <div className="space-y-2">
        <Skeleton className="h-7 w-48" />
        <Skeleton className="h-4 w-64" />
      </div>
      <Skeleton className="h-36 w-full rounded-xl" />
      <div className="grid gap-3 sm:grid-cols-2">
        {Array.from({ length: 4 }).map((_, i) => (
          <Skeleton key={i} className="h-28 rounded-xl" />
        ))}
      </div>
    </div>
  );
}

/**
 * StorageSettings is for people who manage settings but not the pool, whose
 * storage page is their own.
 */
export function StorageSettings() {
  const [settings, setSettings] = useState<Settings | null>(null);
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    api.getSettings().then(setSettings).catch(() => setFailed(true));
  }, []);
  if (failed) return <p className="text-sm text-destructive">Couldn’t load the storage settings.</p>;
  if (!settings) return <Skeleton className="h-36 rounded-xl" />;
  return (
    <SettingsCards settings={settings} onSaved={setSettings} />
  );
}

function SettingsCards({ settings, onSaved }: { settings: Settings; onSaved: (s: Settings) => void }) {
  return (
    <>
      <RoutingCard value={settings.fill_threshold_pct} onSaved={onSaved} />
      <VisibilityCard value={settings.default_upload_visibility} onSaved={onSaved} />
      <TrashCard days={settings.trash_retention_days} onSaved={onSaved} />
      <VersionsCard keep={settings.versions_keep} days={settings.versions_max_age_days} onSaved={onSaved} />
      <UploadsCard chunk={settings.upload_chunk_mb} hours={settings.upload_session_ttl_hours}
        perUser={settings.max_concurrent_uploads_per_user} onSaved={onSaved} />
      <ZipCard files={settings.zip_max_files} gb={settings.zip_max_gb} onSaved={onSaved} />
      <CompressionCard everything={settings.compression_auto} onSaved={onSaved} />
    </>
  );
}

/** CompressionCard sets what's compressed, and says what that saves. */
function CompressionCard({ everything, onSaved }: { everything: boolean; onSaved: (s: Settings) => void }) {
  const { can } = useAuth();
  const confirm = useConfirm();
  const mayLook = can("providers.manage");
  const [state, setState] = useState<Compression | null>(null);
  useEffect(() => {
    if (mayLook) api.compression().then(setState).catch(() => setState(null));
  }, [mayLook, everything]);
  useCompressionPolling(mayLook && (everything || !!state?.queued), api.compression, setState);

  async function choose(next: boolean) {
    if (next === everything) return;
    if (next && !(await confirm({
      title: "Compress all files?",
      description: "Every uploaded file that gets smaller is compressed in the background, now and in the future. "
        + "Each one is downloaded from its provider and uploaded again, so this can cause a lot of traffic. "
        + "Older backups of UniDisk’s data can’t open files that were compressed since, so make a new one regularly. "
        + "Turning it off later doesn’t undo what’s compressed by then.",
      confirmLabel: "Compress all",
    }))) return;
    try {
      onSaved(await api.updateSettings({ compression_auto: next }));
      toast.success(next ? "Files are compressed in the background" : "Only the files you choose are compressed");
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : "Could not save the setting");
    }
  }
  return (
    <Card>
      <CardHeader>
        <CardTitle className="text-base">Compression</CardTitle>
        <CardDescription>
          Compressed files take up less space at their provider. Downloads, previews and shares work as before.
          Photos, videos and archives are left alone, as they hardly get smaller.
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-3">
        <Select value={everything ? "all" : "chosen"} onValueChange={(v) => choose(v === "all")}>
          <SelectTrigger className="w-full sm:w-60" aria-label="What to compress"><SelectValue /></SelectTrigger>
          <SelectContent>
            <SelectItem value="chosen">Files and folders you choose</SelectItem>
            <SelectItem value="all">All files that get smaller</SelectItem>
          </SelectContent>
        </Select>
        {state && (state.files > 0 || state.queued > 0) ? <CompressionResult state={state} everything={everything} /> : !everything && mayLook && (
          <p className="text-xs text-muted-foreground">To compress something, choose Compress in its menu on the Files page.</p>
        )}
      </CardContent>
    </Card>
  );
}

const TRASH_DAYS = [7, 30, 90, 365];

/** TrashCard sets how long deleted items can be restored. */
function TrashCard({ days, onSaved }: { days: number; onSaved: (s: Settings) => void }) {
  const confirm = useConfirm();
  async function choose(value: string) {
    const next = Number(value);
    if (next === days) return;
    if (next === 0 && !(await confirm({
      title: "Turn off the recycle bin?",
      description: "Deleting will be permanent for everyone, right away. What’s in the bin now stays until its date, and can still be restored.",
      confirmLabel: "Turn off",
      destructive: true,
    }))) return;
    try {
      onSaved(await api.updateSettings({ trash_retention_days: next }));
      toast.success(next === 0 ? "The recycle bin is off" : `Deleted items are kept for ${next} days`);
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : "Could not save the setting");
    }
  }
  // The API takes any number of days.
  const choices = days === 0 || TRASH_DAYS.includes(days) ? TRASH_DAYS : [...TRASH_DAYS, days].sort((a, b) => a - b);
  return (
    <Card>
      <CardHeader>
        <CardTitle className="text-base">Recycle bin</CardTitle>
        <CardDescription>
          How long deleted files and folders can be restored. Until then they still take up space.
          A change applies to what’s deleted from now on.
        </CardDescription>
      </CardHeader>
      <CardContent>
        <Select value={String(days)} onValueChange={choose}>
          <SelectTrigger className="w-60 max-w-full" aria-label="Keep deleted items for"><SelectValue /></SelectTrigger>
          <SelectContent>
            {choices.map((d) => <SelectItem key={d} value={String(d)}>Keep for {count(d, "day", "days")}</SelectItem>)}
            <SelectItem value="0">Off: delete right away</SelectItem>
          </SelectContent>
        </Select>
      </CardContent>
    </Card>
  );
}

const VERSIONS_KEEP = [1, 5, 10, 20, 50];
const VERSIONS_DAYS = [30, 90, 365];

const withCurrent = (choices: number[], current: number) =>
  choices.includes(current) ? choices : [...choices, current].sort((a, b) => a - b);

/** VersionsCard sets how much of what files contained before is kept. */
function VersionsCard({ keep, days, onSaved }: { keep: number; days: number; onSaved: (s: Settings) => void }) {
  const confirm = useConfirm();
  async function save(change: Partial<Settings>, fewer: boolean, which: string, done: string) {
    if (fewer && !(await confirm({
      title: "Keep fewer older versions?",
      description: `${which} will be deleted for good within an hour, for everyone’s files. This can’t be undone.`,
      confirmLabel: "Keep fewer",
      destructive: true,
    }))) return;
    try {
      onSaved(await api.updateSettings(change));
      toast.success(done);
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : "Could not save the setting");
    }
  }
  function chooseKeep(n: number) {
    if (n === keep) return;
    const last = n === 1 ? "last version" : `last ${n} versions`;
    void save({ versions_keep: n }, n < keep, `All but the ${last} of each file`, `The ${last} of each file ${n === 1 ? "is" : "are"} kept`);
  }
  function chooseDays(n: number) {
    if (n === days) return;
    void save({ versions_max_age_days: n }, n > 0 && (days === 0 || n < days), `Versions replaced more than ${count(n, "day", "days")} ago`,
      n === 0 ? "Older versions are kept however old they are" : `Older versions are kept for ${count(n, "day", "days")}`);
  }
  return (
    <Card>
      <CardHeader>
        <CardTitle className="text-base">Older versions</CardTitle>
        <CardDescription>
          When a file gets new content, what it had is kept as a version that can be restored. Versions take up space too.
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-wrap gap-3">
        <Select value={String(keep)} onValueChange={(v) => chooseKeep(Number(v))}>
          <SelectTrigger className="w-60 max-w-full" aria-label="Older versions kept of each file"><SelectValue /></SelectTrigger>
          <SelectContent>
            {withCurrent(VERSIONS_KEEP, keep).map((n) => (
              <SelectItem key={n} value={String(n)}>{n === 1 ? "The last version" : `The last ${n} versions`}</SelectItem>
            ))}
          </SelectContent>
        </Select>
        <Select value={String(days)} onValueChange={(v) => chooseDays(Number(v))}>
          <SelectTrigger className="w-60 max-w-full" aria-label="Keep older versions for"><SelectValue /></SelectTrigger>
          <SelectContent>
            <SelectItem value="0">However old they are</SelectItem>
            {(days === 0 ? VERSIONS_DAYS : withCurrent(VERSIONS_DAYS, days)).map((d) => (
              <SelectItem key={d} value={String(d)}>For {count(d, "day", "days")} after being replaced</SelectItem>
            ))}
          </SelectContent>
        </Select>
      </CardContent>
    </Card>
  );
}

const CHUNK_MB = [8, 16, 32, 60];
/** The app sends one after another; this is for scripts and several windows. */
const UPLOADS_AT_ONCE = [1, 2, 4, 8, 16, 32];
const UPLOAD_HOURS = [6, 24, 72, 144];
const duration = (hours: number) => (hours % 24 === 0 ? count(hours / 24, "day", "days") : count(hours, "hour", "hours"));

/** UploadsCard sets how large files are sent, and how many a person can send at a time. */
function UploadsCard({ chunk, hours, perUser, onSaved }: { chunk: number; hours: number; perUser: number; onSaved: (s: Settings) => void }) {
  async function save(change: Partial<Settings>, done: string) {
    try {
      onSaved(await api.updateSettings(change));
      toast.success(done);
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : "Could not save the setting");
    }
  }
  return (
    <Card>
      <CardHeader>
        <CardTitle className="text-base">Uploads</CardTitle>
        <CardDescription>
          Large files are sent in parts, so an upload goes on after the connection breaks off. Smaller parts lose
          less then; larger ones are faster on a good connection. A proxy in front of UniDisk has to allow requests of that size.
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-wrap gap-3">
        <Select value={String(chunk)} onValueChange={(v) => Number(v) !== chunk && save({ upload_chunk_mb: Number(v) }, `Large files are sent in parts of ${v} MB`)}>
          <SelectTrigger className="w-60 max-w-full" aria-label="Size of the parts"><SelectValue /></SelectTrigger>
          <SelectContent>
            {withCurrent(CHUNK_MB, chunk).map((n) => <SelectItem key={n} value={String(n)}>Parts of {n} MB</SelectItem>)}
          </SelectContent>
        </Select>
        <Select value={String(hours)} onValueChange={(v) => Number(v) !== hours && save({ upload_session_ttl_hours: Number(v) }, `Interrupted uploads can go on for ${duration(Number(v))}`)}>
          <SelectTrigger className="w-60 max-w-full" aria-label="Interrupted uploads can go on for"><SelectValue /></SelectTrigger>
          <SelectContent>
            {withCurrent(UPLOAD_HOURS, hours).map((h) => <SelectItem key={h} value={String(h)}>Can go on for {duration(h)}</SelectItem>)}
          </SelectContent>
        </Select>
        <Select value={String(perUser)} onValueChange={(v) => Number(v) !== perUser && save({ max_concurrent_uploads_per_user: Number(v) }, `Each person can upload ${count(Number(v), "file", "files")} at a time`)}>
          <SelectTrigger className="w-60 max-w-full" aria-label="Uploads at a time for each person"><SelectValue /></SelectTrigger>
          <SelectContent>
            {withCurrent(UPLOADS_AT_ONCE, perUser).map((n) => <SelectItem key={n} value={String(n)}>{count(n, "upload", "uploads")} at a time each</SelectItem>)}
          </SelectContent>
        </Select>
      </CardContent>
    </Card>
  );
}

const ZIP_FILES = [1000, 10_000, 50_000, 100_000];
const ZIP_GB = [5, 20, 100, 500];

/** ZipCard sets how large a folder can be to be downloaded in one go. */
function ZipCard({ files, gb, onSaved }: { files: number; gb: number; onSaved: (s: Settings) => void }) {
  async function save(change: Partial<Settings>) {
    try {
      const s = await api.updateSettings(change);
      onSaved(s);
      toast.success(`Folders of up to ${s.zip_max_gb} GB can be downloaded`);
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : "Could not save the setting");
    }
  }
  return (
    <Card>
      <CardHeader>
        <CardTitle className="text-base">Folder downloads</CardTitle>
        <CardDescription>
          Folders are downloaded as a ZIP archive, which takes a connection to the storage for as long as it runs.
          Larger ones have to be downloaded folder by folder.
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-wrap gap-3">
        <Select value={String(gb)} onValueChange={(v) => Number(v) !== gb && save({ zip_max_gb: Number(v) })}>
          <SelectTrigger className="w-60 max-w-full" aria-label="Largest folder to download"><SelectValue /></SelectTrigger>
          <SelectContent>
            {withCurrent(ZIP_GB, gb).map((n) => <SelectItem key={n} value={String(n)}>Up to {n} GB</SelectItem>)}
          </SelectContent>
        </Select>
        <Select value={String(files)} onValueChange={(v) => Number(v) !== files && save({ zip_max_files: Number(v) })}>
          <SelectTrigger className="w-60 max-w-full" aria-label="Most files in a folder to download"><SelectValue /></SelectTrigger>
          <SelectContent>
            {withCurrent(ZIP_FILES, files).map((n) => <SelectItem key={n} value={String(n)}>Up to {n.toLocaleString("en")} files and folders</SelectItem>)}
          </SelectContent>
        </Select>
      </CardContent>
    </Card>
  );
}

// VisibilityCard sets which "who can see it" choice uploads start with.
function VisibilityCard({ value, onSaved }: {
  value: Settings["default_upload_visibility"];
  onSaved: (s: Settings) => void;
}) {
  async function choose(v: Settings["default_upload_visibility"]) {
    try {
      onSaved(await api.updateSettings({ default_upload_visibility: v }));
      toast.success(v === "private" ? "New files start private" : "New files start visible to everyone");
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : "Could not save the setting");
    }
  }
  return (
    <Card>
      <CardHeader>
        <CardTitle className="text-base">New files</CardTitle>
        <CardDescription>
          Who can see a new file or folder, unless the person adding it chooses otherwise.
          Inside a folder, it follows the folder.
        </CardDescription>
      </CardHeader>
      <CardContent>
        <Segmented
          label="Who can see new files"
          value={value}
          onChange={choose}
          options={[{ value: "private", label: "Only the uploader" }, { value: "everyone", label: "Everyone" }]}
        />
      </CardContent>
    </Card>
  );
}

// RoutingCard lets the user set the fill threshold that drives upload routing.
// It's rendered only once the saved value has loaded, so it starts from it
// and needs no syncing; after a save the parent's value matches its own.
function RoutingCard({ value, onSaved }: { value: number; onSaved: (s: Settings) => void }) {
  const [pct, setPct] = useState<number | null>(value);
  const [saved, setSaved] = useState(false);
  const [busy, setBusy] = useState(false);
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);

  useEffect(() => () => clearTimeout(timer.current), []);

  async function save() {
    if (pct == null) return;
    setBusy(true);
    setSaved(false);
    try {
      const s = await api.updateSettings({ fill_threshold_pct: pct });
      setSaved(true);
      clearTimeout(timer.current);
      timer.current = setTimeout(() => setSaved(false), 2500);
      setPct(s.fill_threshold_pct);
      onSaved(s);
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : "Could not save the threshold");
    } finally {
      setBusy(false);
    }
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle className="text-base">Routing</CardTitle>
        <CardDescription>
          New files are spread round-robin across accounts below the fill
          threshold. When every account is above it, the one with the most free
          space is used. The threshold is the mark on each account&apos;s bar.
        </CardDescription>
      </CardHeader>
      <CardContent>
        <div className="flex items-end gap-3">
          <div className="space-y-1.5">
            <label htmlFor="threshold" className="text-sm font-medium">
              Fill threshold
            </label>
            <div className="flex items-center gap-2">
              <Input
                id="threshold"
                type="number"
                min={1}
                max={100}
                className="w-24"
                value={pct ?? ""}
                onChange={(e) => setPct(e.target.value === "" ? null : Number(e.target.value))}
              />
              <span className="text-sm text-muted-foreground">% used</span>
            </div>
          </div>
          <Button onClick={save} disabled={busy || pct == null || pct === value}>
            {busy ? "Saving…" : "Save"}
          </Button>
          {/* The visible word stays while it fades out; the live region
              announces it once. */}
          <span
            aria-hidden
            className={cn(
              "pb-2 text-sm text-muted-foreground transition-opacity duration-300",
              saved ? "opacity-100" : "opacity-0",
            )}
          >
            Saved
          </span>
          <span className="sr-only" aria-live="polite">
            {saved ? "Saved" : ""}
          </span>
        </div>
      </CardContent>
    </Card>
  );
}
