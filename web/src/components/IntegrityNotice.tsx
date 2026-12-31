import { useCallback, useEffect, useState } from "react";
import { FileCheck, FileWarning, RefreshCw } from "lucide-react";
import { toast } from "sonner";
import { api, ApiError, type Integrity, type IntegrityProblem } from "@/lib/api";
import { cn, formatBytes } from "@/lib/utils";
import { count } from "@/components/StorageBreakdown";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import {
  Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";

/** How long to wait before asking whether a check is done: it can take a while. */
const POLL_FIRST_MS = 1500;
const POLL_LAST_MS = 30_000;

/**
 * IntegrityNotice says when files that UniDisk stored are missing at their
 * provider or were changed there. Usually there are none, and it shows nothing.
 */
export function IntegrityNotice({ accounts }: { accounts: Map<number, string> }) {
  const [state, setState] = useState<Integrity | null>(null);
  const [failed, setFailed] = useState(false);
  const [open, setOpen] = useState(false);
  const [checking, setChecking] = useState(false);
  const [result, setResult] = useState("");
  const load = useCallback(async () => {
    try {
      const s = await api.integrity();
      setState(s);
      setFailed(false);
      return s;
    } catch {
      setFailed(true);
      return null;
    }
  }, []);
  // One may be going on already.
  useEffect(() => { void load().then((s) => s?.checking && setChecking(true)); }, [load]);
  useEffect(() => {
    if (!checking) return;
    let timer: ReturnType<typeof setTimeout>;
    let wait = POLL_FIRST_MS;
    const ask = async () => {
      const s = await load();
      if (stopped) return;
      if (s && !s.checking) {
        setChecking(false);
        const names = s.unreachable.map((id) => accounts.get(id)).filter(Boolean).join(", ");
        setResult(names ? `Not all files could be checked. Couldn’t reach: ${names}.`
          : s.affected === 0 ? "Everything is back in place."
            : `Checked. ${count(s.affected, "file still has", "files still have")} a problem.`);
        return;
      }
      wait = Math.min(wait * 1.5, POLL_LAST_MS);
      timer = setTimeout(ask, wait);
    };
    let stopped = false;
    timer = setTimeout(ask, wait);
    return () => { stopped = true; clearTimeout(timer); };
    // eslint-disable-next-line react-hooks/exhaustive-deps -- the names don't change meanwhile
  }, [checking, load]);

  async function check() {
    setResult("");
    setChecking(true);
    try {
      await api.checkIntegrity();
    } catch (e) {
      setChecking(false);
      toast.error(e instanceof ApiError ? e.message : "Couldn’t start the check");
    }
  }

  if (!state) return failed ? <p className="text-sm text-destructive">Couldn’t load whether files are missing at a provider.</p> : null;
  if (state.affected === 0 && !open && !result) return null;
  const outcome = <p role="status" className="text-xs empty:sr-only">{result}</p>;
  const again = (
    <Button variant="outline" size="sm" onClick={check} disabled={checking}>
      <RefreshCw className={cn("h-4 w-4", checking && "animate-spin motion-reduce:animate-none")} aria-hidden />
      {checking ? "Checking…" : "Check again"}
    </Button>
  );
  return (
    <>
      <Card className={cn(state.affected > 0 && "border-warning/60")}>
        <CardContent className="flex flex-wrap items-center gap-x-4 gap-y-3 p-4">
          {state.affected > 0 ? <FileWarning className="h-5 w-5 shrink-0 text-warning" aria-hidden />
            : <FileCheck className="h-5 w-5 shrink-0 text-muted-foreground" aria-hidden />}
          <div className="min-w-0 flex-1 basis-64">
            {state.affected > 0 && (
              <>
                <p className="text-sm font-medium">
                  {count(state.affected, "file is", "files are")} not as UniDisk stored {state.affected === 1 ? "it" : "them"}
                </p>
                <p className="text-xs text-muted-foreground">
                  {state.affected === 1 ? "It was" : "They were"} deleted or changed directly at the storage provider.
                  {state.problems.length === 0 && " Someone who can see all files can look up which."}
                </p>
              </>
            )}
            {!open && outcome}
          </div>
          {state.affected === 0 ? null : state.problems.length > 0 ? <Button variant="outline" size="sm" onClick={() => setOpen(true)}>Show</Button> : again}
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
          {state.problems.length > 0 && (
            <ul aria-label="Files with a problem" className="max-h-[50vh] divide-y overflow-y-auto rounded-lg border">
              {state.problems.map((p, i) => <Problem key={i} problem={p} account={accounts.get(p.account_id)} />)}
            </ul>
          )}
          {state.affected > state.problems.length && (
            <p className="text-xs text-muted-foreground">
              And {(state.affected - state.problems.length).toLocaleString()} more.
            </p>
          )}
          {outcome}
          <div className="flex flex-wrap items-center justify-between gap-3">
            <p className="min-w-0 flex-1 basis-56 text-xs text-muted-foreground">
              Uploaded files are checked about once a month, less often if there are very many. {state.checked.toLocaleString()} of{" "}
              {state.objects.toLocaleString()} were checked so far.
            </p>
            {state.affected > 0 && again}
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
