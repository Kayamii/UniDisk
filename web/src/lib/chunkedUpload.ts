// Large files are sent in chunks, so that an upload goes on after the
// connection broke off, or after a reload once the same file is chosen again.

import { api, ApiError, getToken, idsOf, type UploadChoice, type UploadSession, type Visibility } from "./api";
import { isDemo } from "./demo";

/** Smaller files are sent in one request: starting over costs little then. */
export const CHUNKED_FROM = 16 * 1024 * 1024;

/** How often sending is tried again without getting any further. */
const RETRIES = 8;
const LONGEST_WAIT = 30_000;
/** An upload from before that gets nowhere is started over after so many. */
const RETRIES_OLD = 3;
/** A connection on which nothing has moved for so long is given up. */
const STALLED = 60_000;

export interface Progress {
  loaded: number;
  total: number;
  bps: number;
  /** Why it's about to try again: no connection, the server couldn't store it, or others go first. */
  retrying?: "connection" | "server" | "turn";
}

type OnProgress = (p: Progress) => void;

export interface SendOptions {
  file: File;
  parent: number | null;
  visibility?: Visibility;
  choice?: UploadChoice;
  /** Aborting it gives the upload up, also at the server unless the reason is LEFT. */
  signal: AbortSignal;
  /**
   * An upload to go on with: this is the same file, says the user. It's never
   * started over, as whom to share it with, say, is only known at the server.
   */
  session?: UploadSession;
  /** Tells the id of its session at the server, if it has one. */
  onSession?: (id: string) => void;
}

/** Nobody is here to send it any more (they signed out), but it may go on later. */
export const LEFT = "left";

/** How long after a 429 to ask again. The server has waited for a while, too. */
const NEXT_TURN = 5000;

export async function uploadFile(o: SendOptions, onProgress: OnProgress): Promise<void> {
  const inChunks = !isDemo && (o.session || o.file.size >= CHUNKED_FROM);
  if (inChunks && await sendInChunks(o, onProgress)) return;
  for (;;) {
    try {
      await api.upload(o.file, o.parent, onProgress, o.visibility, o.choice, o.signal);
      return;
    } catch (e) {
      // Too many at a time, from another window say: its turn comes.
      if (!(e instanceof ApiError) || e.status !== 429) throw e;
      onProgress({ loaded: 0, total: o.file.size, bps: 0, retrying: "turn" });
      await sleep(NEXT_TURN, o.signal);
    }
  }
}

// ---- what to go on with after a reload ----

const STORAGE_KEY = "unidisk_uploads";
const REMEMBERED = 100;

interface Remembered {
  id: string;
  /** When this browser last sent a part of it. */
  at: number;
}

function remembered(): Record<string, Remembered> {
  try {
    return JSON.parse(localStorage.getItem(STORAGE_KEY) ?? "{}");
  } catch {
    return {};
  }
}

function remember(key: string, id: string) {
  const { [key]: _, ...others } = remembered();
  store([...Object.entries(others).slice(-REMEMBERED + 1), [key, { id, at: Date.now() }]]);
}

/** Forgets an upload under every key: it may have gone on from the Transfers page. */
const forget = (id: string) => store(Object.entries(remembered()).filter(([, r]) => r.id !== id));

function store(entries: [string, Remembered][]) {
  try {
    localStorage.setItem(STORAGE_KEY, JSON.stringify(Object.fromEntries(entries)));
  } catch {
    // Full or turned off: it only can't go on after a reload.
  }
}

/** The same file going to the same place has the same key. */
const keyOf = (file: File, parent: number | null, visibility?: Visibility, choice?: UploadChoice) =>
  JSON.stringify([file.name, file.size, file.lastModified, parent, choice?.replace ?? null, !!choice?.rename,
    visibility && [visibility.mode, visibility.permission, idsOf(visibility, "user"), idsOf(visibility, "role")]]);

// ---- sending ----

/** What an upload that was cancelled ends with. */
const cancelled = () => new ApiError(0, "upload cancelled");

const sleep = (ms: number, signal: AbortSignal) => new Promise<void>((resolve, reject) => {
  if (signal.aborted) return reject(cancelled());
  const stop = () => { clearTimeout(timer); reject(cancelled()); };
  const timer = setTimeout(() => { signal.removeEventListener("abort", stop); resolve(); }, ms);
  signal.addEventListener("abort", stop, { once: true });
});

/** Waits before a try; without a network, until there is one again. */
async function backOff(failures: number, signal: AbortSignal) {
  while (!navigator.onLine) await sleep(500, signal);
  await sleep(Math.min(LONGEST_WAIT, 1000 * 2 ** Math.max(0, failures - 1)), signal);
}

/** Trying again can help: no answer, or one that isn't about what was sent. */
const passing = (status: number) => [0, 408, 422, 429, 500, 502, 503, 504].includes(status) || (status >= 520 && status <= 524);

/** Returns false if the server can't take this file in chunks. */
async function sendInChunks(o: SendOptions, onProgress: OnProgress): Promise<boolean> {
  const { file, signal } = o;
  const key = o.session ? null : keyOf(file, o.parent, o.visibility, o.choice);
  let session: UploadSession | null = null;
  let failures = 0; // in a row, without getting any further
  let reached = 0;
  let old = false; // it goes on with one from before
  let startedAt = Date.now();
  let startedFrom = 0;
  const report = (loaded: number, retrying?: Progress["retrying"]) => onProgress({
    loaded, total: file.size, retrying,
    bps: retrying ? 0 : (loaded - startedFrom) / Math.max(0.001, (Date.now() - startedAt) / 1000),
  });

  for (;;) {
    try {
      if (signal.aborted) throw cancelled();
      session ??= await begin(o, key, (from, isOld) => {
        [startedAt, startedFrom, reached, old] = [Date.now(), from, from, isOld];
      });
      if (!session) return false;
      if (session.status === "completed") {
        forget(session.id);
        return true;
      }
      if (session.status === "failed") {
        forget(session.id);
        throw new ApiError(409, session.error || "upload failed");
      }
      if (session.busy) {
        // The provider is still storing the last chunk.
        report(Math.min(session.offset + session.chunk_size, file.size));
        await sleep(2000, signal);
        session = await api.uploadSession(session.id);
      } else {
        session = await sendChunk(session, file, report, signal);
        if (key) remember(key, session.id);
      }
      if (session.offset > reached) [reached, failures, old] = [session.offset, 0, false];
      else if (session.status === "active" && !session.busy) {
        throw new ApiError(502, session.error || "the storage provider returned an error");
      }
    } catch (e) {
      if (signal.aborted) {
        if (session && signal.reason !== LEFT) {
          forget(session.id);
          await api.cancelUpload(session.id).catch(() => {}); // else it expires
        }
        throw cancelled();
      }
      if (!(e instanceof ApiError) || !passing(e.status)) {
        throw e instanceof ApiError && e.status === 404 && session ? expired(session.id) : e;
      }
      if (e.status === 429) {
        report(session?.offset ?? 0, "turn");
        await sleep(NEXT_TURN, signal).catch(() => {}); // cancelled: see above
        [startedAt, startedFrom] = [Date.now(), session?.offset ?? 0];
        continue;
      }
      if (navigator.onLine) failures++;
      if (key && old && session && e.status === 502 && failures > RETRIES_OLD) {
        // Its storage account may be full or gone. A new upload can go to another.
        await api.cancelUpload(session.id).catch(() => {});
        forget(session.id);
        [session, failures] = [null, 0];
        continue;
      }
      if (failures > RETRIES) {
        throw new ApiError(e.status, session
          ? `${e.message}. What was sent is kept: choose the same file again to go on.`
          : e.message);
      }
      report(session?.offset ?? 0, e.status === 0 ? "connection" : "server");
      await backOff(failures, signal).catch(() => {}); // cancelled: see above
      // How far did it get? Something may have arrived without an answer.
      if (session) {
        const last: UploadSession = session;
        session = await api.uploadSession(last.id).catch((e2) => {
          if (e2 instanceof ApiError && !passing(e2.status)) throw e2.status === 404 ? expired(last.id) : e2;
          return last;
        });
        [startedAt, startedFrom] = [Date.now(), session.offset];
      }
    }
  }
}

function expired(id: string) {
  forget(id);
  return new ApiError(404, "this upload has expired; please upload the file again");
}

/** One that completed so long after its last part from here is another upload. */
const JUST_NOW = 3_600_000;

/** Goes on with an upload of the same file, or starts one if there's a key. */
async function begin({ file, parent, visibility, choice, onSession, session: known }: SendOptions, key: string | null,
  from: (offset: number, old: boolean) => void): Promise<UploadSession | null> {
  if (known || !key) {
    const session = await api.uploadSession(known!.id).catch((e) => {
      throw e instanceof ApiError && e.status === 404 ? expired(known!.id) : e;
    });
    from(session.offset, true);
    return session;
  }
  const { id, at } = remembered()[key] ?? {};
  if (id) {
    const old = await api.uploadSession(id).catch((e) => {
      if (e instanceof ApiError && e.status === 404) return null;
      throw e;
    });
    // One that's completed is this file if the page was closed before it knew.
    if (old && (old.status === "active" || (old.status === "completed" && old.file && Date.now() - at! < JUST_NOW))) {
      onSession?.(old.id);
      from(old.offset, true);
      return old;
    }
    forget(id);
  }
  try {
    const session = await api.startUpload(file, parent, visibility, choice);
    remember(key, session.id);
    onSession?.(session.id);
    from(0, false);
    return session;
  } catch (e) {
    if (e instanceof ApiError && e.status === 501) return null;
    throw e;
  }
}

async function sendChunk(session: UploadSession, file: File, report: (loaded: number) => void, signal: AbortSignal): Promise<UploadSession> {
  const { offset } = session;
  const end = Math.min(offset + session.chunk_size, file.size);
  let bytes: ArrayBuffer;
  try {
    bytes = await file.slice(offset, end).arrayBuffer();
  } catch {
    throw new ApiError(400, "the file can’t be read any more; it may have been changed or moved");
  }
  const headers: Record<string, string> = { "Content-Type": "application/octet-stream", "Content-Range": `bytes ${offset}-${end - 1}/${file.size}` };
  // Browsers only have this over HTTPS and on localhost.
  if (crypto.subtle) {
    const sum = new Uint8Array(await crypto.subtle.digest("SHA-256", bytes));
    headers["Upload-Checksum"] = "sha256=" + Array.from(sum, (b) => b.toString(16).padStart(2, "0")).join("");
  }
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest(); // fetch() can't tell how much was sent
    xhr.open("PUT", `/api/uploads/${session.id}`);
    for (const [k, v] of Object.entries(headers)) xhr.setRequestHeader(k, v);
    const token = getToken();
    if (token) xhr.setRequestHeader("Authorization", `Bearer ${token}`);
    let stalled = setTimeout(() => xhr.abort(), STALLED);
    const moved = () => {
      clearTimeout(stalled);
      stalled = setTimeout(() => xhr.abort(), STALLED);
    };
    xhr.upload.onprogress = (e) => {
      moved();
      report(offset + e.loaded);
    };
    const stop = () => xhr.abort();
    signal.addEventListener("abort", stop);
    xhr.onloadend = () => {
      clearTimeout(stalled);
      signal.removeEventListener("abort", stop);
    };
    xhr.onload = () => {
      let data: (UploadSession & { error?: string }) | undefined;
      try {
        data = JSON.parse(xhr.responseText);
      } catch {
        // Not from UniDisk: a proxy's own page, say.
      }
      // Also after a chunk that wasn't the next one, it says where it is.
      if (data?.id && (xhr.status < 300 || xhr.status === 409 || data.status === "failed")) resolve(data);
      else reject(new ApiError(xhr.status, data?.error ?? (xhr.status === 413
        ? "a part of the file is larger than a proxy in front of UniDisk allows" : `upload failed (${xhr.status})`)));
    };
    xhr.onerror = xhr.onabort = () => reject(new ApiError(0, "The connection broke off"));
    if (signal.aborted) reject(cancelled());
    else xhr.send(bytes);
  });
}
