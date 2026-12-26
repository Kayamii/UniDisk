// A small ZIP writer for folder downloads. Like the server's archives, they hold
// files as they are, not compressed.

export interface ZipEntry {
  /** A folder's ends with a slash. */
  path: string;
  at: Date;
  content?: Uint8Array<ArrayBuffer>;
}

const CRC = Uint32Array.from({ length: 256 }, (_, n) => {
  for (let k = 0; k < 8; k++) n = n & 1 ? 0xedb88320 ^ (n >>> 1) : n >>> 1;
  return n;
});
const crc32 = (b: Uint8Array) => ~b.reduce((c, x) => CRC[(c ^ x) & 255] ^ (c >>> 8), ~0) >>> 0;

const bytes = (length: number) => (v: number) => Array.from({ length }, (_, i) => Math.floor(v / 256 ** i) & 255);
const [u16, u32] = [bytes(2), bytes(4)];
const text = new TextEncoder();
const UTF8_NAMES = 0x800;

export function makeZip(entries: ZipEntry[]): Blob {
  const files: Uint8Array<ArrayBuffer>[] = [];
  const directory: Uint8Array<ArrayBuffer>[] = [];
  let at = 0;
  for (const { path, at: when, content = new Uint8Array() } of entries) {
    const name = text.encode(path);
    const time = (when.getHours() << 11) | (when.getMinutes() << 5) | (when.getSeconds() >> 1);
    const date = ((when.getFullYear() - 1980) << 9) | ((when.getMonth() + 1) << 5) | when.getDate();
    // What both headers of a file have in common.
    const about = [...u16(20), ...u16(UTF8_NAMES), ...u16(0), ...u16(time), ...u16(date),
      ...u32(crc32(content)), ...u32(content.length), ...u32(content.length), ...u16(name.length), ...u16(0)];
    const header = Uint8Array.from([...u32(0x04034b50), ...about, ...name]);
    files.push(header, content);
    directory.push(Uint8Array.from([...u32(0x02014b50), ...u16(20), ...about, ...u16(0), ...u16(0), ...u16(0), ...u32(0), ...u32(at), ...name]));
    at += header.length + content.length;
  }
  const size = directory.reduce((n, d) => n + d.length, 0);
  const end = Uint8Array.from([...u32(0x06054b50), ...u16(0), ...u16(0), ...u16(entries.length), ...u16(entries.length), ...u32(size), ...u32(at), ...u16(0)]);
  return new Blob([...files, ...directory, end], { type: "application/zip" });
}
