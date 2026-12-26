import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { ArrowDownToLine, ArrowUpDown, Check, CircleAlert, FileUp, RotateCw, X } from "lucide-react";
import { toast } from "sonner";
import { api, ApiError, type Transfers, type UploadSession } from "@/lib/api";
import { useAuth } from "@/lib/auth";
import { fileIcon } from "@/lib/fileIcon";
import { formatAgo, formatUntil } from "@/lib/providers";
import { useUploads, type UploadJob } from "@/lib/uploads";
import { cn, formatBytes } from "@/lib/utils";
import { UploadBar, uploadState } from "@/components/UploadCard";
import { useConfirm } from "@/components/ConfirmDialog";
import { Button } from "@/components/ui/button";
import { Progress } from "@/components/ui/progress";
import { Skeleton } from "@/components/ui/skeleton";

const REFRESH = 5000;

/** TransfersPage lists what's being uploaded and downloaded, and what became of it. */
export function TransfersPage() {
  const { can } = useAuth();
  const confirm = useConfirm();
  const uploads = useUploads();
  const { jobs, finished } = uploads;
  const [server, setServer] = useState<Transfers | null>(null);
  const [error, setError] = useState("");
  const picker = useRef<HTMLInputElement>(null);
  const resuming = useRef<UploadSession | null>(null);

  const load = useCallback(() => api.transfers().then(
    (t) => { setServer(t); setError(""); },
    (e) => setError(e instanceof ApiError ? e.message : "Could not load the transfers"),
  ), []);
  useEffect(() => {
    void load();
    const timer = setInterval(() => { if (!document.hidden) void load(); }, REFRESH);
    return () => clearInterval(timer);
  }, [load, finished]);

  // What this window does is known better here.
  const mine = new Set(jobs.map((j) => j.session));
  const others = (server?.uploads ?? []).filter((u) => !mine.has(u.id));
  const elsewhere = others.filter((u) => u.status === "active" && u.sending);
  const interrupted = others.filter((u) => u.status === "active" && !elsewhere.includes(u));
  const ended = others.filter((u) => u.status !== "active");
  const downloads = server?.downloads ?? [];
  const running = jobs.filter((j) => j.status === "sending" || j.status === "waiting");
  const over = jobs.filter((j) => j.status === "done" || j.status === "failed").reverse();

  function choose(u: UploadSession) {
    resuming.current = u;
    picker.current?.click();
  }

  async function picked(file: File | undefined) {
    const u = resuming.current;
    if (!file || !u) return;
    if (file.size !== u.size_bytes) {
      toast.error("That’s another file", { description: `${u.name} has ${u.size_bytes.toLocaleString()} bytes, this one ${file.size.toLocaleString()}.` });
      return;
    }
    // Something else of the same size would end up as a mix of both.
    if (file.name !== u.name && !(await confirm({
      title: "Is it the same file?",
      description: `This one is called ${file.name}, and the upload ${u.name}. They have the same size, but if what’s in them differs, the result can’t be used.`,
      confirmLabel: "It’s the same",
    }))) return;
    uploads.resume(u, file);
  }

  async function giveUp(u: UploadSession) {
    if (!(await confirm({
      title: `Give up uploading ${u.name}?`, description: "What was sent so far is deleted.",
      confirmLabel: "Give up", destructive: true,
    }))) return;
    try {
      await api.cancelUpload(u.id);
    } catch (e) {
      if (!(e instanceof ApiError && e.status === 404)) toast.error(`Couldn’t cancel ${u.name}`, { description: e instanceof ApiError ? e.message : undefined });
    }
    await load();
  }

  const none = running.length + elsewhere.length + downloads.length + interrupted.length + over.length + ended.length === 0;
  return (
    <div className="space-y-6">
      <div>
        <h1 className="text-2xl font-semibold tracking-tight">Transfers</h1>
        <p className="text-sm text-muted-foreground">What’s being sent and received, and large uploads of the last 7 days.</p>
      </div>
      <input ref={picker} type="file" className="hidden" aria-label="The file to go on with"
        onChange={(e) => { void picked(e.target.files?.[0]); e.target.value = ""; }} />

      {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
      {none && (server || error) && !error && (
        <div className="flex flex-col items-center gap-3 rounded-lg border border-dashed px-4 py-16 text-center">
          <div className="flex h-12 w-12 items-center justify-center rounded-full bg-muted">
            <ArrowUpDown className="h-6 w-6 text-muted-foreground" />
          </div>
          <div>
            <p className="text-sm font-medium">Nothing on its way</p>
            <p className="text-sm text-muted-foreground">
              {can("files.upload") ? "Uploads and downloads show up here while they run." : "Downloads show up here while they run."}
            </p>
          </div>
        </div>
      )}
      {none && !server && !error && <Skeleton className="h-16 w-full" />}

      <Section title="Now" show={running.length + elsewhere.length + downloads.length > 0}>
        {running.map((j) => (
          <Row key={j.key} name={j.name} note={j.status === "waiting" ? `Waiting · ${formatBytes(j.total)}` : `${uploadState(j)} · ${formatBytes(j.loaded)} of ${formatBytes(j.total)}`}
            bar={j.status === "sending" && <UploadBar job={j} />}>
            <IconButton label={`Cancel uploading ${j.name}`} title="Cancel" icon={X} onClick={() => uploads.cancel(j.key)} />
          </Row>
        ))}
        {elsewhere.map((u) => (
          <Row key={u.id} name={u.name} note={`${u.busy ? "Being stored" : "Uploading from another window or program"} · ${progress(u.offset, u.size_bytes)}`}
            bar={<Progress value={(u.offset / u.size_bytes) * 100} indicatorClassName="bg-brand" aria-label={`Uploading ${u.name}`} />}>
            <IconButton label={`Cancel uploading ${u.name}`} title="Cancel" icon={X} onClick={() => giveUp(u)} />
          </Row>
        ))}
        {downloads.map((d) => (
          <Row key={`d${d.id}`} name={d.name} badge={<ArrowDownToLine className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-label="Download" />}
            note={`Downloading${d.api_key ? ` with the API key ${d.api_key}` : ""} · ${progress(d.sent_bytes, d.size_bytes)}`}
            bar={d.size_bytes > 0 && <Progress value={(d.sent_bytes / d.size_bytes) * 100} indicatorClassName="bg-brand" aria-label={`Downloading ${d.name}`} />} />
        ))}
      </Section>

      <Section title="Interrupted" show={interrupted.length > 0} hint="Choose the same file again, and only the rest is sent.">
        {interrupted.map((u) => (
          <Row key={u.id} name={u.name} note={<>{progress(u.offset, u.size_bytes)}{u.error && ` · ${u.error}`} · deleted {formatUntil(u.expires_at)}</>}
            bar={<Progress value={(u.offset / u.size_bytes) * 100} indicatorClassName="bg-muted-foreground" aria-label={`${u.name}, interrupted`} />}>
            <Button variant="outline" size="sm" className="h-10 sm:h-8" onClick={() => choose(u)} aria-label={`Go on with ${u.name}`}>
              <FileUp className="h-4 w-4" />
              Go on
            </Button>
            <IconButton label={`Give up ${u.name}`} title="Give up" icon={X} onClick={() => giveUp(u)} />
          </Row>
        ))}
      </Section>

      <Section title="Done" show={over.length + ended.length > 0}
        action={over.length > 0 && <Button variant="ghost" size="sm" onClick={uploads.clear}>Clear finished</Button>}>
        {over.map((j) => <Over key={j.key} name={j.name} job={j} onRetry={() => uploads.retry(j.key)} size={j.total} why={j.status === "failed" ? j.why : undefined} />)}
        {ended.map((u) => <Over key={u.id} name={u.name} size={u.size_bytes} at={u.updated_at} version={u.replaced} why={u.status === "failed" ? u.error || "Upload failed" : undefined} />)}
      </Section>
    </div>
  );
}

const progress = (done: number, size: number) =>
  size > 0 ? `${Math.min(100, Math.floor((done / size) * 100))}% · ${formatBytes(done)} of ${formatBytes(size)}` : formatBytes(done);

function Over({ name, size, at, why, version, job, onRetry }: {
  name: string; size: number; at?: string; why?: string; version?: boolean; job?: UploadJob; onRetry?: () => void;
}) {
  const what = version || job?.replaces != null ? "Uploaded as a new version" : "Uploaded";
  return (
    <Row name={name} note={
      <span className="flex items-start gap-1.5">
        {why ? <CircleAlert className="mt-px h-3.5 w-3.5 shrink-0 text-destructive" /> : <Check className="mt-px h-3.5 w-3.5 shrink-0 text-brand" />}
        <span>
          {why ? `Failed: ${why}` : `${what} · ${formatBytes(size)}`}
          {at && <span title={new Date(at).toLocaleString()}> · {formatAgo(at)}</span>}
        </span>
      </span>
    }>
      {why && onRetry && (
        <Button variant="outline" size="sm" className="h-10 sm:h-8" onClick={onRetry} aria-label={`Try ${name} again`}>
          <RotateCw className="h-4 w-4" />
          Try again
        </Button>
      )}
    </Row>
  );
}

function Section({ title, hint, show, action, children }: { title: string; hint?: string; show: boolean; action?: ReactNode; children: ReactNode }) {
  if (!show) return null;
  return (
    <section aria-label={title} className="space-y-2">
      <div className="flex min-h-9 items-center justify-between gap-3">
        <div>
          <h2 className="text-sm font-medium">{title}</h2>
          {hint && <p className="text-xs text-muted-foreground">{hint}</p>}
        </div>
        {action}
      </div>
      <ul className="divide-y rounded-lg border">{children}</ul>
    </section>
  );
}

function Row({ name, note, bar, badge, children }: { name: string; note: ReactNode; bar?: ReactNode; badge?: ReactNode; children?: ReactNode }) {
  const { Icon, tint } = fileIcon({ name, is_dir: false });
  return (
    <li className="flex items-center gap-3 px-4 py-3">
      <Icon className={cn("h-4 w-4 shrink-0", tint)} />
      <div className="min-w-0 flex-1 space-y-1.5">
        <p className="flex items-center gap-1.5 text-sm font-medium"><span className="truncate" title={name}>{name}</span>{badge}</p>
        {bar}
        <div className="text-xs tabular-nums text-muted-foreground [overflow-wrap:anywhere]">{note}</div>
      </div>
      {children && <div className="flex shrink-0 items-center gap-1">{children}</div>}
    </li>
  );
}

function IconButton({ icon: Icon, label, title, onClick }: { icon: typeof X; label: string; title: string; onClick: () => void }) {
  return (
    <Button variant="ghost" size="icon" className="h-10 w-10 text-muted-foreground sm:h-8 sm:w-8" title={title} aria-label={label} onClick={onClick}>
      <Icon className="h-4 w-4" />
    </Button>
  );
}
