import { CopyPlus, History, SkipForward, type LucideIcon } from "lucide-react";
import type { NameConflict } from "@/lib/api";
import { Button } from "@/components/ui/button";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";

export type ConflictChoice = "replace" | "keep" | "skip";

/** ConflictDialog asks what to do with files whose names are taken where they go. */
export function ConflictDialog({ taken, total, onChoose, onCancel }: {
  taken: NameConflict[];
  /** How many files are being uploaded. */
  total: number;
  onChoose: (choice: ConflictChoice) => void;
  onCancel: () => void;
}) {
  const one = taken.length === 1;
  const files = taken.filter((t) => !t.is_dir);
  const folders = taken.filter((t) => t.is_dir);
  return (
    <Dialog open onOpenChange={(o) => !o && onCancel()}>
      <DialogContent className="max-w-md">
        <DialogHeader>
          <DialogTitle className="leading-snug [overflow-wrap:anywhere]">
            {one ? `“${taken[0].name}” already exists here`
              : taken.length === total ? `${total} files already exist here`
              : `${taken.length} of ${total} files already exist here`}
          </DialogTitle>
          <DialogDescription className="[overflow-wrap:anywhere]">
            {one ? "What should happen to the file you’re uploading?"
              : `${taken.slice(0, 3).map((t) => t.name).join(", ")}${taken.length > 3 ? ` and ${taken.length - 3} more` : ""}`}
          </DialogDescription>
        </DialogHeader>
        <div className="space-y-2">
          {files.length > 0 && (
            <Choice Icon={History} title="Replace" onClick={() => onChoose("replace")}
              text={`${one ? "The one that’s here is" : "The ones that are here are"} kept as ${one ? "an older version" : "older versions"}. Sharing stays the same.${
                folders.length > 0 ? " Folders can’t be replaced, so for those both are kept." : ""}`} />
          )}
          <Choice Icon={CopyPlus} title="Keep both" onClick={() => onChoose("keep")}
            text={`${one ? "The new file gets" : "The new files get"} a number after the name.`} />
          {taken.length < total && (
            <Choice Icon={SkipForward} title={one ? "Skip this file" : "Skip these files"} onClick={() => onChoose("skip")}
              text={`Only the other ${total - taken.length === 1 ? "file is" : `${total - taken.length} files are`} uploaded.`} />
          )}
        </div>
        <DialogFooter>
          <Button variant="outline" onClick={onCancel}>Cancel</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function Choice({ Icon, title, text, onClick }: { Icon: LucideIcon; title: string; text: string; onClick: () => void }) {
  return (
    <button
      type="button"
      onClick={onClick}
      className="flex w-full items-start gap-3 rounded-lg border p-3 text-left transition-colors duration-150 hover:bg-accent/40 focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring"
    >
      <Icon className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" />
      <span className="space-y-0.5">
        <span className="block text-sm font-medium">{title}</span>
        <span className="block text-sm text-muted-foreground">{text}</span>
      </span>
    </button>
  );
}
