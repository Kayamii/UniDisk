import { createContext, useCallback, useContext, useEffect, useRef, useState, type ReactNode } from "react";
import { toast } from "sonner";
import { ApiError, type UploadChoice, type UploadSession, type Visibility } from "@/lib/api";
import { LEFT, uploadFile, type Progress } from "@/lib/chunkedUpload";

/** A file that's sent from this window, or was. */
export interface UploadJob extends Progress {
  key: number;
  name: string;
  /** The file it gives new content to, if any. */
  replaces?: number;
  status: "waiting" | "sending" | "done" | "failed";
  /** Why it failed. */
  why?: string;
  /** Its session at the server, for a large file. */
  session?: string;
}

interface Uploads {
  /** In the order they were chosen. */
  jobs: UploadJob[];
  /** The file being sent, if any. */
  current: UploadJob | null;
  /** How many more files wait their turn. */
  waiting: number;
  /** Goes up when a batch is done: lists should be read again. */
  finished: number;
  /** choices: what to do with those whose names are taken; without one, they fail. */
  upload: (files: File[], folder: number | null, visibility?: Visibility, choices?: Map<File, UploadChoice>) => void;
  /** Goes on with an interrupted upload; file is the same one, chosen again. */
  resume: (session: UploadSession, file: File) => void;
  retry: (key: number) => void;
  /** Gives one up that waits or is being sent. */
  cancel: (key: number) => void;
  /** Takes what's over off the list. */
  clear: () => void;
}

const UploadsContext = createContext<Uploads | null>(null);

interface Order {
  file: File;
  folder: number | null;
  visibility?: Visibility;
  choice?: UploadChoice;
  session?: UploadSession;
}

let lastKey = 0;

/**
 * UploadsProvider sends files one after another. It lives above the pages, so
 * uploads carry on, and stay visible, while the user moves around. Mount it
 * per signed-in user: when it unmounts, sending stops and what's still waiting
 * is dropped, so nothing is sent as someone else.
 */
export function UploadsProvider({ children }: { children: ReactNode }) {
  const [jobs, setJobs] = useState<UploadJob[]>([]);
  const [finished, setFinished] = useState(0);
  const queue = useRef<Promise<void>>(Promise.resolve());
  const orders = useRef(new Map<number, { order: Order; stop: AbortController }>());
  const gone = useRef(false);

  useEffect(() => {
    const all = orders.current;
    gone.current = false;
    return () => {
      gone.current = true;
      all.forEach(({ stop }) => stop.abort(LEFT));
    };
  }, []);

  const change = useCallback((key: number, to: Partial<UploadJob>) =>
    setJobs((all) => all.map((j) => (j.key === key ? { ...j, ...to } : j))), []);
  const drop = useCallback((key: number) => {
    orders.current.delete(key);
    setJobs((all) => all.filter((j) => j.key !== key));
  }, []);

  const send = useCallback((batch: Order[]) => {
    const keys = batch.map((order) => {
      orders.current.set(++lastKey, { order, stop: new AbortController() });
      return lastKey;
    });
    setJobs((all) => [...all, ...batch.map(({ file, choice, session }, i): UploadJob => ({
      key: keys[i], name: choice?.name ?? file.name, replaces: choice?.replace, status: "waiting", session: session?.id,
      loaded: session?.offset ?? 0, total: file.size, bps: 0,
    }))]);
    queue.current = queue.current.then(async () => {
      const done: Order[] = [];
      const failed: { name: string; why: string }[] = [];
      for (const key of keys) {
        if (gone.current) return;
        const entry = orders.current.get(key);
        if (!entry) continue; // cancelled while it waited
        const { order, stop } = entry;
        change(key, { status: "sending" });
        try {
          await uploadFile({
            file: order.file, parent: order.folder, visibility: order.visibility, choice: order.choice, session: order.session,
            signal: stop.signal, onSession: (id) => change(key, { session: id }),
          }, (p) => change(key, { retrying: undefined, ...p }));
          done.push(order);
          orders.current.delete(key); // so that the file can be freed
          change(key, { status: "done", loaded: order.file.size, retrying: undefined });
        } catch (e) {
          if (stop.signal.aborted) {
            drop(key);
            continue;
          }
          // One bad file (a name that's taken, say) doesn't stop the others.
          const why = e instanceof ApiError ? e.message : "Upload failed";
          failed.push({ name: order.file.name, why });
          change(key, { status: "failed", why, retrying: undefined });
        }
      }
      if (gone.current) return;
      setFinished((n) => n + 1);
      if (done.length === 1) {
        const [{ choice, file }] = done;
        toast.success(`Uploaded ${choice?.replace != null ? "a new version of " : ""}${choice?.name ?? file.name}`);
      }
      else if (done.length > 1) toast.success(`Uploaded ${done.length} files`);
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
  }, [change, drop]);

  const upload = useCallback((files: File[], folder: number | null, visibility?: Visibility, choices?: Map<File, UploadChoice>) =>
    send(files.map((file) => ({ file, folder, visibility, choice: choices?.get(file) }))), [send]);
  const resume = useCallback((session: UploadSession, file: File) =>
    send([{ file, folder: session.parent_id, session }]), [send]);
  const retry = useCallback((key: number) => {
    const entry = orders.current.get(key);
    if (!entry) return;
    drop(key);
    send([entry.order]); // it finds its session by itself, if that's still there
  }, [drop, send]);
  const cancel = useCallback((key: number) => {
    const entry = orders.current.get(key);
    entry?.stop.abort();
    setJobs((all) => {
      const waits = all.find((j) => j.key === key)?.status === "waiting";
      if (waits) orders.current.delete(key);
      return waits ? all.filter((j) => j.key !== key) : all;
    });
  }, []);
  const clear = useCallback(() => setJobs((all) => {
    const over = (j: UploadJob) => j.status === "done" || j.status === "failed";
    all.filter(over).forEach((j) => orders.current.delete(j.key));
    return all.filter((j) => !over(j));
  }), []);

  const current = jobs.find((j) => j.status === "sending") ?? null;
  const waiting = jobs.filter((j) => j.status === "waiting").length;
  return (
    <UploadsContext.Provider value={{ jobs, current, waiting, finished, upload, resume, retry, cancel, clear }}>
      {children}
    </UploadsContext.Provider>
  );
}

export function useUploads(): Uploads {
  const ctx = useContext(UploadsContext);
  if (!ctx) throw new Error("useUploads must be used within UploadsProvider");
  return ctx;
}
