import { useCallback, useEffect, useState } from "react";
import { useSearchParams } from "react-router";
import { HardDrive, Loader2, RefreshCw, ScanSearch, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { api, ApiError, type Account, type Scan } from "@/lib/api";
import { formatAgo, providerTitle } from "@/lib/providers";
import { formatBytes } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { AddProviderDialog } from "@/components/AddProviderDialog";
import { useConfirm } from "@/components/ConfirmDialog";

const SCAN_POLL_MS = 2000;

const isActive = (s?: Scan) => s?.status === "queued" || s?.status === "running";

export function ProvidersPage() {
  const confirm = useConfirm();
  const [accounts, setAccounts] = useState<Account[]>([]);
  // Providers offering the one-click OAuth flow (and so a Reconnect button).
  const [oauthProviders, setOauthProviders] = useState<Set<string>>(new Set());
  const [reconnecting, setReconnecting] = useState<number | null>(null);
  // Latest discovery scan per account id.
  const [scans, setScans] = useState<Record<number, Scan>>({});
  const [error, setError] = useState<string | null>(null);
  const [params, setParams] = useSearchParams();

  const loadScans = useCallback(() => {
    api
      .scans()
      .then((list) => setScans(Object.fromEntries(list.map((s) => [s.account_id, s]))))
      .catch(() => {
        // Status is secondary on this page; keep the last known values.
      });
  }, []);

  const load = useCallback(() => {
    api.accounts().then(setAccounts).catch((e) => setError(String(e.message ?? e)));
    loadScans();
  }, [loadScans]);

  useEffect(load, [load]);
  useEffect(() => {
    api
      .providers()
      .then((ps) => setOauthProviders(new Set(ps.filter((p) => p.oauth).map((p) => p.name))))
      .catch(() => setOauthProviders(new Set()));
  }, []);

  // Poll while any scan is in progress, so progress and completion show up
  // without a reload. Stops by itself once every scan has finished.
  const scanning = Object.values(scans).some(isActive);
  useEffect(() => {
    if (!scanning) return;
    const t = setTimeout(loadScans, SCAN_POLL_MS);
    return () => clearTimeout(t);
  }, [scanning, scans, loadScans]);

  // Surface the OAuth callback result (left in the URL) as a toast, then clear it.
  const connected = params.get("connected");
  const reconnected = params.get("reconnected");
  const oauthError = params.get("error");
  useEffect(() => {
    if (connected) toast.success(`Connected ${connected}. Indexing its existing files…`);
    if (reconnected) toast.success(`Reconnected ${reconnected}`);
    if (oauthError === "different_account") {
      toast.error("Reconnect failed: you signed in to a different account than the one being reconnected.");
    } else if (oauthError) {
      toast.error(`Connection failed: ${oauthError.replace(/_/g, " ")}`);
    }
    if (connected || reconnected || oauthError) setParams({}, { replace: true });
  }, [connected, reconnected, oauthError, setParams]);

  async function reconnect(a: Account) {
    setReconnecting(a.id);
    try {
      const { url } = await api.oauthStart(a.provider, a.id);
      window.location.href = url;
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : "Could not start reconnection");
      setReconnecting(null);
    }
  }

  async function scan(a: Account) {
    try {
      const sc = await api.startScan(a.id);
      setScans((prev) => ({ ...prev, [a.id]: sc }));
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : "Could not start the scan");
    }
  }

  async function remove(id: number) {
    const ok = await confirm({
      title: "Disconnect this account?",
      description:
        "Files uploaded to it through UniDisk become unavailable in the pool, and its indexed files are removed from UniDisk. Nothing is deleted in the provider.",
      confirmLabel: "Disconnect",
      destructive: true,
    });
    if (!ok) return;
    try {
      await api.deleteAccount(id);
      toast.success("Account disconnected");
      load();
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : "Could not disconnect");
    }
  }

  return (
    <div className="space-y-6">
      <div className="flex items-center justify-between">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight">Providers</h1>
          <p className="text-sm text-muted-foreground">
            Connected storage accounts that make up your pool. Files already in an account
            are visible only to admins until you share its folder in Files.
          </p>
        </div>
        <AddProviderDialog onAdded={load} />
      </div>

      {error && <p className="text-sm text-destructive">{error}</p>}

      {accounts.length === 0 ? (
        <Card>
          <CardContent className="flex flex-col items-center gap-2 py-12 text-center">
            <HardDrive className="h-8 w-8 text-muted-foreground" />
            <p className="text-sm font-medium">No providers connected</p>
            <p className="text-sm text-muted-foreground">
              Add a provider to start building your storage pool.
            </p>
          </CardContent>
        </Card>
      ) : (
        <div className="grid grid-cols-[minmax(0,1fr)] gap-3">
          {/* minmax(0,1fr): long status lines truncate instead of widening the cards. */}
          {accounts.map((a, i) => {
            const sc = scans[a.id];
            const needsReconnect = a.status !== "active";
            return (
              <Card key={a.id} className="animate-row-in" style={{ animationDelay: `${Math.min(i * 40, 200)}ms` }}>
                <CardContent className="flex flex-col gap-3 p-4 sm:flex-row sm:items-center sm:justify-between sm:gap-4">
                  <div className="flex min-w-0 items-center gap-3">
                    <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-md bg-secondary">
                      <HardDrive className="h-4 w-4" />
                    </div>
                    <div className="min-w-0">
                      <p className="text-sm font-medium [overflow-wrap:anywhere]">{a.display_name}</p>
                      <p className="text-xs text-muted-foreground">
                        {providerTitle(a.provider)} · {formatBytes(a.used_bytes)} of{" "}
                        {a.quota_bytes > 0 ? formatBytes(a.quota_bytes) : "unlimited"} ·{" "}
                        <span className={a.status === "active" ? "text-foreground" : "text-destructive"}>
                          {a.status === "error" ? "needs reconnection" : a.status}
                        </span>
                      </p>
                      <ScanLine scan={sc} />
                    </div>
                  </div>
                  <div className="flex shrink-0 items-center gap-1 self-end sm:self-auto">
                    {needsReconnect && oauthProviders.has(a.provider) && (
                      <Button
                        variant="outline"
                        size="sm"
                        onClick={() => reconnect(a)}
                        disabled={reconnecting === a.id}
                      >
                        <RefreshCw className="mr-1.5 h-3.5 w-3.5" />
                        Reconnect
                      </Button>
                    )}
                    {!needsReconnect && (
                      <Button
                        variant="ghost"
                        size="sm"
                        onClick={() => scan(a)}
                        disabled={isActive(sc)}
                        title="Index the files already stored in this account"
                      >
                        <ScanSearch className="mr-1.5 h-3.5 w-3.5" />
                        {sc ? "Rescan" : "Scan"}
                      </Button>
                    )}
                    <Button variant="ghost" size="icon" onClick={() => remove(a.id)} title="Disconnect" aria-label={`Disconnect ${a.display_name}`}>
                      <Trash2 className="h-4 w-4" />
                    </Button>
                  </div>
                </CardContent>
              </Card>
            );
          })}
        </div>
      )}
    </div>
  );
}

/** ScanLine summarises an account's latest discovery scan in one line. */
function ScanLine({ scan }: { scan?: Scan }) {
  if (!scan) return null;
  const items = scan.items_seen.toLocaleString();
  if (scan.status === "queued" || scan.status === "running") {
    const folders =
      scan.folders_total > 1
        ? ` · ${scan.folders_done.toLocaleString()} of ${scan.folders_total.toLocaleString()} folders`
        : "";
    return (
      <p className="mt-0.5 flex items-center gap-1.5 text-xs text-muted-foreground" role="status">
        <Loader2 className="h-3 w-3 animate-spin" />
        {scan.status === "queued" ? "Waiting to index…" : `Indexing… ${items} items${folders}`}
      </p>
    );
  }
  if (scan.status === "failed") {
    return (
      // Touch has no hover title: show up to two lines on phones.
      <p className="mt-0.5 line-clamp-2 break-words text-xs text-destructive sm:line-clamp-none sm:truncate" role="status" title={scan.error}>
        Indexing failed: {scan.error ?? "unknown error"}
      </p>
    );
  }
  return (
    <p className="mt-0.5 text-xs text-muted-foreground" role="status">
      Indexed {items} items · {formatAgo(scan.finished_at)}
    </p>
  );
}
