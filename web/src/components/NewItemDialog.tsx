import { useState } from "react";
import type { Visibility } from "@/lib/api";
import { AudiencePicker } from "@/components/AudiencePicker";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";

/** Something about to be created: files to upload, or a folder to name. */
export type NewItem = { files: File[] } | { folder: true };

/**
 * NewItemDialog confirms an upload or names a folder. At the top level it
 * asks who can see it, with the instance's default chosen, so Enter is
 * enough; inside a folder, new things follow the folder and nothing is asked.
 */
export function NewItemDialog({
  item, askAudience, defaultMode, onCancel, onConfirm,
}: {
  item: NewItem;
  askAudience: boolean;
  defaultMode: "private" | "everyone";
  onCancel: () => void;
  onConfirm: (visibility: Visibility | undefined, folderName: string) => void;
}) {
  const files = "files" in item ? item.files : null;
  const [name, setName] = useState("");
  const [audience, setAudience] = useState<Visibility>({ mode: defaultMode, people: [], permission: "view" });

  const incomplete = (!files && !name.trim())
    || (askAudience && audience.mode === "custom" && audience.people.length === 0);

  return (
    <Dialog open onOpenChange={(o) => !o && onCancel()}>
      <DialogContent
        className="max-w-md"
        onOpenAutoFocus={(e) => {
          // Start on the chosen audience: Enter confirms it, arrows change it.
          const chosen = files && (e.currentTarget as HTMLElement).querySelector<HTMLElement>("input[type=radio]:checked");
          if (chosen) { e.preventDefault(); chosen.focus(); }
        }}
      >
        <DialogHeader>
          <DialogTitle>
            {!files ? "New folder" : files.length === 1 ? "Upload 1 file" : `Upload ${files.length} files`}
          </DialogTitle>
          {files && (
            <DialogDescription className="[overflow-wrap:anywhere]">
              {files.slice(0, 3).map((f) => f.name).join(", ")}
              {files.length > 3 && ` and ${files.length - 3} more`}
            </DialogDescription>
          )}
        </DialogHeader>
        <form
          className="space-y-5"
          onSubmit={(e) => {
            e.preventDefault();
            if (!incomplete) onConfirm(askAudience ? audience : undefined, name.trim());
          }}
        >
          {!files && (
            <div className="space-y-2">
              <Label htmlFor="folder-name">Folder name</Label>
              <Input id="folder-name" autoFocus autoComplete="off" placeholder="e.g. Documents"
                value={name} onChange={(e) => setName(e.target.value)} />
            </div>
          )}
          {askAudience && <AudiencePicker value={audience} onChange={setAudience} folder={!files} />}
          <DialogFooter className="gap-2 sm:gap-0">
            <Button type="button" variant="outline" onClick={onCancel}>Cancel</Button>
            <Button type="submit" disabled={incomplete}>{files ? "Upload" : "Create folder"}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
