import { Link, useLocation } from "react-router";
import { X } from "lucide-react";
import { useUploads, type UploadJob } from "@/lib/uploads";
import { formatBytes } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Progress } from "@/components/ui/progress";

// Nothing reported yet (an empty file never reports any).
const starting = (u: UploadJob) => u.loaded === 0 && !u.retrying;

const RETRYING = {
  connection: "Connection lost, trying again…",
  server: "Storage problem, trying again…",
  turn: "Waiting for other uploads…",
};

/** How an upload is going, in a few words. */
export function uploadState(u: UploadJob): string {
  if (u.retrying) return RETRYING[u.retrying];
  if (starting(u)) return u.total > 0 ? "Starting…" : "Uploading…";
  return `${Math.floor((u.loaded / Math.max(1, u.total)) * 100)}% · ${formatBytes(u.bps)}/s`;
}

export function UploadBar({ job: u }: { job: UploadJob }) {
  return (
    <Progress
      value={u.total > 0 ? (u.loaded / u.total) * 100 : 0}
      indeterminate={starting(u)}
      indicatorClassName="bg-brand"
      aria-label={`Uploading ${u.name}`}
    />
  );
}

/** UploadCard shows, on every page, the file being sent and how many wait. */
export function UploadCard() {
  const { current: u, waiting, cancel } = useUploads();
  const { pathname } = useLocation();
  if (!u || pathname === "/transfers") return null; // which shows them all
  return (
    <Card className="animate-row-in mb-5">
      <CardContent className="space-y-2 p-4">
        <div className="flex items-center justify-between gap-3 text-sm">
          <span className="truncate font-medium">{u.name}</span>
          <span className="flex shrink-0 items-center gap-1">
            <span className="tabular-nums text-muted-foreground">{uploadState(u)}</span>
            <Button variant="ghost" size="icon" className="-my-2 -mr-2 h-10 w-10 text-muted-foreground sm:h-8 sm:w-8" title="Cancel"
              aria-label={`Cancel uploading ${u.name}`} onClick={() => cancel(u.key)}>
              <X className="h-4 w-4" />
            </Button>
          </span>
        </div>
        <UploadBar job={u} />
        <p className="flex justify-between gap-3 text-xs tabular-nums text-muted-foreground">
          <span>
            {formatBytes(u.loaded)} of {formatBytes(u.total)}
            {waiting > 0 && ` · ${waiting} more ${waiting === 1 ? "file" : "files"} waiting`}
          </span>
          <Link to="/transfers" className="shrink-0 underline-offset-4 hover:text-foreground hover:underline">All transfers</Link>
        </p>
      </CardContent>
    </Card>
  );
}
