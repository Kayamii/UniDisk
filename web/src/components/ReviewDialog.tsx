import { useEffect, useState } from "react";
import { Check, Download, Loader2, X } from "lucide-react";
import { toast } from "sonner";
import { api, ApiError, type ReceivedFile, type UploadRequest } from "@/lib/api";
import { useAuth } from "@/lib/auth";
import { fileIcon } from "@/lib/fileIcon";
import { formatAgo } from "@/lib/providers";
import { reviewed } from "@/lib/requests";
import { cn, formatBytes } from "@/lib/utils";
import { count } from "@/components/StorageBreakdown";
import { useConfirm } from "@/components/ConfirmDialog";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";

/** ReviewDialog lists what was sent for a request, to add it to the folder or not. */
export function ReviewDialog({ request, onClose, onChanged }: {
  request: UploadRequest; onClose: () => void; onChanged: () => void;
}) {
  const { can } = useAuth();
  const confirm = useConfirm();
  const [files, setFiles] = useState<ReceivedFile[] | null>(null);
  const [error, setError] = useState("");
  // What's being worked on: ids of files.
  const [busy, setBusy] = useState<number[]>([]);

  async function load() {
    try {
      setFiles(await api.receivedFiles(request.id));
      setError("");
    } catch (e) {
      setError(e instanceof ApiError ? e.message : "Couldn’t load the files.");
    }
  }
  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(() => { void load(); }, [request.id]);

  const waiting = files?.filter((f) => f.waiting) ?? [];
  const added = files?.filter((f) => !f.waiting) ?? [];

  async function review(which: ReceivedFile[], accept: boolean) {
    const what = which.length === 1 ? `“${which[0].name}”` : count(which.length, "file", "files");
    if (!accept && !(await confirm({
      title: which.length === 1 ? `Reject ${what}?` : `Reject all ${what}?`,
      description: `${which.length === 1 ? "It’s" : "They’re"} deleted for good, also at the storage provider. This can’t be undone.`,
      confirmLabel: which.length === 1 ? "Reject" : "Reject all", destructive: true,
    }))) return;
    const ids = which.map((f) => f.id);
    setBusy(ids);
    try {
      const r = await api.reviewFiles(request.id, accept ? { accept: ids } : { reject: ids });
      const n = accept ? r.added : r.rejected;
      if (r.failed > 0) toast.error(`${count(r.failed, "file", "files")} couldn’t be deleted at the storage provider`, { description: "Try again later." });
      else if (n === 0) toast.info("Somebody else reviewed that already");
      else if (!accept) toast.success(`Rejected ${what}`);
      else if (r.top_level) toast.success(`Added ${what} to your files`, { description: "The folder it was for is gone." });
      else toast.success(`Added ${what}${request.folder_name ? ` to ${request.folder_name}` : ""}`);
    } catch (e) {
      toast.error(accept ? `Couldn’t add ${what}` : `Couldn’t reject ${what}`, { description: e instanceof ApiError ? e.message : undefined });
    }
    reviewed();
    onChanged();
    await load();
    setBusy([]);
  }

  async function download(f: ReceivedFile) {
    setBusy([f.id]);
    try {
      await api.downloadReceived(request.id, f);
    } catch (e) {
      toast.error(`Couldn’t download ${f.name}`, { description: e instanceof ApiError ? e.message : undefined });
    }
    setBusy([]);
  }

  const row = (f: ReceivedFile) => {
    const { Icon, tint } = fileIcon({ name: f.name, is_dir: false });
    const from = [f.sender_name, f.sender_email].filter(Boolean).join(", ");
    return (
      <li key={f.id} className="flex flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2.5">
        <Icon className={cn("h-4 w-4 shrink-0", tint)} />
        <div className="min-w-0 flex-1 basis-40">
          <p className="text-sm font-medium [overflow-wrap:anywhere]">{f.name}</p>
          <p className="text-xs text-muted-foreground [overflow-wrap:anywhere]" title={new Date(f.received_at).toLocaleString()}>
            {[formatBytes(f.size_bytes), formatAgo(f.received_at), from ? `from ${from}` : "no name given"].join(" · ")}
          </p>
        </div>
        {f.waiting && (
          <div className="ml-auto flex shrink-0 items-center gap-1">
            {busy.includes(f.id) && <Loader2 className="h-4 w-4 animate-spin text-muted-foreground" aria-label="Working" />}
            {can("files.download") && (
              <Button variant="ghost" size="icon" className="h-10 w-10 sm:h-8 sm:w-8" title="Download to have a look" disabled={busy.length > 0}
                aria-label={`Download ${f.name}`} onClick={() => download(f)}>
                <Download className="h-4 w-4" />
              </Button>
            )}
            <Button variant="ghost" size="sm" className="h-10 sm:h-8" disabled={busy.length > 0} aria-label={`Reject ${f.name}`} onClick={() => review([f], false)}>
              <X />Reject
            </Button>
            <Button variant="outline" size="sm" className="h-10 sm:h-8" disabled={busy.length > 0} aria-label={`Accept ${f.name}`} onClick={() => review([f], true)}>
              <Check />Accept
            </Button>
          </div>
        )}
      </li>
    );
  };

  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-w-2xl">
        <DialogHeader className="pr-6">
          <DialogTitle className="leading-snug [overflow-wrap:anywhere]">{request.title}</DialogTitle>
          <DialogDescription>
            {request.folder_name ? `What you accept goes to ${request.folder_name}.` : request.folder_id === null
              ? "The folder is gone, so what you accept goes to your own files." : "The folder for these files isn’t there now."}
            {" "}Senders’ names are what they typed.
          </DialogDescription>
        </DialogHeader>
        <div className="min-w-0 space-y-5">
          {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
          {!files && !error && <Loader2 className="h-4 w-4 animate-spin text-muted-foreground" aria-label="Loading" />}
          {files?.length === 0 && <p className="text-sm text-muted-foreground">Nothing was sent yet.</p>}
          {waiting.length > 0 && (
            <section aria-label="Waiting for your review" className="space-y-2">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <h3 className="text-sm font-medium">Waiting for your review</h3>
                {waiting.length > 1 && (
                  <div className="flex gap-1">
                    <Button variant="ghost" size="sm" disabled={busy.length > 0} onClick={() => review(waiting, false)}>Reject all</Button>
                    <Button size="sm" disabled={busy.length > 0} onClick={() => review(waiting, true)}>Accept all {waiting.length}</Button>
                  </div>
                )}
              </div>
              <ul className="divide-y rounded-lg border">{waiting.map(row)}</ul>
            </section>
          )}
          {added.length > 0 && (
            <section aria-label="Added" className="space-y-2">
              <h3 className="text-sm font-medium">Added in the last 90 days</h3>
              <ul className="divide-y rounded-lg border">{added.map(row)}</ul>
            </section>
          )}
        </div>
      </DialogContent>
    </Dialog>
  );
}
