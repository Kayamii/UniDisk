import { useEffect, useRef, useState } from "react";
import { Check, Copy, Inbox, ListChecks, LockKeyhole, Pencil, X } from "lucide-react";
import { toast } from "sonner";
import { api, ApiError, type UploadRequest } from "@/lib/api";
import { moment, useCopyLink } from "@/lib/links";
import { formatAgo } from "@/lib/providers";
import { requestState } from "@/lib/requests";
import { cn } from "@/lib/utils";
import { useConfirm } from "@/components/ConfirmDialog";
import { RequestDialog } from "@/components/RequestDialog";
import { ReviewDialog } from "@/components/ReviewDialog";
import { Button } from "@/components/ui/button";
import { Segmented } from "@/components/ui/segmented";
import { Skeleton } from "@/components/ui/skeleton";

type Show = "open" | "ended";

/** RequestsPage lists the upload requests that the user manages, and what waits. */
export function RequestsPage() {
  const confirm = useConfirm();
  const [show, setShow] = useState<Show>("open");
  const [list, setList] = useState<UploadRequest[] | null>(null);
  const [error, setError] = useState("");
  const [editing, setEditing] = useState<UploadRequest | null>(null);
  const [reviewing, setReviewing] = useState<UploadRequest | null>(null);
  const [busy, setBusy] = useState<number | null>(null);
  const { copied, copy } = useCopyLink();
  const lastLoad = useRef(0);

  async function load() {
    const run = ++lastLoad.current;
    try {
      const requests = await api.uploadRequests();
      if (run !== lastLoad.current) return;
      setList(requests);
      setError("");
    } catch (e) {
      if (run === lastLoad.current) setError(e instanceof ApiError ? e.message : "Couldn’t load the requests.");
    }
  }
  useEffect(() => { void load(); }, []);

  async function close(q: UploadRequest) {
    if (!(await confirm({
      title: `Close “${q.title}”?`,
      description: "Its link stops working at once. What was sent stays. A closed request can’t be opened again, but a new one can be made.",
      confirmLabel: "Close request", destructive: true,
    }))) return;
    setBusy(q.id);
    try {
      await api.closeUploadRequest(q.id);
      toast.success("Request closed");
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : "Could not close the request");
    }
    await load();
    setBusy(null);
  }

  // One that still has files to review isn't over yet.
  const isOpen = (q: UploadRequest) => q.status === "working" || q.waiting > 0;
  const open = list?.filter(isOpen).sort((a, b) => Number(b.waiting > 0) - Number(a.waiting > 0)) ?? [];
  const ended = list?.filter((q) => !isOpen(q)) ?? [];
  const shown = show === "open" ? open : ended;

  return (
    <div className="space-y-6">
      <div>
        <h1 className="text-2xl font-semibold tracking-tight">Upload requests</h1>
        <p className="text-sm text-muted-foreground">Links where people can send you files without an account.</p>
      </div>
      <Segmented
        label="Which requests" value={show} onChange={setShow}
        options={[
          { value: "open", label: list ? `Open (${open.length})` : "Open" },
          { value: "ended", label: list ? `Ended (${ended.length})` : "Ended" },
        ]}
      />

      {error && (
        <div className="flex items-center gap-3">
          <p role="alert" className="text-sm text-destructive">{error}</p>
          <Button variant="outline" size="sm" onClick={() => { setError(""); void load(); }}>Try again</Button>
        </div>
      )}
      {!list && !error && <Skeleton className="h-32 w-full" />}
      {list && shown.length === 0 && (
        <div className="flex flex-col items-center gap-3 rounded-lg border border-dashed px-4 py-16 text-center">
          <div className="flex h-12 w-12 items-center justify-center rounded-full bg-muted">
            <Inbox className="h-6 w-6 text-muted-foreground" />
          </div>
          <div>
            <p className="text-sm font-medium">{show === "open" ? "No open requests" : "No ended requests"}</p>
            <p className="text-sm text-muted-foreground">
              {show === "open" ? "Open the menu of a folder and choose Request files to make one." : "Requests that expired, got all their files or were closed show up here."}
            </p>
          </div>
        </div>
      )}
      {shown.length > 0 && (
        <ul aria-label="Requests" className="divide-y rounded-lg border">
          {shown.map((q) => {
            const about = [
              requestState(q),
              q.folder_name && `to ${q.folder_name}`,
              `${q.received} of ${q.max_files} files`,
              q.last_used_at && `last one ${formatAgo(q.last_used_at)}`,
              q.created_by && `made by ${q.created_by}`,
            ].filter(Boolean).join(" · ");
            const over = q.status === "revoked";
            return (
              <li key={q.id} className="flex flex-wrap items-center gap-x-3 gap-y-1 px-4 py-3">
                <Inbox className={cn("h-4 w-4 shrink-0", q.waiting > 0 ? "text-brand" : "text-muted-foreground")} />
                <div className="min-w-0 flex-1 basis-52">
                  <p className="flex items-center gap-1.5 text-sm font-medium">
                    <span className="truncate" title={q.title}>{q.title}</span>
                    {q.has_password && (
                      <span title="Has a password" className="shrink-0 text-muted-foreground">
                        <LockKeyhole className="h-3.5 w-3.5" aria-hidden />
                        <span className="sr-only">Has a password</span>
                      </span>
                    )}
                  </p>
                  <p className="text-xs text-muted-foreground [overflow-wrap:anywhere]" title={`Made ${moment(q.created_at)}`}>{about}</p>
                </div>
                <div className="ml-auto flex shrink-0 items-center gap-1">
                  {q.waiting > 0 ? (
                    <Button size="sm" className="h-10 sm:h-8" aria-label={`Review ${q.waiting} for ${q.title}`} onClick={() => setReviewing(q)}>
                      Review {q.waiting}
                    </Button>
                  ) : q.received > 0 && (
                    <Button variant="ghost" size="icon" className="h-10 w-10 sm:h-8 sm:w-8" title="What was sent"
                      aria-label={`What was sent for ${q.title}`} onClick={() => setReviewing(q)}>
                      <ListChecks className="h-4 w-4" />
                    </Button>
                  )}
                  {q.status === "working" && (
                    <Button variant="ghost" size="sm" className="h-10 sm:h-8" onClick={() => copy(q)} aria-label={`Copy the link for ${q.title}`}>
                      {copied === q.id ? <Check /> : <Copy />}
                      {copied === q.id ? "Copied" : "Copy link"}
                    </Button>
                  )}
                  {!over && (
                    <>
                      <Button variant="ghost" size="icon" className="h-10 w-10 sm:h-8 sm:w-8" title="Change" aria-label={`Change ${q.title}`} onClick={() => setEditing(q)}>
                        <Pencil className="h-4 w-4" />
                      </Button>
                      <Button variant="ghost" size="icon" className="h-10 w-10 sm:h-8 sm:w-8" title="Close" disabled={busy === q.id}
                        aria-label={`Close ${q.title}`} onClick={() => close(q)}>
                        <X className="h-4 w-4" />
                      </Button>
                    </>
                  )}
                </div>
              </li>
            );
          })}
        </ul>
      )}
      {editing && <RequestDialog request={editing} onClose={() => setEditing(null)} onSaved={load} />}
      {reviewing && <ReviewDialog request={reviewing} onClose={() => setReviewing(null)} onChanged={load} />}
    </div>
  );
}
