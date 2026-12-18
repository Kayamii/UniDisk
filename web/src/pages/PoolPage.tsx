import { useEffect, useState } from "react";
import { AlertTriangle, HardDrive, OctagonAlert } from "lucide-react";
import { api, type AccountSummary, type PoolStats } from "@/lib/api";
import { useAuth } from "@/lib/auth";
import { providerTitle } from "@/lib/providers";
import { cn, formatBytes } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";

// An account this full is about to run out, whatever the threshold.
const CRITICAL_PCT = 95;

type FillState = "ok" | "above" | "full";

function fillState(pct: number, threshold: number): FillState {
  if (pct >= CRITICAL_PCT) return "full";
  if (pct >= threshold) return "above";
  return "ok";
}

const FILL: Record<FillState, string> = {
  ok: "bg-brand",
  above: "bg-warning",
  full: "bg-critical",
};

function pctOf(a: AccountSummary) {
  return a.quota_bytes > 0 ? Math.min(100, (a.used_bytes / a.quota_bytes) * 100) : 0;
}

export function PoolPage() {
  const { can } = useAuth();
  const [stats, setStats] = useState<PoolStats | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [threshold, setThreshold] = useState(80);
  // The account under the pointer, highlighted in both the bar and the list.
  const [hovered, setHovered] = useState<number | null>(null);

  useEffect(() => {
    api.stats().then(setStats).catch((e) => setError(String(e.message ?? e)));
    api.getSettings().then((s) => setThreshold(s.fill_threshold_pct)).catch(() => {});
  }, []);

  if (error) return <p className="text-sm text-destructive">{error}</p>;
  if (!stats) return <PoolSkeleton />;

  const sized = stats.accounts.filter((a) => a.quota_bytes > 0);
  const unlimited = stats.accounts.length - sized.length;

  return (
    <div className="space-y-8">
      <div>
        <h1 className="text-2xl font-semibold tracking-tight">Storage Pool</h1>
        <p className="text-sm text-muted-foreground">
          Aggregated capacity across {stats.account_count}{" "}
          {stats.account_count === 1 ? "account" : "accounts"}.
        </p>
      </div>

      <Card>
        <CardContent className="space-y-5 p-6">
          <div className="flex flex-wrap items-baseline justify-between gap-x-6 gap-y-1">
            <p className="text-sm text-muted-foreground">
              <span className="text-3xl font-semibold tracking-tight text-foreground">
                {formatBytes(stats.used_bytes)}
              </span>{" "}
              used of {formatBytes(stats.total_bytes)}
            </p>
            <p className="text-sm text-muted-foreground">
              <span className="font-medium text-foreground">{formatBytes(stats.available_bytes)}</span> free
            </p>
          </div>

          {sized.length > 0 ? (
            <PoolBar accounts={sized} threshold={threshold} hovered={hovered} onHover={setHovered} />
          ) : (
            <div className="h-3 rounded-full bg-secondary" />
          )}

          <div className="flex flex-wrap items-center gap-x-5 gap-y-2 text-xs text-muted-foreground">
            <Key className="bg-brand" label="Has room" />
            <Key className="bg-warning" label={`Above ${threshold}% — new files go elsewhere`} />
            <Key className="bg-critical" label={`Over ${CRITICAL_PCT}% — almost full`} />
            {unlimited > 0 && (
              <span>
                {unlimited} {unlimited === 1 ? "account reports" : "accounts report"} no quota and {unlimited === 1 ? "isn't" : "aren't"} shown
              </span>
            )}
          </div>
        </CardContent>
      </Card>

      {can("settings.manage") && <RoutingCard value={threshold} onSaved={setThreshold} />}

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
                threshold={threshold}
                highlighted={hovered === a.id}
                dimmed={hovered !== null && hovered !== a.id}
                onHover={setHovered}
              />
            ))}
          </div>
        )}
      </div>
    </div>
  );
}

/**
 * PoolBar draws the pool as what it is: the accounts side by side, each
 * segment as wide as its quota and filled as far as it's used.
 */
function PoolBar({
  accounts, threshold, hovered, onHover,
}: {
  accounts: AccountSummary[];
  threshold: number;
  hovered: number | null;
  onHover: (id: number | null) => void;
}) {
  return (
    <div className="flex h-3 w-full gap-0.5" onMouseLeave={() => onHover(null)}>
      {accounts.map((a, i) => {
        const pct = pctOf(a);
        const state = fillState(pct, threshold);
        return (
          <div
            key={a.id}
            tabIndex={0}
            role="img"
            aria-label={`${a.display_name}: ${formatBytes(a.used_bytes)} of ${formatBytes(a.quota_bytes)} used (${Math.round(pct)}%)`}
            className={cn(
              "group relative h-full min-w-1.5 rounded-[3px] bg-secondary outline-none transition-opacity duration-200 focus-visible:ring-1 focus-visible:ring-ring",
              hovered !== null && hovered !== a.id && "opacity-40",
            )}
            style={{ flexGrow: a.quota_bytes, flexBasis: 0 }}
            onMouseEnter={() => onHover(a.id)}
            onFocus={() => onHover(a.id)}
            onBlur={() => onHover(null)}
          >
            <div className="h-full overflow-hidden rounded-[3px]">
              <div
                className={cn("animate-fill-in h-full", FILL[state])}
                style={{ width: `${pct}%`, animationDelay: `${Math.min(i * 70, 350)}ms` }}
              />
            </div>
            <div
              role="tooltip"
              className="pointer-events-none absolute bottom-full left-1/2 z-10 mb-2 w-max max-w-56 -translate-x-1/2 translate-y-1 rounded-md border bg-popover px-2.5 py-1.5 text-xs text-popover-foreground opacity-0 shadow-md transition-[opacity,transform] duration-150 ease-out group-hover:translate-y-0 group-hover:opacity-100 group-focus-visible:translate-y-0 group-focus-visible:opacity-100"
            >
              <p className="font-medium">{a.display_name}</p>
              <p className="tabular-nums text-muted-foreground">
                {formatBytes(a.used_bytes)} of {formatBytes(a.quota_bytes)} · {Math.round(pct)}%
              </p>
            </div>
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
  account: a, threshold, highlighted, dimmed, onHover,
}: {
  account: AccountSummary;
  threshold: number;
  highlighted: boolean;
  dimmed: boolean;
  onHover: (id: number | null) => void;
}) {
  const limited = a.quota_bytes > 0;
  const pct = pctOf(a);
  const state = fillState(pct, threshold);
  return (
    <Card
      className={cn(
        "transition-[opacity,border-color] duration-200",
        highlighted && "border-foreground/25",
        dimmed && "opacity-60",
      )}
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
            <p className="text-xs text-muted-foreground">{providerTitle(a.provider)}</p>
          </div>
          {limited && <StateBadge state={state} />}
        </div>
        <div className="relative">
          <div className="h-2 w-full overflow-hidden rounded-full bg-secondary">
            {limited && (
              <div className={cn("animate-fill-in h-full rounded-full", FILL[state])} style={{ width: `${pct}%` }} />
            )}
          </div>
          {limited && (
            // The routing threshold: past this mark, new files go elsewhere.
            <span
              aria-hidden
              className="absolute -top-0.5 h-3 w-px bg-foreground/50"
              style={{ left: `${threshold}%` }}
            />
          )}
        </div>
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
      {full ? "Almost full" : "Above threshold"}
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
      <Skeleton className="h-40 w-full rounded-xl" />
      <div className="grid gap-3 sm:grid-cols-2">
        {Array.from({ length: 4 }).map((_, i) => (
          <Skeleton key={i} className="h-28 rounded-xl" />
        ))}
      </div>
    </div>
  );
}

// RoutingCard lets the user set the fill threshold that drives upload routing.
function RoutingCard({ value, onSaved }: { value: number; onSaved: (pct: number) => void }) {
  const [pct, setPct] = useState<number | null>(value);
  const [saved, setSaved] = useState(false);
  const [busy, setBusy] = useState(false);

  useEffect(() => setPct(value), [value]);

  async function save() {
    if (pct == null) return;
    setBusy(true);
    setSaved(false);
    try {
      const s = await api.updateSettings({ fill_threshold_pct: pct });
      setPct(s.fill_threshold_pct);
      onSaved(s.fill_threshold_pct);
      setSaved(true);
      setTimeout(() => setSaved(false), 2500);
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
          <Button onClick={save} disabled={busy || pct == null}>
            {busy ? "Saving…" : "Save"}
          </Button>
          <span
            className={cn(
              "pb-2 text-sm text-muted-foreground transition-opacity duration-300",
              saved ? "opacity-100" : "opacity-0",
            )}
            aria-live="polite"
          >
            {saved ? "Saved" : ""}
          </span>
        </div>
      </CardContent>
    </Card>
  );
}
