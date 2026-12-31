// Compression in the demo. Mirrors backend/internal/pool/compress.go, except that
// it's done right away, and how much smaller a file gets is made up.

import { ApiError, type Compression, type CompressionSkip, type User } from "../api";
import { fileById, requireVisible } from "./access";
import type { SeedFile } from "./seed";
import { db, persist } from "./store";

const COMPRESSED = /^(image|video|audio)\/(?!.*(bmp|tiff|svg|wav|aiff|photoshop))|zip|gzip|rar|7z|officedocument|opendocument|pdf/;

function skip(f: SeedFile): CompressionSkip | undefined {
  if (COMPRESSED.test(f.mime_type) || /\.(7z|docx|gz|jpe?g|mkv|mov|mp[34]|pdf|png|pptx|rar|tgz|webm|webp|xlsx|xz|zip|zst)$/i.test(f.name)) return "type";
  if (f.size_bytes < 1 << 20) return "small";
}

const candidate = (f: SeedFile) => !f.is_dir && f.origin !== "discovered" && f.account_id != null;

function compressFile(f: SeedFile) {
  if (f.stored_bytes != null) return;
  f.not_compressed = skip(f);
  if (!f.not_compressed) f.stored_bytes = Math.round(f.size_bytes * 0.28);
}

function under(id: number): SeedFile[] {
  const file = fileById(id);
  if (!file) return [];
  return file.is_dir ? db().files.filter((f) => f.parent_id === id).flatMap((f) => under(f.id)) : [file];
}

function sum(files: SeedFile[]): Compression {
  const done = files.filter((f) => f.stored_bytes != null);
  const skipped: Compression["skipped"] = {};
  for (const f of files) if (f.not_compressed) skipped[f.not_compressed] = (skipped[f.not_compressed] ?? 0) + 1;
  return {
    files: done.length, original_bytes: done.reduce((n, f) => n + f.size_bytes, 0), stored_bytes: done.reduce((n, f) => n + f.stored_bytes!, 0),
    queued: 0, queued_bytes: 0, failing: 0, no_space: false, skipped,
  };
}

export function compression(user: User, id: number, start: boolean): Compression {
  const file = requireVisible(user, id);
  if (start && file.origin === "discovered") throw new ApiError(409, "only files uploaded through UniDisk can be compressed");
  const files = under(id).filter(candidate);
  if (start) {
    files.forEach(compressFile);
    persist();
  }
  return sum(files);
}

export const allCompression = (): Compression => ({ ...sum(db().files), skipped: undefined });

/** For the setting: files that wouldn't get smaller aren't marked. */
export function compressAll() {
  db().files.filter((f) => candidate(f) && !skip(f)).forEach(compressFile);
}
