import { useEffect, useRef, useState } from "react";
import { Link } from "react-router";
import {
  Archive, ChevronRight, File, FileText, Image, Music, Share2, Users, Video, type LucideIcon,
} from "lucide-react";
import { api, isDownloadable, type FileNode, type FileType, type MyUsage } from "@/lib/api";
import { useAuth } from "@/lib/auth";
import { fileIcon } from "@/lib/fileIcon";
import { useUploads } from "@/lib/uploads";
import { cn, formatBytes } from "@/lib/utils";
import { PreviewDialog } from "@/components/PreviewDialog";
import { StorageSettings } from "@/pages/PoolPage";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { ShareBar, percent } from "@/components/ui/share-bar";
import { Skeleton } from "@/components/ui/skeleton";

const TYPES: Record<FileType, { label: string; Icon: LucideIcon }> = {
  image: { label: "Images", Icon: Image },
  video: { label: "Videos", Icon: Video },
  audio: { label: "Audio", Icon: Music },
  document: { label: "Documents", Icon: FileText },
  archive: { label: "Archives", Icon: Archive },
  other: { label: "Other", Icon: File },
};

const count = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`;

/** MyStoragePage is what one person stores; the pool behind it is for admins. */
export function MyStoragePage() {
  const { can } = useAuth();
  const [usage, setUsage] = useState<MyUsage | null>(null);
  const [failed, setFailed] = useState(false);
  const [preview, setPreview] = useState<FileNode | null>(null);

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
                <ul className="space-y-3" aria-label="By type">
                  {usage.types.map((t) => {
                    const { label, Icon } = TYPES[t.type];
                    const pct = usage.bytes > 0 ? (t.bytes / usage.bytes) * 100 : 0;
                    return (
                      <li key={t.type} className="flex flex-wrap items-center gap-x-3 gap-y-1.5 text-sm">
                        <span className="flex items-center gap-2.5 font-medium sm:w-32">
                          <Icon className="h-4 w-4 text-muted-foreground" />
                          {label}
                        </span>
                        <span className="order-last flex w-full items-center sm:order-none sm:w-auto sm:flex-1"><ShareBar pct={pct} /></span>
                        <span className="ml-auto flex gap-3 text-right tabular-nums sm:ml-0">
                          <span className="text-muted-foreground sm:w-20">{count(t.files, "file", "files")}</span>
                          <span className="sm:w-20">{formatBytes(t.bytes)}</span>
                          <span className="w-10 text-muted-foreground">{percent(pct)}</span>
                        </span>
                      </li>
                    );
                  })}
                </ul>
              )}
            </CardContent>
          </Card>

          {usage.largest.length > 0 && (
            <section className="space-y-3">
              <h2 className="text-sm font-medium text-muted-foreground">Largest files</h2>
              <ul className="divide-y rounded-lg border">
                {usage.largest.map((f) => {
                  const { Icon, tint } = fileIcon(f);
                  const opens = can("files.download") && isDownloadable(f);
                  const row = (
                    <>
                      <Icon className={cn("h-4 w-4 shrink-0", tint)} />
                      <span className="min-w-0 flex-1 text-left">
                        <span className="block font-medium [overflow-wrap:anywhere]">{f.name}</span>
                        {f.folder && <span className="block text-xs text-muted-foreground [overflow-wrap:anywhere]">in {f.folder}</span>}
                      </span>
                      <span className="shrink-0 tabular-nums text-muted-foreground">{formatBytes(f.size_bytes)}</span>
                    </>
                  );
                  const layout = "flex min-h-11 w-full items-center gap-3 px-4 py-2 text-sm";
                  return (
                    <li key={f.id}>
                      {opens ? (
                        <button
                          className={cn(layout, "transition-colors duration-150 hover:bg-accent/40 focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-inset focus-visible:ring-ring")}
                          onClick={() => setPreview(f)}
                        >
                          {row}
                        </button>
                      ) : <div className={layout}>{row}</div>}
                    </li>
                  );
                })}
              </ul>
            </section>
          )}

          <section className="space-y-3">
            <h2 className="text-sm font-medium text-muted-foreground">Sharing</h2>
            <div className="divide-y rounded-lg border">
              <SharingLink Icon={Users} text={usage.shared_with_me === 0 ? "Nothing is shared with you" : `${count(usage.shared_with_me, "item", "items")} shared with you`} />
              {(can("files.upload") || usage.shared_by_me > 0) && <SharingLink Icon={Share2} byMe text={usage.shared_by_me === 0 ? "You’re not sharing anything" : `You share ${count(usage.shared_by_me, "item", "items")}`} />}
            </div>
          </section>
        </>
      )}

      {can("settings.manage") && <StorageSettings />}

      <PreviewDialog file={preview} open={preview !== null} onOpenChange={(o) => { if (!o) setPreview(null); }} />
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

function SharingLink({ Icon, text, byMe }: { Icon: LucideIcon; text: string; byMe?: boolean }) {
  return (
    <Link
      to="/shared"
      state={byMe ? "by-me" : undefined}
      className="flex min-h-11 items-center gap-3 px-4 py-2 text-sm transition-colors duration-150 hover:bg-accent/40 focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-inset focus-visible:ring-ring"
    >
      <Icon className="h-4 w-4 text-muted-foreground" />
      <span className="flex-1">{text}</span>
      <ChevronRight className="h-4 w-4 text-muted-foreground" />
    </Link>
  );
}
