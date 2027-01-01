# Architecture

How UniDisk turns several ordinary cloud accounts into one drive, and what it
does — and deliberately does not — keep.

## The one-line version

UniDisk is a **metadata layer with a router in front of it**. It remembers which
provider account holds each file; when bytes move, they stream straight through
the server without ever landing on its disk.

## Components

```mermaid
flowchart TB
    subgraph client["Browser"]
        SPA["React SPA<br/>TypeScript · Tailwind · shadcn/ui"]
    end

    subgraph server["UniDisk container (single Go binary)"]
        API["HTTP API<br/>internal/api"]
        RBAC["Auth & RBAC<br/>JWT · API keys · privileges"]
        POOL["Pool router<br/>internal/pool"]
        CRYPTO["Credential vault<br/>AES-256-GCM"]
        DB[("SQLite<br/>users · roles · file tree<br/>encrypted credentials")]
        REG["Provider registry<br/>internal/provider"]
    end

    subgraph providers["Your cloud accounts"]
        GD["Google Drive"]
        DB2["Dropbox"]
        OD["OneDrive"]
        BOX["Box"]
        PC["pCloud"]
        S3["S3-compatible"]
    end

    SPA -->|"/api/*"| API
    API --> RBAC
    RBAC --> POOL
    POOL --> DB
    POOL --> REG
    CRYPTO --- DB
    REG --> GD & DB2 & OD & BOX & PC & S3

    classDef store fill:#0f172a,stroke:#334155,color:#e2e8f0
    class DB store
```

Every provider is one package implementing a shared interface, so adding a
seventh is a self-contained change — the router, the API, and the credential
form all adapt from the interface and the provider's declared schema.

## Where a file actually goes

An upload in one request never touches UniDisk's disk. The server opens a reader on the request
body and a writer to the chosen provider, then copies between them.

```mermaid
sequenceDiagram
    autonumber
    actor U as User
    participant S as UniDisk
    participant R as Pool router
    participant D as SQLite
    participant P as Provider account

    U->>S: POST /api/files/upload (stream)
    S->>S: Authenticate (JWT or API key), check files.upload
    S->>R: Which account has room?
    R->>D: Read account usage + fill threshold
    R-->>S: Account #3 (round-robin, under threshold)
    S->>D: Read + decrypt account credentials
    S->>P: Stream bytes through (no disk buffering)
    P-->>S: Provider object id
    S->>D: Record name, size, parent, account, object id
    S-->>U: 201 with the new file node
```

Large files come in **parts**, each in a request of its own, so an upload can go on
after a dropped connection or a restart. UniDisk opens an upload session at the
provider (`provider.ChunkUploader`: S3 multipart, Drive resumable, sessions at
OneDrive, Dropbox and Box) and passes every part on. A part is read whole and
checked before the provider gets it, so at most one part per upload is in memory. Only when
the provider has it does the session's row in `upload_sessions` move on. The row also
holds, encrypted, what the next part needs: the provider's session, which can be
enough to write to the account, and the state of the SHA-256. If the answer gets
lost, on either side, the same part can be sent again. If a part comes in on a new
connection while an old one still seems to send it, the new one takes over.

The last part completes the object, and then the file is recorded like any other
upload, in one transaction with the end of the session. Storing a part goes on if the client leaves. If it takes over 25 seconds, as
large files can at the end, the client is told to ask again later, because many
proxies end longer requests. The job `clean_uploads` gives up sessions that weren't
continued in time, also at the provider. pCloud takes no parts, so for it they are
collected in a file on UniDisk's disk, within a limit
(`backend/internal/pool/uploads.go`, `spool.go`).

Uploads take a place before their body is read and give it back once the provider has
it (`backend/internal/api/transfers.go`). For one in parts, that's each part, so an
interrupted upload takes none. Places and running downloads are only kept in memory:
with several UniDisk processes, each would count its own.

The [tus](https://tus.io) protocol would do the same, but its server library stores
to its own backends. Passing parts on to provider sessions would mean writing one for it,
and the protocol itself is the small part.

Downloads run the same path in reverse: look up which account holds the file,
open a stream from that provider, pipe it to the client.

A `Range` request is passed on: every provider can send part of an object
(`provider.RangeReader`), so skipping through a video fetches only what's played.
Uploaded content gets a strong `ETag` made from where it's stored, because
replacing it in UniDisk always makes a new object. If someone changes the object
at the provider and its size with it, asking for a part answers 409. A change that
keeps the size goes unnoticed. What a scan found gets a weak tag, as it's
expected to change at the provider: parts of it can be read, but a broken download
of it starts over. A `<video>` element can't send the session token, so the app
asks for an address with a token of its own, for one file, one person and six
hours. What that person may open is checked again on every request
(`backend/internal/api/content.go`).

A folder is sent as a ZIP archive that's made on the way (`backend/internal/pool/zip.go`).
Entries are stored uncompressed, one after another. Only files up to 1 MiB are fetched
ahead, eight at a time, since with many small files nearly all the time goes into waiting
for providers. The answer has begun by the time a file fails, so what's missing is listed
in the archive; if the archive itself can't be finished, the connection is broken off so
that it doesn't look complete. Who can open a folder can open everything in it, so one
check covers all of it. The browser saves the archive by itself, from an address with a
token like the one for players, valid for ten minutes: held in the page first, a large one
would use up its memory.

Deleting moves an item to the **recycle bin**, unless that's turned off. Its rows
stay, with their ids, shares, links and favorites. The item and everything below
it are marked with the item's id in `files.trash_id`, and every query on `files`
leaves marked rows out; the search index doesn't contain them, so a query that
uses it and forgets this fails. The item is also taken out of its folder, which
the `trash` table remembers along with the owner, who deleted it and when it
expires. So deleting the folder for good later doesn't take the item along. The
expiry date is set when the item is deleted: changing the retention later never
shortens it. Scans still recognise the files in the bin as UniDisk's. Every hour
the server deletes for good what has expired (`backend/internal/pool/trash.go`).

Replacing a file's content always uploads a new object, and only then points the
`files` row to it. What the row had becomes a row in `file_versions`, in the same
transaction. So the file keeps its id, and with it its shares, links and
favorites, and a failed upload changes nothing. Restoring a version swaps the
two without touching the provider. The job `prune_versions` deletes the versions the
settings say not to keep, except those of files in the recycle bin
(`backend/internal/pool/versions.go`). Providers' own versioning isn't used, and
scans recognise version objects as UniDisk's.

Deleting for good goes to the providers first, for a folder with every file in it at any
depth. A record goes only once the provider has deleted the object (or no
longer has it), so nothing is forgotten while it still uses space; what a
provider won't delete stays where it was and can be tried again. The deletion
finishes even if the client leaves. To clear files on an account that no longer
works, disconnect the account, then delete them: that removes the records only.
Many providers move deleted files to their own trash, so space there may free
up later.

## Routing

Uploads are spread **round-robin across every account below a fill threshold**
(80% by default, configurable under Storage Pool → Routing, or under My storage
for roles that manage settings but don't see the pool). When every account is
above the threshold, the file goes to whichever has the most free space.

```
accounts under threshold?  ──yes──►  round-robin among them
         │
         no
         ▼
   most free space wins
```

The practical effect: connecting another free account immediately grows the
pool, and new uploads start landing there without any migration.

## What is stored where

| Data | Location | Notes |
| --- | --- | --- |
| File **contents** | Your provider accounts | Never written to UniDisk's disk |
| File **metadata** (name, size, parent, which account) | SQLite in `/data` | The map from your file tree to provider objects |
| Index of **existing provider content** | SQLite (`files` with `origin='discovered'`, `scans`) | Metadata only; rebuilt by rescanning |
| Users, roles, privileges | SQLite | Admin-managed; no open sign-up |
| Provider credentials & OAuth tokens | SQLite, **AES-256-GCM encrypted** | Key auto-generated and persisted in `/data` |
| API keys | SQLite, hashed | Shown once at creation |
| Public links | SQLite | Token, file or folder, options (the password hashed), and 90 days of uses without addresses |
| Upload requests | SQLite | Token, folder, limits, and what was sent; what waits for review is kept apart from the files |

Because `/data` holds both the database and the encryption key, it is the one
thing to back up — and the one thing to protect.

## Files and the objects that hold them

What users see and what providers store are separate tables, so that how a file is
stored can change without the file changing:

```
files ──────────┐
                ├──► representations ──► objects ──► a provider account
file_versions ──┘    original, primary    account, remote id, size, status
```

- An **object** is bytes at a provider, one row for each. `owned` says that UniDisk put
  them there; an object that a scan found is never changed or deleted.
- A **representation** says that an object holds the content of a file, or of an older
  version. Today each has one: the original, or that compressed. Copies on other
  accounts are planned.
- Everything that reads files or versions asks `pool.stored` which object to read. Files
  sent for an upload request have an object but no representation until they're accepted; their
  row in `received_files` says where they are.
- Bytes are only deleted after `store.ClaimDeletion` agreed. It refuses objects that
  UniDisk doesn't own, and of files that share an object, which UniDisk 1.0.0 could
  record for OneDrive and pCloud, only the last one takes the bytes along. (An upload that
  couldn't be recorded is deleted directly: no row knows of it.)
- `account_id` and `remote_id` in `files` and `file_versions` repeat what the primary
  representation says, written in the same transaction. They are deprecated and go with 2.0.0.

## Work in the background

What the server does on its own is a row in `jobs`, one for each kind of work
(`backend/internal/jobs`, `store/jobs.go`):

| Kind | Every hour it |
| --- | --- |
| `purge_trash` | deletes for good what has expired in the recycle bin |
| `prune_versions` | deletes older versions that the settings say not to keep |
| `clean_uploads` | gives up uploads that nobody continued |
| `forget_links` | forgets old public links and upload requests |
| `verify_objects` | asks the providers about up to 500 objects per account |
| `compress` | compresses files that are queued, also as soon as somebody asks for it |
| `clean_objects` | deletes objects that no file needs any more |

A run claims its job for 5 minutes and extends that while it's working. If the server is
killed, the next one takes the job over when that time is up, so a handler must be able to do the
same thing twice. A shutdown gives the job back right away. After a failure it's tried again in 5 minutes, then
10, 20 and so on. Other jobs run once, such as `verify_flagged` for **Check again**. Those that fail are
given up after 8 attempts and stay in the table with the error. Scans have their own
table and scheduler.

`verify_objects` (`backend/internal/pool/integrity.go`) compares the size and the
provider's checksum of an object with what was stored, or with what the provider said the
first time: a change of the same size before the first check isn't noticed. The result is the
object's `status`: `available`, `missing` or `changed`. Only the provider's own answer
that this object doesn't exist makes it missing, and only if the account as a whole still works.
An object that can't be checked gets its next turn a day later, so that it doesn't hold up the others,
and after 10 failures in a row the rest of the account waits for the next hour.

## Compression

A compressed object is in the [zstd seekable
format](https://github.com/facebook/zstd/blob/dev/contrib/seekable_format/zstd_seekable_compression_format.md)
(`backend/internal/zst`): each MiB of the content is a frame of its own, and a table at
the end has their sizes. For a part of the file, `pool.Content` reads the table and then only the frames
it needs, which are two requests to the provider. Every zstd program can decompress the whole.
What's stored is never trusted: no more than the original size is ever sent, and no frame may need more
than 1 MiB of memory.

`compress` (`backend/internal/pool/compress.go`) does one file at a time:

1. It compresses the original into a temporary file, checks the original's SHA-256, and stops
   if that doesn't save 10 %. Providers want to know the size before an upload begins.
2. It uploads that and records the object as `pending`.
3. It downloads it again, decompresses it and compares both checksums.
4. In one transaction, the representation gets the new object, unless the file was changed, deleted or
   the request withdrawn meanwhile, and the original becomes `deleting`.
5. `clean_objects` deletes the original one to two hours later, so that downloads under way can finish.

Wherever this is cut off, the file has one complete object. Objects without a file have a
`delete_after`, after which `clean_objects` removes them; one that can't be deleted waits a day, so that
others get their turn. As with uploads, a crash right between the end of an upload and step 2's record
leaves an object that UniDisk doesn't know, and the next scan lists it. The queue is the column `compress` in
`representations`, which also says why a file wasn't compressed. A file is given up after three
failures; if three in a row fail on one account, all its files wait an hour instead. After the first 16 MiB the job
estimates how much space the result needs. A file that doesn't fit is left as it is after three tries, but while
the account has originals that are about to be deleted, its files just wait. Files with a known problem at the
provider aren't compressed. The ETag of
a file stays the same, as its content does.

## Indexing existing content (discovery)

Connected accounts usually already contain files. A **scan** indexes them so
they can be browsed in the same file manager:

- Each provider implements `provider.Lister`: one page of one folder's direct
  children at a time, using only the provider's listing API.
- The scanner walks the account **breadth-first**. Each page is committed in a
  **short transaction**, together with the scan's position: the folder being
  listed, its page token, and the queue of folders still to list
  (`scan_queue`). No transaction is held open while a provider is called.
- Because the position is in the database, a scan interrupted by a restart or
  crash **resumes** from its last committed page.
- Pages are retried with backoff. A folder deleted mid-scan is skipped. A scan
  that still fails is marked `failed` with a short message (details go to the
  server log), and the existing index is left untouched.
- Index entries are `files` rows with `origin = 'discovered'`, unique per
  `(account_id, remote_id)`. That makes rescans idempotent, and objects uploaded
  through UniDisk (`origin = 'managed'`) are recognised rather than indexed
  twice.
- Entries for objects that disappeared from the provider are removed only when
  a scan **completes**.
- Discovered nodes are read-only: the API refuses to rename, move or delete
  them, or to put anything inside them, and the pool refuses to delete their provider
  objects even if asked.
- Provider names and types are untrusted. Names are stripped of control
  characters and bounded in length. Malformed MIME types are discarded. Every
  download response carries `nosniff` and a sandboxing CSP.

- Stopping a scan marks it `cancelled` first, so a page already being fetched
  can't be committed afterwards, then interrupts its worker. Nothing is removed.
- Each page commit counts the entries it added and changed (name, folder, size,
  type or modified time), and completion counts those removed.

At most two scans run at a time, one per account.

Accounts with a `sync_interval_minutes` are scanned again by themselves. Once a
minute the scanner starts a scan for each one whose last scan ended, however it
ended, at least that long ago. A provider that keeps failing is therefore tried
once per interval. Accounts that need to be reconnected are left alone.

## Search

Search filters and sorts on one index over `files` (`idx_files_search`) that
holds every column it needs, so a search never reads the table except for the
results themselves. Measured with a million files: about 1 ms for a common word,
newest first, and 0.1 to 0.2 s for one that has to go through all of them. The
index takes about 70 MB per million files.

What a caller without `files.all` may see is decided by the same check as
everywhere else, on up to 2,000 matches per request. There is a next page only
if it has something the caller can see, so that it doesn't tell of private items,
or if those 2,000 were used up before knowing. In that case the cursor stands at
an item the caller may not see, so cursors are encrypted.
A result's folders are listed from the first one the caller can open.

## Access control

Three layers guard every request:

1. **Identity** — either a session JWT (from `/api/auth/login`) or an API key
   (`X-API-Key: udk_…`).
2. **Privilege** — each endpoint requires one of `files.view`, `files.upload`,
   `files.download`, `files.delete`, `files.all`, `providers.manage`,
   `users.manage`, `roles.manage`, `settings.manage`, `shares.manage`.
3. **Access to the item** — on top of the privilege, every file route resolves
   what the caller can do with that item: *full* for the owner of its top-level
   folder and for `files.all`; *view* or *edit* when it, or a folder above it,
   is shared with the user, their role or everyone; otherwise nothing, and the
   answer is 404. One function decides (`Access` in
   `backend/internal/store/access.go`), from the `file_access` table.

Because both come from the folder an item is in, moving one can change its owner
and audience. `MoveFiles` in `backend/internal/store/move.go` decides what is
allowed, in the same transaction as the move: full access to the item, or *edit*
within the folders of its owner. A dry run makes the same move, works out who
gains or loses what, and rolls back; the UI shows that before moving. Moves into or out of a folder that is being
deleted are refused.

Storage use follows the same ownership: a file counts for the owner of its
top-level folder. The accounts and their capacity are only shown to users with
`files.all` or `providers.manage`. One exception: an indexed account's content
sits in a folder named after the account, so whoever that folder is shared with
sees the name.

Roles bundle privileges; `Admin` and `Viewer` ship built in and custom roles are
composed by ticking boxes. An API key can never hold a privilege its creator
lacks, so a key is always a narrowing of its owner's access — never an
escalation.

Public links are the one unauthenticated path to stored content. `/s/{token}` serves a
file or a folder, as long as the link isn't expired, revoked or used up, and only while
whoever made it can see the item. What isn't in the linked folder doesn't exist there. The
pages are Go templates with their own strict Content Security Policy: no scripts, nothing
loaded, and not the app. A password is stored as a bcrypt hash; knowing it gives a
signed cookie for that link's path only, and changing it makes the cookie worthless.
Downloads are counted in the same statement that checks the limit, so two visitors can't
both have the last one.

Upload requests are the one unauthenticated way in. `/u/{token}` serves a page with a small
script, allowed by its hash, that sends files through the same upload sessions as the app,
as whoever made the request. What arrives becomes a row in `received_files`, not in
`files`, so no listing, search, link or archive has to know about it. Accepting moves it over
in one transaction. The places a request has are checked in the statement that starts an
upload, and unfinished ones hold theirs. Before every part, the server checks again that the
request is open and its maker can still add to the folder. Visitors aren't told why storing
a file failed; that's in the log.

## Deployment shape

One multi-stage `Dockerfile` builds the SPA with Vite, compiles the Go binary,
and ships a single container that serves both the API and the static assets from
the same origin — so there is no CORS to configure and no second service to run.

The server detects its own public URL from the request (honoring
`X-Forwarded-Proto` / `X-Forwarded-Host`), so share links and OAuth redirects
come out right whether it is reached by IP, by domain, or through a reverse
proxy. `UNIDISK_PUBLIC_URL` overrides this when a fixed value is needed.

## The demo build

The [live demo](https://kayamii.github.io/UniDisk/) is the same React app
compiled with `VITE_DEMO=1`. In that mode the API client's single `request()`
chokepoint is redirected to an in-browser stand-in that answers the same routes
from seeded state in `localStorage` — no Go backend, no network, nothing stored
anywhere but the visitor's own browser. Production builds resolve the flag to a
constant `false`, so none of that code ships in the real image.
