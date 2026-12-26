import { useEffect, useRef, useState } from "react";
import { ArchiveRestore, Download, Loader2, Trash2, Upload } from "lucide-react";
import { toast } from "sonner";
import { api, ApiError, type FileNode, type FileVersion, type FileVersions } from "@/lib/api";
import { useAuth } from "@/lib/auth";
import { useUploads } from "@/lib/uploads";
import { formatBytes } from "@/lib/utils";
import { useConfirm } from "@/components/ConfirmDialog";
import { count } from "@/components/StorageBreakdown";
import { Button } from "@/components/ui/button";
import {
  Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";
import { Skeleton } from "@/components/ui/skeleton";

const when = (iso: string) => new Date(iso).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });

/** VersionsDialog lists what a file contained before, to get it back. */
export function VersionsDialog({ file, onClose, onChanged }: {
  file: FileNode;
  onClose: () => void;
  onChanged: () => void;
}) {
  const { can, user } = useAuth();
  const confirm = useConfirm();
  const { finished, upload } = useUploads();
  const [list, setList] = useState<FileVersions | null>(null);
  const [error, setError] = useState<string | null>(null);
  // The version being downloaded, restored or deleted.
  const [busy, setBusy] = useState<number | null>(null);
  const picker = useRef<HTMLInputElement>(null);
  const lastLoad = useRef(0);

  async function load() {
    const run = ++lastLoad.current;
    try {
      const l = await api.versions(file.id);
      if (run !== lastLoad.current) return;
      setList(l);
      setError(null);
    } catch (e) {
      if (run === lastLoad.current) setError(e instanceof ApiError ? e.message : "Couldn’t load the versions.");
    }
  }
  // Again after uploads: one may have been a new version.
  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(() => { void load(); }, [file.id, finished]);

  async function run(v: FileVersion, what: string, action: () => Promise<unknown>, done?: string) {
    setBusy(v.id!);
    try {
      await action();
      if (done) toast.success(done);
    } catch (e) {
      toast.error(`Couldn’t ${what} this version`, { description: e instanceof ApiError ? e.message : undefined });
    }
    if (done) {
      await load();
      onChanged();
    }
    setBusy(null);
  }

  async function remove(v: FileVersion) {
    const ok = await confirm({
      title: "Delete this version for good?",
      description: `The version of ${when(v.uploaded_at)} (${formatBytes(v.size_bytes)}) will also be deleted from the storage provider. This can’t be undone. The file itself stays.`,
      confirmLabel: "Delete version",
      destructive: true,
    });
    if (ok) await run(v, "delete", () => api.deleteVersion(file.id, v.id!), "Version deleted");
  }

  const by = (v: FileVersion) => v.uploaded_by && ` · by ${v.uploaded_by === user?.email ? "you" : v.uploaded_by}`;

  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-w-lg">
        <DialogHeader>
          <DialogTitle>Version history</DialogTitle>
          <DialogDescription className="[overflow-wrap:anywhere]">{file.name}</DialogDescription>
        </DialogHeader>

        {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
        {!list ? !error && (
          <div className="space-y-2">
            <Skeleton className="h-14 w-full" />
            <Skeleton className="h-14 w-full" />
          </div>
        ) : (
          <ul aria-label="Versions" className="max-h-[50vh] divide-y overflow-y-auto rounded-lg border">
            <li className="px-4 py-3">
              <p className="text-sm font-medium">Current version</p>
              <p className="text-xs text-muted-foreground [overflow-wrap:anywhere]">
                {when(list.current.uploaded_at)} · {formatBytes(list.current.size_bytes)}{by(list.current)}
              </p>
            </li>
            {list.versions.map((v) => {
              const date = when(v.uploaded_at);
              return (
                <li key={v.id} className="flex items-center gap-2 px-4 py-2">
                  <div className="min-w-0 flex-1 [overflow-wrap:anywhere]">
                    <p className="text-sm">{date}</p>
                    <p className="text-xs text-muted-foreground">{formatBytes(v.size_bytes)}{by(v)}</p>
                  </div>
                  {busy === v.id && <Loader2 className="h-4 w-4 shrink-0 animate-spin text-muted-foreground" />}
                  <div className="flex shrink-0 items-center">
                    {can("files.download") && (
                      <Button variant="ghost" size="icon" className="h-10 w-10 sm:h-8 sm:w-8" disabled={busy !== null}
                        title="Download" aria-label={`Download the version of ${date}`}
                        onClick={() => run(v, "download", () => api.downloadVersion(file.id, v.id!, file.name))}>
                        <Download className="h-4 w-4" />
                      </Button>
                    )}
                    {can("files.upload") && (
                      <Button variant="ghost" size="icon" className="h-10 w-10 sm:h-8 sm:w-8" disabled={busy !== null}
                        title="Restore" aria-label={`Restore the version of ${date}`}
                        onClick={() => run(v, "restore", () => api.restoreVersion(file.id, v.id!), `“${file.name}” is back to the version of ${date}`)}>
                        <ArchiveRestore className="h-4 w-4" />
                      </Button>
                    )}
                    {list.can_delete && (
                      <Button variant="ghost" size="icon" className="h-10 w-10 text-muted-foreground hover:text-destructive sm:h-8 sm:w-8" disabled={busy !== null}
                        title="Delete for good" aria-label={`Delete the version of ${date} for good`} onClick={() => remove(v)}>
                        <Trash2 className="h-4 w-4" />
                      </Button>
                    )}
                  </div>
                </li>
              );
            })}
          </ul>
        )}

        {list && (
          <p className="text-xs text-muted-foreground">
            {list.versions.length === 0 && "There are no older versions yet. "}
            When the file gets new content, what it had is kept here:{" "}
            {list.keep === 1 ? "the last version" : `the last ${list.keep} versions`}
            {list.max_age_days > 0 && `, for ${count(list.max_age_days, "day", "days")} after being replaced`}.
            {list.versions.length > 0 && can("files.upload") && " Restoring one keeps the current version too."}
          </p>
        )}

        {can("files.upload") && (
          <div className="flex justify-end">
            <input
              ref={picker} type="file" className="hidden" aria-label="New version"
              onChange={(e) => {
                const picked = e.target.files?.[0];
                e.target.value = "";
                if (picked) upload([picked], null, undefined, new Map([[picked, { replace: file.id, name: file.name }]]));
              }}
            />
            <Button variant="outline" size="sm" onClick={() => picker.current?.click()}>
              <Upload className="h-4 w-4" />
              Upload new version
            </Button>
          </div>
        )}
      </DialogContent>
    </Dialog>
  );
}
