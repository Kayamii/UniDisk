import { useEffect, useRef, useState } from "react";
import { Loader2 } from "lucide-react";
import { api, ApiError, type Compression, type CompressionSkip, type FileNode } from "@/lib/api";
import { formatBytes } from "@/lib/utils";
import { count } from "@/components/StorageBreakdown";
import { Button } from "@/components/ui/button";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";
import { percent } from "@/components/ui/share-bar";
import { Skeleton } from "@/components/ui/skeleton";

/** How long to wait before asking how far it is. */
const POLL_FIRST_MS = 1500;
const POLL_LAST_MS = 30_000;

const FILE_SKIPPED: Record<CompressionSkip, string> = {
  type: "This kind of file is compressed already, so there’s nothing to gain.",
  small: "Files under 1 MB aren’t compressed: it would hardly save anything.",
  no_gain: "It was tried, but the file hardly gets smaller. It’s stored as it is.",
  no_space: "There isn’t enough free space for it, on UniDisk’s own disk or in the storage account. The file is stored as it is.",
  problem: "It’s missing at its provider or was changed there. The Storage Pool page says more.",
  failed: "It couldn’t be compressed, even after several tries. The file is stored as it is, and nothing is lost.",
};
const FOLDER_SKIPPED: Record<CompressionSkip, (n: number) => string> = {
  type: (n) => `${count(n, "is", "are")} of a kind that’s compressed already, such as photos, videos and archives`,
  small: (n) => `${count(n, "is", "are")} smaller than 1 MB`,
  no_gain: (n) => `${count(n, "hardly gets", "hardly get")} smaller`,
  no_space: (n) => `${count(n, "doesn’t", "don’t")} fit in the free space, on UniDisk’s own disk or in the storage account`,
  problem: (n) => `${count(n, "is", "are")} missing at the provider or changed there: see the Storage Pool page`,
  failed: (n) => `${n.toLocaleString()} couldn’t be compressed, even after several tries`,
};
const SKIPS = Object.keys(FILE_SKIPPED) as CompressionSkip[];
/** Those that may work out when it's asked for again. */
const AGAIN: CompressionSkip[] = ["no_space", "problem", "failed"];

/** useCompressionPolling asks again and again while active, less and less often. */
export function useCompressionPolling(active: boolean, load: () => Promise<Compression>, onLoaded: (c: Compression) => void) {
  const latest = useRef({ load, onLoaded });
  useEffect(() => { latest.current = { load, onLoaded }; });
  useEffect(() => {
    if (!active) return;
    let wait = POLL_FIRST_MS;
    let stopped = false;
    const ask = async () => {
      const c = await latest.current.load().catch(() => null);
      if (stopped) return;
      if (c) latest.current.onLoaded(c);
      wait = Math.min(wait * 1.5, POLL_LAST_MS);
      timer = setTimeout(ask, wait);
    };
    let timer = setTimeout(ask, wait);
    return () => { stopped = true; clearTimeout(timer); };
  }, [active]);
}

/** CompressionResult says what compression saves, and what still waits. If everything is compressed, files are only queued one by one. */
export function CompressionResult({ state: s, single, everything }: { state: Compression; single?: boolean; everything?: boolean }) {
  const saved = s.original_bytes - s.stored_bytes;
  return (
    <div className="space-y-1 text-sm">
      {s.files > 0 && (
        <p>
          <span className="font-medium">{formatBytes(saved)} saved</span>
          <span className="text-muted-foreground">
            {": "}{single ? "it takes" : `${count(s.files, "file takes", "files take")}`} up {formatBytes(s.stored_bytes)} instead of{" "}
            {formatBytes(s.original_bytes)} ({percent((saved / Math.max(1, s.original_bytes)) * 100)} less).
          </span>
        </p>
      )}
      {s.queued > 0 && (
        <p className="flex items-start gap-2 text-muted-foreground">
          {!s.no_space && s.failing < s.queued && <Loader2 className="mt-0.5 h-4 w-4 shrink-0 animate-spin motion-reduce:animate-none" />}
          <span>
            {s.no_space ? "Waiting for free space on UniDisk’s own disk."
              : s.failing >= s.queued ? `${single ? "That didn’t work just now." : `${count(s.queued, "file", "files")} didn’t work just now.`} It’s tried again within about an hour.`
                : everything ? "Working through all files in the background."
                  : single ? "Being compressed in the background. You can close this."
                  : `${count(s.queued, "file", "files")} (${formatBytes(s.queued_bytes)}) to go, in the background.`}
          </span>
        </p>
      )}
    </div>
  );
}

/** CompressDialog compresses a file, or everything in a folder, and shows what that saves. */
export function CompressDialog({ file, onClose }: { file: FileNode; onClose: () => void }) {
  const [state, setState] = useState<Compression | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [asked, setAsked] = useState(false);

  useEffect(() => {
    api.fileCompression(file.id).then(setState)
      .catch((e) => setError(e instanceof ApiError ? e.message : "Couldn’t load what’s compressed."));
  }, [file.id]);

  const working = !!state && state.queued > 0;
  useCompressionPolling(working, () => api.fileCompression(file.id), setState);

  async function run(action: () => Promise<Compression>, failed: string) {
    setBusy(true);
    setError(null);
    try {
      setState(await action());
    } catch (e) {
      setError(e instanceof ApiError ? e.message : failed);
    }
    setBusy(false);
  }

  const skipped = state ? SKIPS.filter((k) => state.skipped?.[k]) : [];
  // Asking again helps a folder, which may have new files, or after a failure.
  const useful = !!state && !working && (file.is_dir || (state.files === 0 && (skipped.length === 0 || AGAIN.includes(skipped[0]))));
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle className="pr-6 [overflow-wrap:anywhere]">Compress “{file.name}”</DialogTitle>
          <DialogDescription>
            {file.is_dir ? "The files in it take" : "The file takes"} up less space at the provider. Downloads, previews and shares work as before.
          </DialogDescription>
        </DialogHeader>
        {!state && !error && <Skeleton className="h-10" />}
        {state && (
          <div className="space-y-3" role="status">
            {(state.files > 0 || working) && <CompressionResult state={state} single={!file.is_dir} />}
            {!file.is_dir && skipped.map((k) => <p key={k} className="text-sm text-muted-foreground">{FILE_SKIPPED[k]}</p>)}
            {asked && !busy && !working && state.files === 0 && skipped.length === 0 && (
              <p className="text-sm text-muted-foreground">There’s nothing to compress.</p>
            )}
            {file.is_dir && skipped.length > 0 && (
              <div className="text-sm text-muted-foreground">
                <p>Left as they are:</p>
                <ul className="list-disc pl-5">
                  {skipped.map((k) => <li key={k}>{FOLDER_SKIPPED[k](state.skipped![k]!)}</li>)}
                </ul>
              </div>
            )}
          </div>
        )}
        {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
        <DialogFooter className="gap-2 sm:gap-0">
          <Button variant="outline" onClick={onClose}>Close</Button>
          {working && (
            <Button variant="outline" disabled={busy} onClick={() => run(() => api.stopCompressing(file.id), "Couldn’t stop it.")}>
              Stop
            </Button>
          )}
          {useful && (
            <Button disabled={busy} onClick={() => { setAsked(true); void run(() => api.compress(file.id), "Couldn’t start compressing."); }}>
              {skipped.some((k) => AGAIN.includes(k)) ? "Try again" : "Compress"}
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
