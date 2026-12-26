import { createContext, useCallback, useContext, useEffect, useRef, useState, type ReactNode } from "react";
import { toast } from "sonner";
import { ApiError, type UploadChoice, type Visibility } from "@/lib/api";
import { uploadFile, type Progress } from "@/lib/chunkedUpload";

export interface UploadProgress extends Progress {
  name: string;
}

interface Uploads {
  /** The file being sent, if any. */
  current: UploadProgress | null;
  /** How many more files wait their turn. */
  waiting: number;
  /** Goes up when a batch is done: lists should be read again. */
  finished: number;
  /** choices: what to do with those whose names are taken; without one, they fail. */
  upload: (files: File[], folder: number | null, visibility?: Visibility, choices?: Map<File, UploadChoice>) => void;
}

const UploadsContext = createContext<Uploads | null>(null);

/**
 * UploadsProvider sends files one after another. It lives above the pages, so
 * uploads carry on, and stay visible, while the user moves around. Mount it
 * per signed-in user: what's still waiting is dropped when it unmounts, never
 * sent as someone else.
 */
export function UploadsProvider({ children }: { children: ReactNode }) {
  const [current, setCurrent] = useState<UploadProgress | null>(null);
  const [waiting, setWaiting] = useState(0);
  const [finished, setFinished] = useState(0);
  const queue = useRef<Promise<void>>(Promise.resolve());
  const gone = useRef(false);

  useEffect(() => {
    gone.current = false;
    return () => { gone.current = true; };
  }, []);

  const upload = useCallback((files: File[], folder: number | null, visibility?: Visibility, choices?: Map<File, UploadChoice>) => {
    setWaiting((n) => n + files.length);
    queue.current = queue.current.then(async () => {
      const failed: { file: File; name: string; why: string }[] = [];
      for (const f of files) {
        if (gone.current) return;
        setWaiting((n) => n - 1);
        setCurrent({ name: f.name, loaded: 0, total: f.size, bps: 0 });
        try {
          await uploadFile(f, folder, (p) => setCurrent({ name: f.name, ...p }), visibility, choices?.get(f));
        } catch (e) {
          // One bad file (a name that's taken, say) doesn't stop the others.
          failed.push({ file: f, name: f.name, why: e instanceof ApiError ? e.message : "Upload failed" });
        }
      }
      if (gone.current) return;
      setCurrent(null);
      setFinished((n) => n + 1);
      const done = files.length - failed.length;
      if (done === 1) {
        const file = files.find((f) => !failed.some((x) => x.file === f))!;
        const choice = choices?.get(file);
        toast.success(`Uploaded ${choice?.replace != null ? "a new version of " : ""}${choice?.name ?? file.name}`);
      }
      else if (done > 1) toast.success(`Uploaded ${done} files`);
      if (failed.length === 1) toast.error(`Couldn’t upload ${failed[0].name}`, { description: failed[0].why });
      else if (failed.length > 1) {
        // One reason for all, or each file with its own.
        const same = failed.every((x) => x.why === failed[0].why);
        const names = failed.slice(0, 3).map((x) => (same ? x.name : `${x.name} (${x.why})`)).join(", ");
        toast.error(`Couldn’t upload ${failed.length} files`, {
          description: `${names}${failed.length > 3 ? ` and ${failed.length - 3} more` : ""}${same ? `: ${failed[0].why}` : ""}`,
        });
      }
    });
  }, []);

  return (
    <UploadsContext.Provider value={{ current, waiting, finished, upload }}>
      {children}
    </UploadsContext.Provider>
  );
}

export function useUploads(): Uploads {
  const ctx = useContext(UploadsContext);
  if (!ctx) throw new Error("useUploads must be used within UploadsProvider");
  return ctx;
}
