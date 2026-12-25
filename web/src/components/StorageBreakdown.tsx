import { useState } from "react";
import {
  Archive, File, FileText, FolderSearch, Image, Music, Upload, Video, type LucideIcon,
} from "lucide-react";
import { isDownloadable, type FileNode, type FileType, type LargeFile, type PoolContent, type TypeUsage } from "@/lib/api";
import { useAuth } from "@/lib/auth";
import { fileIcon } from "@/lib/fileIcon";
import { cn, formatBytes } from "@/lib/utils";
import { PreviewDialog } from "@/components/PreviewDialog";
import { ShareBar, percent } from "@/components/ui/share-bar";

// What storage is used for: shared by My storage and Storage Pool.

const TYPES: Record<FileType, { label: string; Icon: LucideIcon }> = {
  image: { label: "Images", Icon: Image },
  video: { label: "Videos", Icon: Video },
  audio: { label: "Audio", Icon: Music },
  document: { label: "Documents", Icon: FileText },
  archive: { label: "Archives", Icon: Archive },
  other: { label: "Other", Icon: File },
};

export const count = (n: number, one: string, many: string) => `${n.toLocaleString()} ${n === 1 ? one : many}`;

/** TypeList says how much each kind of file takes of the total. */
export function TypeList({ types, total }: { types: TypeUsage[]; total: number }) {
  return (
    <ul className="space-y-3" aria-label="By type">
      {types.map((t) => <Share key={t.type} {...TYPES[t.type]} files={t.files} bytes={t.bytes} total={total} />)}
    </ul>
  );
}

/** OriginList says how much was uploaded, and how much scans found. */
export function OriginList({ origins, total }: { origins: PoolContent["by_origin"]; total: number }) {
  return (
    <ul className="space-y-3" aria-label="Uploaded or indexed">
      <Share label="Uploaded" Icon={Upload} {...origins.managed} total={total} />
      <Share label="Indexed" Icon={FolderSearch} {...origins.discovered} total={total} />
    </ul>
  );
}

function Share({ label, Icon, files, bytes, total }: {
  label: string; Icon: LucideIcon; files: number; bytes: number; total: number;
}) {
  const pct = total > 0 ? (bytes / total) * 100 : 0;
  return (
    <li className="flex flex-wrap items-center gap-x-3 gap-y-1.5 text-sm">
      <span className="flex items-center gap-2.5 font-medium sm:w-32">
        <Icon className="h-4 w-4 text-muted-foreground" />
        {label}
      </span>
      <span className="order-last flex w-full items-center sm:order-none sm:w-auto sm:flex-1"><ShareBar pct={pct} /></span>
      <span className="ml-auto flex gap-3 text-right tabular-nums sm:ml-0">
        <span className="whitespace-nowrap text-muted-foreground sm:w-28">{count(files, "file", "files")}</span>
        <span className="whitespace-nowrap sm:w-20">{formatBytes(bytes)}</span>
        <span className="w-10 text-muted-foreground">{percent(pct)}</span>
      </span>
    </li>
  );
}

/** LargestFiles lists files by size; a click shows one. `accounts` names where they are. */
export function LargestFiles({ files, accounts }: { files: LargeFile[]; accounts?: Map<number, string> }) {
  const { can } = useAuth();
  const [preview, setPreview] = useState<FileNode | null>(null);
  if (files.length === 0) return null;
  return (
    <section className="space-y-3">
      <h2 className="text-sm font-medium text-muted-foreground">Largest files</h2>
      <ul className="divide-y rounded-lg border" aria-label="Largest files">
        {files.map((f) => {
          const { Icon, tint } = fileIcon(f);
          const opens = can("files.download") && isDownloadable(f);
          const account = f.account_id != null && accounts?.get(f.account_id);
          const where = [f.folder && `in ${f.folder}`, account && `on ${account}`].filter(Boolean).join(" · ");
          const row = (
            <>
              <Icon className={cn("h-4 w-4 shrink-0", tint)} />
              <span className="min-w-0 flex-1 text-left">
                <span className="block font-medium [overflow-wrap:anywhere]">{f.name}</span>
                {where && <span className="block text-xs text-muted-foreground [overflow-wrap:anywhere]">{where}</span>}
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
      <PreviewDialog file={preview} open={preview !== null} onOpenChange={(o) => { if (!o) setPreview(null); }} />
    </section>
  );
}
