import { useUploads } from "@/lib/uploads";
import { formatBytes } from "@/lib/utils";
import { Card, CardContent } from "@/components/ui/card";
import { Progress } from "@/components/ui/progress";

/** UploadCard shows, on every page, the file being sent and how many wait. */
export function UploadCard() {
  const { current: u, waiting } = useUploads();
  if (!u) return null;
  const pct = u.total > 0 ? (u.loaded / u.total) * 100 : 0;
  // Nothing reported yet (an empty file never reports any).
  const starting = u.loaded === 0 && !u.retrying;
  return (
    <Card className="animate-row-in mb-5">
      <CardContent className="space-y-2 p-4">
        <div className="flex items-center justify-between gap-3 text-sm">
          <span className="truncate font-medium">{u.name}</span>
          <span className="shrink-0 tabular-nums text-muted-foreground">
            {starting
              ? u.total > 0 ? "Starting…" : "Uploading…"
              : u.retrying ? u.retrying === "connection" ? "Connection lost, trying again…" : "Storage problem, trying again…"
              : `${Math.round(pct)}% · ${formatBytes(u.bps)}/s`}
          </span>
        </div>
        <Progress
          value={pct}
          indeterminate={starting}
          indicatorClassName="bg-brand"
          aria-label={`Uploading ${u.name}`}
        />
        <p className="text-xs tabular-nums text-muted-foreground">
          {formatBytes(u.loaded)} of {formatBytes(u.total)}
          {waiting > 0 && ` · ${waiting} more ${waiting === 1 ? "file" : "files"} waiting`}
        </p>
      </CardContent>
    </Card>
  );
}
