import { useEffect, useRef, useState } from "react";
import { Link } from "react-router";
import { ChevronRight, Share2, Trash2, Users, type LucideIcon } from "lucide-react";
import { api, type MyUsage } from "@/lib/api";
import { useAuth } from "@/lib/auth";
import { useUploads } from "@/lib/uploads";
import { formatBytes } from "@/lib/utils";
import { LargestFiles, TypeList, count } from "@/components/StorageBreakdown";
import { StorageSettings } from "@/pages/PoolPage";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";

/** MyStoragePage is what one person stores; the pool behind it is for admins. */
export function MyStoragePage() {
  const { can } = useAuth();
  const [usage, setUsage] = useState<MyUsage | null>(null);
  const [failed, setFailed] = useState(false);

  const [attempt, setAttempt] = useState(0);
  const heading = useRef<HTMLHeadingElement>(null);
  const { finished } = useUploads();

  // Read again when an upload finishes; what's shown stays until then.
  useEffect(() => {
    let latest = true;
    api.myUsage()
      .then((u) => { if (latest) { setUsage(u); setFailed(false); } })
      .catch(() => { if (latest) setFailed(true); });
    return () => { latest = false; };
  }, [finished, attempt]);

  function retry() {
    setFailed(false);
    setAttempt((n) => n + 1);
    heading.current?.focus(); // the button goes away
  }

  return (
    <div className="space-y-8">
      <div>
        <h1 ref={heading} tabIndex={-1} className="text-2xl font-semibold tracking-tight outline-none">My storage</h1>
        <p className="text-sm text-muted-foreground">Everything in your own folders, including what others add to them.</p>
      </div>

      {failed ? (
        <div className="flex items-center gap-3">
          <p className="text-sm text-destructive">Couldn’t load your storage use.</p>
          <Button variant="outline" size="sm" onClick={retry}>Try again</Button>
        </div>
      ) : !usage ? (
        <>
          <Skeleton className="h-52 rounded-xl" />
          <Skeleton className="h-40 rounded-xl" />
        </>
      ) : (
        <>
          <Card>
            <CardContent className="space-y-6 p-6">
              <div className="flex flex-wrap items-baseline justify-between gap-x-6 gap-y-1">
                <p className="text-sm text-muted-foreground">
                  <span className="text-3xl font-semibold tracking-tight text-foreground">{formatBytes(usage.bytes)}</span>{" "}
                  in {count(usage.files, "file", "files")}
                </p>
                {can("files.upload") && <Room usage={usage} />}
              </div>
              {usage.files === 0 ? (
                <p className="text-sm text-muted-foreground">
                  {can("files.upload") ? <>Nothing here yet. <Link to="/" className="text-foreground underline underline-offset-4">Upload your first file</Link>.</>
                    : "You don’t have files of your own. Files shared with you count for their owner."}
                </p>
              ) : (
                <TypeList types={usage.types} total={usage.bytes} />
              )}
            </CardContent>
          </Card>

          <LargestFiles files={usage.largest} />

          <section className="space-y-3">
            <h2 className="text-sm font-medium text-muted-foreground">Sharing</h2>
            <div className="divide-y rounded-lg border">
              <RowLink to="/shared" Icon={Users} text={usage.shared_with_me === 0 ? "Nothing is shared with you" : `${count(usage.shared_with_me, "item", "items")} shared with you`} />
              {(can("files.upload") || usage.shared_by_me > 0) && <RowLink to="/shared" state="by-me" Icon={Share2} text={usage.shared_by_me === 0 ? "You’re not sharing anything" : `You share ${count(usage.shared_by_me, "item", "items")}`} />}
            </div>
          </section>

          {usage.trash.files > 0 && (
            <section className="space-y-3">
              <h2 className="text-sm font-medium text-muted-foreground">Deleted</h2>
              <div className="rounded-lg border">
                {can("files.delete")
                  ? <RowLink to="/trash" Icon={Trash2} text={`${count(usage.trash.files, "file", "files")} (${formatBytes(usage.trash.bytes)}) in the recycle bin`} />
                  : <p className="px-4 py-3 text-sm">{count(usage.trash.files, "file", "files")} ({formatBytes(usage.trash.bytes)}) in the recycle bin</p>}
              </div>
            </section>
          )}

          {usage.versions.files > 0 && (
            <p className="text-sm text-muted-foreground">
              {count(usage.versions.files, "older version", "older versions")} of your files{" "}
              {usage.versions.files === 1 ? "takes" : "take"} up {formatBytes(usage.versions.bytes)} more.
            </p>
          )}

          {usage.waiting.files > 0 && (
            <p className="text-sm text-muted-foreground">
              {count(usage.waiting.files, "file", "files")} sent to you {usage.waiting.files === 1 ? "waits" : "wait"} under{" "}
              <Link to="/requests" className="underline underline-offset-4 hover:text-foreground">Upload requests</Link>{" "}
              and {usage.waiting.files === 1 ? "takes" : "take"} up {formatBytes(usage.waiting.bytes)} more.
            </p>
          )}
        </>
      )}

      {can("settings.manage") && <StorageSettings />}
    </div>
  );
}

/** Room says whether more fits; the space is everyone's, not a personal limit. */
function Room({ usage }: { usage: MyUsage }) {
  if (usage.unlimited) return <p className="text-sm text-muted-foreground">There’s room for more</p>;
  if (usage.available_bytes === 0) return <p className="text-sm text-muted-foreground">No room left. Ask an admin to add storage.</p>;
  return (
    <p className="text-sm text-muted-foreground">
      <span className="font-medium text-foreground">{formatBytes(usage.available_bytes)}</span> free for everyone
    </p>
  );
}

function RowLink({ Icon, text, to, state }: { Icon: LucideIcon; text: string; to: string; state?: string }) {
  return (
    <Link
      to={to}
      state={state}
      className="flex min-h-11 items-center gap-3 px-4 py-2 text-sm transition-colors duration-150 hover:bg-accent/40 focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-inset focus-visible:ring-ring"
    >
      <Icon className="h-4 w-4 text-muted-foreground" />
      <span className="flex-1">{text}</span>
      <ChevronRight className="h-4 w-4 text-muted-foreground" />
    </Link>
  );
}
