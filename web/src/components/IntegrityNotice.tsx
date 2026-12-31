import { useCallback, useEffect, useState } from "react";
import { FileWarning, RefreshCw } from "lucide-react";
import { toast } from "sonner";
import { api, ApiError, type Integrity, type IntegrityProblem } from "@/lib/api";
import { cn, formatBytes } from "@/lib/utils";
import { count } from "@/components/StorageBreakdown";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import {
  Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";

const POLL_MS = 2000;

/**
 * IntegrityNotice says when files that UniDisk stored are missing at their
 * provider or were changed there. Usually there are none, and it shows nothing.
 */
export function IntegrityNotice({ accounts }: { accounts: Map<number, string> }) {
  const [state, setState] = useState<Integrity | null>(null);
  const [open, setOpen] = useState(false);
  const [asking, setAsking] = useState(false);
  const load = useCallback(() => api.integrity().then(setState).catch(() => {}), []);
  useEffect(() => { void load(); }, [load]);
  const checking = asking || !!state?.checking;
  useEffect(() => {
    if (!state?.checking) return;
    const timer = setInterval(load, POLL_MS);
    return () => clearInterval(timer);
  }, [state?.checking, load]);

  async function check() {
    setAsking(true);
    try {
      await api.checkIntegrity();
      await load();
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : "Couldn’t start the check");
    }
    setAsking(false);
  }

  if (!state || (state.affected === 0 && !open)) return null;
  const again = (
    <Button variant="outline" size="sm" onClick={check} disabled={checking}>
      <RefreshCw className={cn("h-4 w-4", checking && "animate-spin motion-reduce:animate-none")} aria-hidden />
      {checking ? "Checking…" : "Check again"}
    </Button>
  );
  return (
    <>
      <Card className="border-warning/60">
        <CardContent className="flex flex-wrap items-center gap-x-4 gap-y-3 p-4">
          <FileWarning className="h-5 w-5 shrink-0 text-warning" aria-hidden />
          <div className="min-w-0 flex-1 basis-64">
            <p className="text-sm font-medium">
              {count(state.affected, "file is", "files are")} not as UniDisk stored {state.affected === 1 ? "it" : "them"}
            </p>
            <p className="text-xs text-muted-foreground">
              {state.affected === 1 ? "It was" : "They were"} deleted or changed directly at the storage provider.
              {state.problems.length === 0 && state.affected > 0 && " Someone who can see all files can look up which."}
            </p>
          </div>
          {state.problems.length > 0 ? <Button variant="outline" size="sm" onClick={() => setOpen(true)}>Show</Button> : again}
        </CardContent>
      </Card>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="max-w-lg">
          <DialogHeader>
            <DialogTitle>Missing or changed files</DialogTitle>
            <DialogDescription>
              Look in the recycle bin of the storage provider: a file that’s put back there works here again.
              What can’t be brought back can be deleted in UniDisk.
            </DialogDescription>
          </DialogHeader>
          {state.problems.length === 0 ? (
            <p role="status" className="rounded-lg border px-4 py-6 text-center text-sm">Everything is back in place.</p>
          ) : (
            <ul aria-label="Files with a problem" className="max-h-[50vh] divide-y overflow-y-auto rounded-lg border">
              {state.problems.map((p, i) => <Problem key={i} problem={p} account={accounts.get(p.account_id)} />)}
            </ul>
          )}
          {state.affected > state.problems.length && (
            <p className="text-xs text-muted-foreground">
              And {(state.affected - state.problems.length).toLocaleString()} more.
            </p>
          )}
          <div className="flex flex-wrap items-center justify-between gap-3">
            <p className="min-w-0 flex-1 basis-56 text-xs text-muted-foreground">
              Uploaded files are checked about once a month, a part of them every hour. {state.checked.toLocaleString()} of{" "}
              {state.objects.toLocaleString()} were checked so far.
            </p>
            {again}
          </div>
        </DialogContent>
      </Dialog>
    </>
  );
}

function Problem({ problem: p, account }: { problem: IntegrityProblem; account?: string }) {
  const where = [
    p.file_id == null ? "Waits for review" : p.in_trash ? "In the recycle bin" : p.folder && `In ${p.folder}`,
    p.owner,
    account,
    formatBytes(p.size_bytes),
  ].filter(Boolean).join(" · ");
  return (
    <li className="flex items-start gap-3 px-4 py-3">
      <div className="min-w-0 flex-1 [overflow-wrap:anywhere]">
        <p className="text-sm">{p.name}{p.old_version && <span className="text-muted-foreground"> (older version)</span>}</p>
        <p className="text-xs text-muted-foreground">{where}</p>
      </div>
      <span className="shrink-0 rounded-full border px-2 py-0.5 text-xs">{p.status === "missing" ? "Missing" : "Changed"}</span>
    </li>
  );
}
