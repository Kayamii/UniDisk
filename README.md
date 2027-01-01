<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/brand/unidisk-wordmark-on-dark.svg">
  <img src="docs/brand/unidisk-wordmark-on-light.svg" alt="UniDisk" height="72">
</picture>

# UniDisk — Infinite Cloud Storage

### ♾️ Turn unlimited free cloud accounts into one giant unified drive.

**Self-hosted storage aggregation.** Connect as many Google Drive, Dropbox,
OneDrive, Box, pCloud, and S3-compatible accounts as you want, and use them
together as a single, ever-growing storage pool — need more space? Just connect
another account. UniDisk stores only **metadata and orchestration**; your files
stay in your own provider accounts.

[![Publish](https://github.com/Kayamii/UniDisk/actions/workflows/publish.yml/badge.svg)](https://github.com/Kayamii/UniDisk/actions/workflows/publish.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Docker](https://img.shields.io/badge/ghcr.io-unidisk-blue?logo=docker)](https://github.com/Kayamii/UniDisk/pkgs/container/unidisk)

### [▶ Try the live demo](https://kayamii.github.io/UniDisk/)

*Runs entirely in your browser — no install, no sign-up, no server.*

</div>

---

## What it does

You probably have free space scattered across several cloud accounts — a couple
of Google accounts, a Dropbox, a OneDrive. UniDisk pools them into **one
filesystem**: you upload a file, it's automatically placed on whichever account
has room; you browse, search, preview, and download everything from one place,
without caring where each file physically lives.

```
 Google Drive (15 GB)  ┐
 Google Drive (15 GB)  ├──►  UniDisk pool  ──►  one unified drive, 37 GB total
 OneDrive     (5 GB)   │     files spread automatically across accounts
 Dropbox      (2 GB)   ┘
```

## Features

- **6 provider types** — Google Drive, Dropbox, OneDrive, Box, pCloud, and any
  **S3-compatible** store (Amazon S3, Backblaze B2, Wasabi, Cloudflare R2,
  MinIO, DigitalOcean Spaces).
- **Multiple accounts per provider** — connect as many Google/Dropbox/… accounts
  as you like; they all add to the pool.
- **One-click "Connect"** for OAuth providers, plus a manual-credentials form for
  S3 — the dashboard renders each provider's form from a declared schema and
  verifies it live before saving.
- **Smart routing** — new files are spread **round-robin** across accounts below
  a configurable fill threshold; when all are near-full it falls back to the one
  with the most free space.
- **Stream-through transfers** — bytes stream user ⇄ server ⇄ provider with no
  disk buffering, with live upload speed and download progress.
- **Uploads that go on** — a large file is sent in parts, so a dropped connection
  costs seconds, not the whole upload. [How it works](#large-uploads).
- **File manager** — folders, drag-and-drop upload, search, grid/list views,
  move, rename, delete, recent files, favorites, and in-app **preview** (images, PDF, video, audio, text/code).
- **Folder downloads** — save a folder as one ZIP archive.
  [How it works](#folder-downloads).
- **Recycle bin** — deleted files and folders can be restored for 30 days, or as
  long as you choose. [How it works](#recycle-bin).
- **File versions** — replace a file and the one it was stays available as an
  older version, to download or restore. [How it works](#file-versions).
- **Indexes what's already there** — scan a connected account and the files it
  already holds appear in the file manager, read-only, next to your uploads.
  Nothing is downloaded, moved or changed in the provider.
- **RBAC** — built-in **Admin** and **Viewer** roles plus custom roles with
  granular privileges; admin-managed users with forced first-login password
  change. No open sign-up.
- **API keys** — generate scoped keys (file permissions only, never exceeding
  yours) to use UniDisk as storage from apps, scripts, and web servers.
- **Public links** — for files and folders, with an expiry, a password and a
  download limit if you like, via the UI or the API. See and revoke them in one place.
- **Upload requests** — a link where people without an account send files into one of
  your folders, and you review what arrives. [How it works](#upload-requests).
- **Encryption at rest** — provider credentials/tokens are AES-256-GCM encrypted
  in the database.
- **Single binary, single container** — Go backend + React SPA, SQLite storage.
  Works by IP or DNS, with or without a reverse proxy, no config required.

## Screenshots

> Every screen below is in the [live demo](https://kayamii.github.io/UniDisk/) —
> click through it yourself instead of taking the pictures' word for it.

### One file manager over every account

Folders, drag-and-drop upload, search, sorting, favorites, grid/list views, move,
rename, delete. Nothing here tells you which cloud account a file lives on,
because you don't need to know.

![File manager](docs/screenshots/files.png)

<details>
<summary>Grid view &amp; light theme</summary>

![Grid view](docs/screenshots/files-grid.png)

![Light theme](docs/screenshots/files-light.png)

</details>

### The pool: separate accounts, one capacity

Five free tiers add up to one 87 GB drive. Connect another account and the total
grows — no migration, no reshuffling. The fill threshold below drives which
account each new upload is routed to. The same page shows what takes the space,
by type, and the largest files.

![Storage pool](docs/screenshots/pool.png)

Everyone else sees their own storage instead: how much they keep, of what kind,
and their largest files.

![My storage](docs/screenshots/my-storage.png)

### Mistakes can be undone

Deleted files wait in the recycle bin, and a file you replace keeps what it
contained as older versions. Both can be restored, with their sharing and links.

| Recycle bin | Version history |
| --- | --- |
| ![Recycle bin](docs/screenshots/recycle-bin.png) | ![Version history](docs/screenshots/version-history.png) |

### In-app preview

Images, PDF, video, audio, and text/code render without downloading first.

![File preview](docs/screenshots/preview.png)

### Connect providers

OAuth providers are one click. S3-compatible stores use a credential form
rendered from the provider's declared schema — and verified live before the
account is saved.

| Connected accounts | Adding one |
| --- | --- |
| ![Providers](docs/screenshots/providers.png) | ![Add provider](docs/screenshots/add-provider.png) |

### Users, roles, and keys

Built-in Admin and Viewer roles, plus custom roles composed from granular
privileges. API keys are scoped to file permissions and can never exceed the
privileges of whoever created them.

| Roles | Users |
| --- | --- |
| ![Roles](docs/screenshots/roles.png) | ![Users](docs/screenshots/users.png) |

![API keys](docs/screenshots/api-keys.png)

### Private by default, shared on purpose

New files are yours alone unless you say otherwise, right where you upload them.
Share with people, whole roles or everyone, to view or to edit, and make public
links that expire, all from one dialog.

| Choose who sees an upload | Share a folder | Files and public links |
| --- | --- | --- |
| ![Upload](docs/screenshots/upload-visibility.png) | ![Share a folder](docs/screenshots/share-folder.png) | ![Public link](docs/screenshots/share-link.png) |

![Shared with me](docs/screenshots/shared-with-me.png)

### Links in both directions

Public links lead to a file or a whole folder, with a password or a download limit
if you like. An upload request is the other way round: people without an account
send files into one of your folders, and you look at them before they're added.

| Public links | Review what was sent |
| --- | --- |
| ![Public links](docs/screenshots/public-links.png) | ![Review](docs/screenshots/upload-requests.png) |

---

## Live demo

**<https://kayamii.github.io/UniDisk/>** — the real frontend, running with no
backend at all.

- **Nothing is stored on a server.** The demo build swaps the API client for an
  in-browser stand-in; everything you do is answered locally and saved to *your*
  browser's `localStorage`. No account, no data collection, nothing transmitted.
- **It behaves like the real thing.** Upload files (they preview and download for
  real), create folders, connect a fake provider, mint an API key, edit roles —
  the state persists across reloads and is visible only to you.
- **Reset any time** with the *Reset demo* button in the banner.
- Seeded files are metadata only, so previewing one shows a placeholder rather
  than invented content. Upload your own file to see a real preview.

Run it locally with `cd web && npm install && npm run dev:demo`.

---

## Quick start (Docker)

```bash
# 1. Get the compose file and an env file
git clone https://github.com/Kayamii/UniDisk.git
cd UniDisk
cp .env.example .env        # then edit .env (at least the admin password)

# 2. Run
docker compose up -d
```

Open **http://localhost:8080** and sign in with the admin credentials from your
`.env` (default `admin@unidisk.local` / `changeme123`). Then go to **Providers →
Add provider** to connect storage.

> Port 8080 already taken? Set `UNIDISK_PORT=8081` in your `.env` and use that.

### Or run the prebuilt image

```bash
docker run -d --name unidisk \
  -p 8080:8080 \
  -v unidisk-data:/data \
  -e UNIDISK_ADMIN_EMAIL=admin@example.com \
  -e UNIDISK_ADMIN_PASSWORD='choose-a-strong-password' \
  ghcr.io/kayamii/unidisk:latest
```

Images are published to **GitHub Container Registry** (`ghcr.io/kayamii/unidisk`)
and, if configured, **Docker Hub** (`kayamii/unidisk`) on each release, for
`linux/amd64` and `linux/arm64`. `:latest` is the newest release; pin a version
(e.g. `:1.0.0`) for predictable upgrades. `:main` tracks unreleased changes on
`main` and is not meant for production.

---

## Configuration

All configuration is via environment variables (see [`.env.example`](.env.example)).
Everything is optional except the bootstrap admin on first run.

| Variable | Default | Purpose |
| --- | --- | --- |
| `UNIDISK_ADMIN_EMAIL` / `UNIDISK_ADMIN_PASSWORD` | `admin@unidisk.local` / `changeme123` | Seeds the first admin on first boot. The only way to create the initial account. |
| `UNIDISK_JWT_SECRET` | random each boot | Signs session tokens. **Set a fixed value in production** or users are logged out on restart. |
| `UNIDISK_ENCRYPTION_KEY` | auto-generated, persisted | Encrypts provider credentials at rest. Leave empty to auto-manage. |
| `UNIDISK_PUBLIC_URL` | auto-detected | Force a fixed base URL for share links / OAuth redirects. Empty = detect from the request (works by IP, DNS, or behind a proxy). |
| `UNIDISK_TRUSTED_PROXIES` | empty | Reverse proxies (IPs or CIDR ranges, comma-separated) whose `X-Forwarded-For` identifies the client: for throttling failed sign-ins, wrong passwords of public links and files sent for upload requests, and to tell a link's visitors apart. Set it behind a proxy, to the proxy's own address (e.g. `172.18.0.5`) rather than a wide range, and publish UniDisk's port on `127.0.0.1` only. |
| `UNIDISK_ADDR` | `:8080` | Listen address inside the container. |
| `UNIDISK_DATA_DIR` | `/data` | Where the SQLite DB and key file live (mount a volume here). |
| `UNIDISK_UPLOAD_SPOOL_GB` | `10` | How much disk space in the data directory [large uploads to pCloud](#large-uploads) may use while their parts come in. `0` turns that off; they're then sent in one request. |
| Provider OAuth apps | — | See [Adding providers](#adding-providers). |

---

## Adding providers

In the dashboard: **Providers → Add provider → pick one**. There are two styles:

- **OAuth "Connect"** (Google Drive, Dropbox, OneDrive, Box, pCloud) — you, the
  operator, register an OAuth app once and set its id/secret as env vars; users
  then connect accounts with a single click. The Connect button only appears
  once the app credentials are configured.
- **Manual credentials** (S3-compatible) — users paste access keys directly; no
  operator setup needed.

For any OAuth provider, register this **redirect URI** in its console (use the
exact URL you access UniDisk at):

```
<your-url>/api/oauth/<provider>/callback
```

| Provider | Env vars | Where to create the app | Redirect URI path |
| --- | --- | --- | --- |
| Google Drive | `UNIDISK_GOOGLE_CLIENT_ID`, `UNIDISK_GOOGLE_CLIENT_SECRET` | [Google Cloud Console](https://console.cloud.google.com/) → APIs & Services → Credentials (enable the Drive API) | `/api/oauth/googledrive/callback` |
| Dropbox | `UNIDISK_DROPBOX_APP_KEY`, `UNIDISK_DROPBOX_APP_SECRET` | [Dropbox App Console](https://www.dropbox.com/developers/apps) (Scoped access, Full Dropbox) | `/api/oauth/dropbox/callback` |
| OneDrive | `UNIDISK_ONEDRIVE_CLIENT_ID`, `UNIDISK_ONEDRIVE_CLIENT_SECRET` | [Azure Portal](https://portal.azure.com/) → App registrations (Files.ReadWrite, offline_access) | `/api/oauth/onedrive/callback` |
| Box | `UNIDISK_BOX_CLIENT_ID`, `UNIDISK_BOX_CLIENT_SECRET` | [Box Developer Console](https://app.box.com/developers/console) | `/api/oauth/box/callback` |
| pCloud | `UNIDISK_PCLOUD_CLIENT_ID`, `UNIDISK_PCLOUD_CLIENT_SECRET` | [pCloud My Apps](https://docs.pcloud.com/) | `/api/oauth/pcloud/callback` |
| S3-compatible | _none_ | Per-account: access key, secret, bucket, region, endpoint | _manual form_ |

> **Connecting multiple accounts of the same provider** just works — click
> Connect again and choose a different account. (Note: Google's consent screen
> in "Testing" mode only allows emails you add as *Test users*.)

> **S3-compatible endpoints:** leave the endpoint blank for Amazon S3; for others
> use their endpoint, e.g. Backblaze `https://s3.us-west-001.backblazeb2.com`,
> Cloudflare R2 `https://<account>.r2.cloudflarestorage.com`, MinIO your server.
>
> Object stores report neither a quota nor usage, so an S3 account counts as
> unlimited, and its "used" figure is the total size of the files UniDisk knows
> in the bucket: those uploaded through UniDisk, plus those found by
> [indexing](#index-files-already-in-your-accounts). Objects added or deleted some
> other way are reflected after the next scan (an object UniDisk uploaded and
> someone then deleted directly in the bucket keeps counting until it is
> deleted in UniDisk too).

---

## Usage

### Users & roles
The first admin is seeded from env. Admins create users under **Users**, assign a
role, and set a temporary password (the user must change it at first login).
Define custom roles under **Roles** by ticking privileges:
`files.view`, `files.upload`, `files.download`, `files.delete`, `files.all`,
`providers.manage`, `users.manage`, `roles.manage`, `settings.manage`, `shares.manage`.

**Sharing.** Uploading at the top level asks who can see the files: only you,
everyone, or specific people and roles. Later, choose **Share** in an item's
menu to add people or roles, open it to everyone, or make a public link;
changes save as you make them. What others share with you is under **Shared**,
along with what you share. Admins see everyone's files, with their owners, and
can switch to just their own; they set what new files start as under
**Storage Pool → New files**.

**Storage.** Admins (`files.all` or `providers.manage`) see the pool: every
account, how full it is, **What's stored** by type, uploaded or indexed, and
**Usage by user**. With `files.all`, they also see the largest files. In a large
pool, the totals can be a minute old. Everyone else sees **My
storage**: how much they store, by type, their largest files, and how much room
is left. Files count for the owner of the top-level folder they're in, so what
others add to your folder counts for you. Content indexed from a provider
counts for nobody.

**Who sees which files.** Files are private to the person who uploaded them.
Everything inside a top-level folder belongs to that folder's owner, so files
others add to your folder are yours to manage, and what someone adds to a
folder shared with them stays in your folder if you stop sharing it. Users
with `files.all` (the Admin role has it) see and manage every file. Others reach someone else's
files only when they're shared with them, their role, or everyone; a share
covers everything inside a folder. A *view* share allows browsing and
downloading; an *edit* share also allows adding to the folder and changing
what's inside it, but not the shared folder itself. The role's privileges
still apply on top: a Viewer can't upload even with an edit share. Content
indexed from a provider is visible to `files.all` users until it's shared.
Anything else answers 404, so private files can't be discovered by id.
A [public link](#public-links) works only while the person who created it can still see
the item, and may download files. Deleting a user keeps their files and connected accounts: they move to
whoever deleted them. Note that whoever can manage roles or users can
give themselves `files.all`, so treat those privileges as full access to
files.

### Sorting and filtering a folder
Click **Name**, **Size** or **Modified** above the list to order by it, and again
to turn the order round. The menu above the list does the same, also in the grid
and on phones, and can group files by type. Folders always come first. The order
is kept for every folder, in that browser. The lists of shared items keep
their own order, newest share first.

The menu next to it shows only one type of file, in the folder you're in. To find
a type in every folder, use the [search filters](#search).

### Recycle bin

Deleting a file or folder moves it to the **Recycle bin**. Restoring it puts it
back in its folder with everything in it, its sharing, public links and
favorites; until then its links don't work and nobody finds it. If the folder is
gone, or belongs to someone else by now, it goes to its owner's top level. If
another item has its name by then, it becomes "name (restored)".

What's in the bin is deleted for good after 30 days, also from the storage
provider. Until then **it still takes up space there**. You can delete single
items for good or empty the bin yourself. If a provider won't delete a file, it
stays in the bin; once its time is up, UniDisk tries again every hour.

You see your own items there, and what you deleted in folders others share with
you for as long as you can edit those. You can restore both, but only the owner,
or someone with `files.all`, can delete them for good. The bin needs
`files.delete`; with `files.all` you can also see everyone's.

**Storage Pool** says how much is in the bin, and with `settings.manage` you
choose there how long things are kept. A change only counts for what's deleted
from then on. With the bin off, deleting is permanent right away; what was in it
stays until its date. Files found by a [scan](#index-files-already-in-your-accounts)
can't be deleted from UniDisk, so they never end up there.

### File versions

When you upload a file whose name is already taken in the folder, UniDisk asks:

- **Replace** it. It stays the same file, with its sharing, public links and
  favorites, and what it contained is kept as an older version.
- **Keep both**: the new one becomes "name (2)".
- **Skip** it, if there are others to upload.

**Version history** in a file's menu lists what it contained before, by whom and
when. There you can download a version, restore it, delete it for good, or
upload new content whatever that file is called. Restoring keeps the current
content as a version too.

Older versions are for people who can change the file: its owner, `files.all`,
and those with edit access to the folder it's in. Others don't learn that there
are any. Restoring needs `files.upload`, downloading `files.download`. Only the
owner or `files.all` can delete versions, with `files.delete`.

UniDisk keeps the last 10 versions of each file. With `settings.manage`, you can
choose under **Storage Pool** how many (1 to 100) and for how many days after they
were replaced. What's too much is deleted for good within an hour, also from the
storage provider. Good to know:

- **Versions take up space.** Storage Pool and My storage say how much. Each is a
  whole copy, on whichever account had room, so it works with every provider and
  doesn't use the provider's own versioning.
- Someone who can edit a file can push out its oldest versions by replacing it
  many times.
- A file in the recycle bin keeps its versions; deleting it for good deletes
  them too.
- Disconnecting an account removes the versions on it from UniDisk. They stay at
  the provider.
- Files found by a [scan](#index-files-already-in-your-accounts) are read-only,
  so they have no versions.

### Recent files and favorites
**Recent** lists the last files you opened, downloaded or uploaded in the browser,
up to 100. Only you see it: UniDisk doesn't show it to anyone else, admins included.

Click the star next to a file or folder, or choose **Add to favorites** in its
menu, to find it under **Favorites**, up to 500. That also works for things
shared with you and for indexed files. Moving or renaming an item keeps it there.
If it's no longer shared with you, it disappears from both lists. It's back when
it's shared again, unless your favorites were full meanwhile.

### Moving files and folders
Choose **Move to…** in an item's menu, or drag it onto a folder or onto the path
above the list. To move several at once, tick their checkboxes, or click them
with Ctrl, Cmd or Shift held. Moving needs `files.upload`. It changes nothing at
the storage provider, so even large folders move at once.

An item belongs to the owner of the top-level folder it's in, and is shared with
whoever that folder is shared with. So moving it can change both, and UniDisk
says so before it does:

- In a shared folder, the people it's shared with can open the item. Those of the
  folder it came from no longer can. What the item itself is shared with stays.
- In someone else's folder, it becomes theirs.
- At the top level, it stays with the owner it had, also when an admin moves it.
- With an *edit* share, you can move things among that owner's folders, but not
  out of them.

### Search
The search box in **Files** looks through everything you can open, in every
account, and says which folder each result is in. Every word has to be in the
name, in any order. Filters narrow it down by type, storage, size and date, also
without a name: all videos over 100 MB, say.

`GET /api/files/search` takes the same: `q`, `type` (`file`, the default,
`folder`, `any`, `image`, `video`, `audio`, `document`, `archive`, `other`),
`account_id` (repeatable), `min_size` and `max_size` in bytes, `modified_after`
and `modified_before` (RFC 3339), `sort` (`modified`, `name`, `size`), `order`
(`asc`, `desc`) and `limit` (up to 200). If there may be more results, the
`X-Next-Cursor` response header has a value to pass as `cursor`, with the other
parameters unchanged. A page can be short, or empty, and still have more after it.

Names are matched whatever the case, for letters without accents: `É` and `é` are
different. The content of files isn't searched.

### Files that disappear at a provider
Someone may delete or change a file directly in Google Drive or in the bucket. UniDisk
asks the providers about every file it uploaded, older versions included, about once a month,
but at most about 500 files per account every hour: a million files on one account take
three months. It only asks for their size and checksum, and compares the checksum with the one from
its first check. If
something is wrong, the **Storage Pool** page says which files are missing or
changed. Put them back at the provider, from its own recycle bin for instance, and choose **Check
again**, or delete them in UniDisk. The check itself never deletes or changes anything.

Some checksums also change when a file is only copied, such as S3's ETag. If there's a new
one, UniDisk downloads that file once to compare its content, up to 50 GB per account and run. Files over
10 GB aren't downloaded and count as unchanged if their size is right. For files
uploaded before 1.7.0 there's nothing to compare with, so they're reported as changed.

Indexed files aren't checked: scans follow what happens to them.

### Compress files
Text, logs, databases and other files that aren't compressed yet often take up a
fraction of the space when they are. With the *providers.manage* privilege, choose
**Compress** in the menu of a file or folder. To compress all uploaded files
that get smaller, now and in the future, change **Compression** on the **Storage Pool** page, which needs *settings.manage*.

Nothing else changes: downloads and previews get the original content, also when only a
part is asked for, and so do shares, public links, ZIP archives and older versions. File sizes
stay the original ones; the dialog and the Storage Pool page say how much is saved.

- **It's done in the background,** one file after the other. Each is downloaded from its
  provider, compressed, uploaded, and downloaded once more to compare it. Mind what your provider
  charges for that. The original is deleted one to two hours
  later, so until then both take up space, and files on an account that's nearly full wait for that.
- **It's safe to interrupt.** After a restart it goes on with the file it was at.
- **Left as they are:** files under 1 MB, kinds that are compressed already (photos, videos,
  music, archives, PDF, Office files), and files that would get less than 10% smaller.
  Indexed files too: UniDisk doesn't change what it didn't upload. New content that a file gets
  isn't compressed until someone asks again, or all files are.
- **Back up `/data` again afterwards.** A backup from before a file was compressed refers to the original,
  which is gone. After restoring it, the file is still listed but can't be opened, and its content is only at the
  provider, as `<name>.zst`. While all files are compressed, back up regularly.
- **It needs free disk space** in the data directory for the compressed file while it's
  being made, and leaves at least 512 MB free.
- **It can't be undone in UniDisk,** but without UniDisk the files are still readable: they're
  called `<name>.zst` at the provider, and any [zstd](https://facebook.github.io/zstd/)
  program opens them.

### Index files already in your accounts
Accounts usually hold files from before UniDisk. When you connect an account,
UniDisk indexes its existing content in the background; **Providers → Scan /
Rescan** does it again on demand, and **Auto-rescan** next to it repeats it
every hour, 6 hours, day or week (off unless you turn it on). The content then appears in **Files** under a
folder named after the account, with the provider's own folder structure.

- **Read-only.** Indexed files can be browsed, searched, previewed, downloaded
  and shared, but not renamed, moved or deleted from UniDisk, and nothing can be
  uploaded into an indexed folder. UniDisk never changes provider content it
  didn't create.
- **Metadata only.** A scan uses the provider's listing API. It records names,
  sizes, types and timestamps, and never downloads file contents.
- **Safe to repeat.** Rescans update the index in place without duplicates. Items
  deleted in the provider are removed from the index only when a scan completes;
  a failed scan leaves the index as it was. Files you uploaded through UniDisk are
  recognised and are not indexed a second time.
- **Resumable.** A scan interrupted by a restart continues where it stopped.
- **Can be stopped.** What was indexed so far stays, and nothing is removed. An
  account with Auto-rescan on is scanned again when its next turn comes.
- **Says what changed.** A finished scan shows how many items were new, changed
  and removed since the one before.
- **Who can do what.** Scanning needs `providers.manage`. Only
  admins (`files.all`) see indexed files until they share the account's folder
  or something in it; shared indexed files can be viewed, and downloaded with
  `files.download`, never changed.
- **Some items have no downloadable content**, e.g. native Google Docs/Sheets and
  OneNote notebooks. They are listed but marked as such.
- **What is indexed:** the account's own storage. Google Drive: My Drive (not
  shared drives or "Shared with me"). OneDrive: shortcuts to other people's
  items are skipped. S3: the bucket, with `/`-separated prefixes shown as
  folders.
![Indexed content in the file manager](docs/screenshots/discovery-indexed.png)

| Indexed accounts at Home | Scan status on Providers |
| --- | --- |
| ![Home](docs/screenshots/discovery-home.png) | ![Providers](docs/screenshots/discovery-providers.png) |

- **Not live.** The index reflects the last scan; rescan, or turn on
  Auto-rescan, to pick up changes made outside UniDisk. Every scan lists the
  whole account, so pick a longer interval for very large ones. Downloading an item deleted in the provider since the last
  scan fails until the next scan removes it.

### API keys (use UniDisk from your apps)
Go to **API Keys → New API key**, pick file permissions (you can only grant what
you hold) and an optional expiry. The key is shown **once** — copy it. Then:

```bash
# Upload a file
curl -X POST "https://your-unidisk/api/files/upload" \
  -H "X-API-Key: udk_xxxxxxxx" \
  -H "X-Filename: logo.png" \
  --data-binary @logo.png

# Download a file by id
curl "https://your-unidisk/api/files/123/download" \
  -H "X-API-Key: udk_xxxxxxxx" -o logo.png
```

A new item is private unless you say otherwise: add
`?visibility=everyone`, or `?visibility=custom&roles=2&users=7` (with
`&permission=edit` to let them change things inside a folder). Inside a
folder, items follow the folder's sharing (asking for `private` there is
refused, since the folder's audience would still see them). Admins can make "everyone" the
default for new top-level items in the settings
(`default_upload_visibility`).

`POST /api/files/upload` streams the file through UniDisk to the provider without
storing it on the server. For uploads that can go on after a dropped connection, see
[Large uploads](#large-uploads). Large files use the providers' chunked upload sessions (OneDrive above
4 MiB, Dropbox above 8 MiB, Box above 48 MiB), so their single-request limits
(about 250 MB, 150 MB and 50 MB) don't apply. Sessions need the size up
front for OneDrive and Box, so send a `Content-Length` (curl does with
`--data-binary @file`); without one, uploads to those two go in a single
request and their limits apply.

### Large uploads
The app sends files from 16 MB on in parts. If the connection breaks off, it tries
again by itself and goes on where it was. After closing or reloading the page,
choose the same file for the same folder again, or choose **Go on** under
**Transfers**: it goes on too, for 24 hours after the last part. A part is held in the server's memory until the provider has it, not
on its disk.

Only pCloud takes files as a whole. UniDisk collects those parts on its own disk, in
`uploads` in the data directory, and sends the file on after the last one. If they
don't fit in `UNIDISK_UPLOAD_SPOOL_GB`, the app sends the file in one request, which
can't go on after a break.

People with `settings.manage` set the size of the parts (5 to 60 MB, 8 by default)
and how long an interrupted upload can go on (up to 6 days) under **Storage Pool**.
A proxy in front of UniDisk only has to allow requests of that size, not of the
whole file. The providers may want parts of another size than you set: Box picks up to
32 MB or so by itself, and S3 takes at most 10,000 of them, so with 8 MB they get larger
from 78 GB on. However it's set, an upload has to be done within 6 days, as the providers
drop it after a week.

From a script:

```bash
api="https://your-unidisk/api/uploads"; key="X-API-Key: udk_xxxxxxxx"; f=movie.mkv
size=$(stat -c %s "$f"); part=$(mktemp); trap 'rm -f "$part"' EXIT
call() { curl -s --fail-with-body --retry 5 --retry-all-errors -H "$key" "$@"; }

up=$(call "$api" -d "$(jq -n --arg n "$f" --argjson s "$size" '{name: $n, size: $s}')") || { echo "$up"; exit 1; }
id=$(jq -r .id <<<"$up"); chunk=$(jq .chunk_size <<<"$up"); at=0; tries=0
while [ "$(jq -r .status <<<"$up")" = active ]; do
  if [ "$(jq .busy <<<"$up")" = true ]; then
    sleep 3 # the last part sent is still being stored
  else
    now=$(jq .offset <<<"$up")
    if [ "$now" -gt "$at" ]; then at=$now tries=0; else tries=$((tries + 1)); fi
    [ "$tries" -gt 8 ] && { echo "gave up: $(jq -r .error <<<"$up")"; exit 1; }
    end=$((at + chunk < size ? at + chunk : size)); sleep $((tries > 1 ? tries * 2 : 0))
    tail -c +$((at + 1)) "$f" | head -c $((end - at)) >"$part"
    curl -s -o /dev/null -X PUT "$api/$id" -H "$key" -H "Content-Range: bytes $at-$((end - 1))/$size" --data-binary "@$part"
  fi
  up=$(call "$api/$id") || { echo "$up"; exit 1; }
done
jq -r '.error // "uploaded, sha256 \(.file.sha256)"' <<<"$up"
```

Each user can have 4 uploads on their way at a time, and all users together 32. Another
one waits up to 10 seconds for its turn, and is then refused with `429` and
`Retry-After`, after up to 60 MB of it were read. Who came first goes first. The app
sends one file after another and waits for its turn, so this is about scripts that
send several at a time. An upload that stalls for a minute is given up. Change the
limit under **Storage Pool**, the total with `PUT /api/settings`
(`max_concurrent_uploads`, up to 512).

UniDisk computes the SHA-256 of everything uploaded, in parts or not. The API
returns it as `sha256` with the file.

### Folder downloads
**Download as ZIP** in a folder's menu saves everything in it as one archive. It's made
while it's sent: nothing is stored on the server, the browser can't say how long it
takes, and a broken download starts over. Files aren't compressed, as photos, videos and
documents already are.

If something can't be put into the archive, it says so: `SKIPPED.txt` lists what has no
content to download, such as Google Docs, and `ERRORS.txt` the files that the storage
provider didn't deliver after three tries. Names that some systems don't allow are
changed (`a:b` becomes `a_b`), and a name that's there twice gets a number.

Each user can download 3 folders at a time. A folder can hold up to 20 GB and 10,000 files and folders. Admins change that under
**Storage Pool**; a larger one has to be downloaded folder by folder. If a proxy in front
of UniDisk limits how long a request takes, allow enough for the largest one.

### Public links
From the menu of a file or folder → **Share** (**Public link** for something shared with
you), choose how long it works and get an address like `https://your-unidisk/s/<token>`.
Whoever has it needs no account. A link to a file downloads it. A link to a folder opens a
page to look around in it, also in what's added later, and to download files or
all of it as a ZIP.

**Password, limit and note** has more choices:
- a **password** of 4 to 72 characters. Visitors enter it once in 12 hours. It can be
  changed but not shown again;
- a **limit** of downloads, after which the link answers `410 Gone`. A ZIP counts as
  one download, and so does each file downloaded from a folder. Looking doesn't count.
  A browser that started a download can go on with it for a day if it broke off;
- a **note** that only you, the item's owner and whoever manages links see.

With a password or a limit, the link opens a page with a download button first. Programs add
`?download=1` to a link to a file; for a password they send it as the form field
`password` in a `POST` to the link, and keep the cookie. With a limit, a cookie from the
download also lets them get the rest of it without counting again.

**Public links** in the menu lists yours, with how often they were downloaded and when they
were last used, also those that don't work now because the item was deleted or isn't shared with
you any more. There you change them, see the last 50 uses, or revoke them, which works at once.
Revoked links stay in the list for 90 days, and uses are remembered as long.
UniDisk doesn't store visitors' addresses, only a code that tells one link's visitors
apart; people behind the same connection count as one.

Making links needs `files.download`. An item's owner sees and can change or remove every
link to it. With `shares.manage` (Admins have it) you see and can revoke everyone's,
but only get the address if you can manage the item as well.

### Upload requests
From the menu of a folder you can add to → **Request files**, say what you need and send
the link, like `https://your-unidisk/u/<token>`. Whoever has it can send files into the
folder without an account. They see what you wrote and the limits, not the folder's name or what's in it.

- **Review:** what arrives waits under **Upload requests**, where a number in the menu tells you.
  Until you accept a file it's nowhere else: not in the folder, in searches or in links to the
  folder. You can download it to have a look; UniDisk doesn't show a preview before that. Rejecting
  deletes it at the storage provider too. Without review, files go straight into the folder. A name that's
  taken gets a number, so nothing is replaced.
- **Limits:** 50 files of up to 1 GB, open for 7 days, unless you choose otherwise (over the API, a
  request without `expires_in_hours` stays open until you close it). You can also allow
  only some file types, by their endings: that keeps out mistakes, not somebody who renames a file.
- **Password** and **time** work as for public links.

Large files are sent in parts. When the connection drops, the page goes on by itself. After closing the
page, choosing the same file again in that browser continues it, for as long as unfinished uploads are kept
(24 hours by default, but an hour if nothing of it arrived yet). One visitor can have 10 unfinished files for a request, and can start 600 files in 15 minutes.
All visitors of a request together count as one user for the uploads at a time. For pCloud, files for
requests get at most half of `UNIDISK_UPLOAD_SPOOL_GB`, so with the default none can be larger than 5 GB.

A request works while whoever made it can add to the folder. Its maker, whoever owns the folder and people with
`files.all` can change it, close it and review what came. Closing it also ends what's still being sent. Files that wait take up space, and those you
accept become yours, like an upload. If the folder was deleted for good, what you accept goes to your
top level. Closed requests and the list of what was sent are kept for 90 days, but nothing
that still waits is deleted by itself. Disconnecting a storage account does lose what waits there, and
UniDisk says how much before you confirm. Making and reviewing requests needs `files.upload`.

---

## Developer API

Authenticate with a session token (`Authorization: Bearer <jwt>` from
`/api/auth/login`) or an API key (`X-API-Key: udk_...`). Common endpoints:

| Method | Path | Purpose |
| --- | --- | --- |
| `POST` | `/api/auth/login` | Log in, returns a token |
| `GET` | `/api/files?parent=<id>` | List a folder (optional `&limit=&offset=` paging, max 5000; `&sort=name\|size\|modified\|type&order=asc\|desc`, folders always first, sizes and dates descending unless you say otherwise; `&type=`, [as for a search](#search), here `any` by default). Each item says what you can do with it: `access` (`view`, `edit`, `full`) and `can_modify`. At the top level, `?owner=me` keeps a `files.all` user to their own items |
| `POST` | `/api/files/upload` | Upload (filename in `X-Filename`, body = bytes; optional `?visibility=private\|everyone\|custom&roles=1,2&users=5&permission=view\|edit`). If the name is taken in the folder, the answer is `409`; `?on_conflict=version` replaces that file instead (`200`), which keeps its sharing whatever `visibility` says, and `?on_conflict=rename` keeps both. At the top level, where names may repeat, only your own items count |
| `POST` | `/api/uploads` | Start an upload in parts: `{"name":"a.mkv","parent_id":12,"size":5000000000}`, optionally with `mime`, `on_conflict` as above, `visibility`, `permission`, `roles` and `users` (lists), or `replace_id` for new content for a file. Answers with its `id`, `chunk_size` and `offset`; `501` if the file can't be sent in parts, then use the endpoint above. Needs `files.upload`, like the next three, which only reach your own uploads |
| `PUT` | `/api/uploads/{id}` | Send the part at `offset` with `Content-Range: bytes <first>-<last>/<size>`, `chunk_size` long except for the last one, and optionally `Upload-Checksum: sha256=<hex>`. Answers with the upload and its new `offset`: `200`, after the last part with `status` `completed` and the `file`; `202` with `busy` if storing the part takes longer, then ask with `GET`; `409` if this isn't the part at `offset`; `422` if the checksum doesn't match; `502` if the provider failed, then send it again |
| `GET` | `/api/uploads/{id}` | How far an upload got, or why it `failed` |
| `DELETE` | `/api/uploads/{id}` | Give an upload up; what was sent is deleted |
| `GET` | `/api/transfers` | Your uploads in parts, unfinished or ended in the last 7 days (up to 200), and your `downloads` on their way with `sent_bytes`. Needs `files.view` |
| `POST` | `/api/files/conflicts` | Which names are taken in a folder, or at your top level with `null`: `{"parent_id":12,"names":["a.txt"]}`, at most 500; answers with each one's `id`, `name` and `is_dir` |
| `PUT` | `/api/files/{id}/content` | Replace a file's content (body = bytes); what it had becomes an [older version](#file-versions) |
| `GET` | `/api/files/{id}/versions` | A file's `current` content and its older `versions`, the last replaced first. This and the next three are for people who can change the file |
| `GET` | `/api/files/{id}/versions/{version}/download` | Download an older version (add `?inline=1` to preview) |
| `POST` | `/api/files/{id}/versions/{version}/restore` | Make an older version the current content; answers with the file |
| `DELETE` | `/api/files/{id}/versions/{version}` | Delete an older version for good; the owner or `files.all` |
| `GET` | `/api/files/{id}/download` | Download (add `?inline=1` to preview). A `Range` header gets a part of it (`206`; one range at a time), and `If-Range` with the `ETag` makes sure it's still the same content. The same goes for older versions and public links |
| `GET` | `/api/files/{id}/zip` | Download a folder as a ZIP archive. `413` if it holds more than `zip_max_gb` or `zip_max_files`, `429` if you're downloading 3 folders already |
| `POST` | `/api/files/{id}/zip` | An address to save the archive from: `{"url":"/api/zip/…","expires_at":…,"files":…,"size_bytes":…}`. Whoever has it can start the download within 10 minutes, as long as the person who asked for it still can. Signed-in sessions only |
| `POST` | `/api/files/{id}/stream` | An address for playing a video or audio file: `{"url":"/api/stream/…","expires_at":…}`. Whoever has it can play the file for 6 hours, as long as the person who asked for it still can. Signed-in sessions only |
| `GET` | `/api/files/search?q=<words>` | Search by name, [with filters](#search) |
| `POST` | `/api/files/folder` | Create a folder |
| `POST` | `/api/files/move` | Move up to 1000 items to a folder, or to the top level with `null`: `{"ids":[4,7],"parent_id":12}`. All of them move, or none. With `"dry_run":true` nothing moves and the answer says what would change: `owner_changes` (how many items), `new_owner`, `audience_changes` and `changes`, who could and will be able to do what with how many (names only if you manage both the items and the folder). Needs `files.upload`; [who may move what](#moving-files-and-folders) |
| `PUT` / `DELETE` | `/api/files/{id}` | Rename / delete. Deleting moves the item to the [recycle bin](#recycle-bin), or deletes it for good if the bin is off. `?permanent=true` always deletes for good (while the bin is on, only the owner or `files.all`); `?permanent=false` never does: `409` if the bin is off. Deleting for good also deletes the files at their providers, all of them for a folder, and answers when that's done. 502 if a provider kept some: those stay listed, so try again |
| `GET` | `/api/trash` | Your items in the recycle bin and what you deleted in other people's folders, the latest first (`?limit=&offset=`), each with `deleted_at`, `deleted_by`, `expires_at`, `folder` (where it goes back to; without one, its owner's top level) and `can_purge`. With `files.all`, `?owner=all` lists everyone's. All of `/api/trash` needs `files.delete` |
| `POST` | `/api/trash/{id}/restore` | Restore an item; answers with its `name` and `parent_id`, which may be new |
| `DELETE` | `/api/trash/{id}` | Delete an item in the bin for good; its owner or `files.all`. 502 if a provider kept some files |
| `DELETE` | `/api/trash` | Empty your recycle bin, or with `files.all` and `?owner=all` everyone's |
| `GET` / `PUT` | `/api/files/{id}/access` | Who an item is shared with / replace it (`{"entries":[{"principal_kind":"user\|role\|everyone","principal_id":5,"permission":"view\|edit"}]}`, at most 100); owner or `files.all`, and changing needs `files.upload` |
| `PUT` | `/api/files/access` | Add/remove entries on up to 1000 items: `{"ids":[..],"add":[..],"remove":[..]}` (at most 100 of each) |
| `GET` | `/api/files/shared-with-me` | Items shared with you, each shared folder once (`?limit=&offset=`, 200 by default) |
| `GET` | `/api/files/shared-by-me` | Your items that are shared, with their entries (paged the same way) |
| `GET` | `/api/files/recent` | The files you last opened, downloaded or uploaded (`?limit=`, 100 by default, at most 200), each with `used`, `used_at` and the folders it's in; signed-in sessions only, and what API keys do isn't listed |
| `GET` | `/api/files/favorites` | Your favorites, with the folders they're in (`&type=&sort=&order=` as for a folder); signed-in sessions only |
| `PUT` / `DELETE` | `/api/files/{id}/favorite` | Add an item to your favorites / remove it; signed-in sessions only. Listings mark favorites with `favorite` |
| `GET` | `/api/directory?q=<email>` | Users (searches of 2+ characters, at most 10) and roles to share with; signed-in sessions only, not API keys |
| `POST` | `/api/presigned` | Create a [public link](#public-links) to a file or folder: `{"file_id":7}`, optionally with `expires_in_hours`, `password` (4 to 72 characters), `max_downloads` and `label`. Answers with its `url`. All of `/api/presigned` is for signed-in sessions only |
| `GET` | `/api/presigned?file_id=<id>` | An item's public links that aren't revoked: all of them for its owner (`working` is false while whoever made one can't open the item), otherwise your own. Without `file_id`, all links you made, and with `?all=1` and `shares.manage` everyone's. `status` is `working`, `unavailable`, `used_up`, `expired` or `revoked` |
| `PUT` | `/api/presigned/{id}` | Change a link you made, or any to an item you own: the options above, and what you leave out stays. `""` removes the password, and `0` the limit or the expiry. `409` if it's revoked |
| `GET` | `/api/presigned/{id}/activity` | The last 50 uses of a link: `at`, `kind` (`opened` or `downloaded`), `client`, `name` and `visitor`, a number |
| `DELETE` | `/api/presigned/{id}` | Revoke a link you made, any to an item you own, or with `shares.manage` any at all |
| `GET` | `/api/me/usage` | What you store: total, by type, 10 largest files, items shared, what `trash` and `versions` take on top, and the free space for everyone |
| `GET` | `/api/stats` | Pool capacity, accounts, and under `content` what's stored: files and bytes in total, `by_origin`, `by_account` and `by_type` (up to a minute old in a large pool), what `trash` and `versions` take on top, and with `files.all` the 10 `largest` files. Needs `files.all` or `providers.manage` as well as `files.view` |
| `GET` | `/api/integrity` | How many uploaded contents there are (`objects`) and were `checked` so far, how many files are `affected` because their content is missing or was changed at the provider, and with `files.all` the first 200 of these as `problems`. `unreachable` lists accounts that the last `check` couldn't reach. Needs `providers.manage` |
| `POST` | `/api/integrity/check` | Check those with a problem again soon; `checking` says when it's done. Needs `providers.manage` |
| `GET` | `/api/compression` | What [compression](#compress-files) saves: how many `files` are compressed, their `original_bytes` and `stored_bytes`, how many are `queued` and how many of those are `failing` for now. `no_space` says they wait for free disk space. This and the next need `providers.manage` |
| `GET` / `POST` / `DELETE` | `/api/files/{id}/compression` | The same for a file, or the files in a folder, with those left as they are under `skipped` (`type`, `small`, `no_gain`, `no_space`, `problem`, `failed`) / compress them in the background (`202`; `409` for a file that wasn't uploaded through UniDisk) / leave those still waiting as they are |
| `GET` | `/api/stats/users` | Files and bytes per user; same access as `/api/stats` |
| `GET` / `PUT` | `/api/settings` | Settings; send only those to change: `fill_threshold_pct`, `default_upload_visibility`, `trash_retention_days` (0 turns the bin off, up to 3650), `versions_keep` (1 to 100), `versions_max_age_days` (0 for no limit, up to 3650), `upload_chunk_mb` (5 to 60), `upload_session_ttl_hours` (1 to 144), `max_concurrent_uploads_per_user` (1 to 64), `max_concurrent_uploads` (1 to 512), `zip_max_files` (1 to 100000), `zip_max_gb` (1 to 1000) and `compression_auto` (compress all files that get smaller). Changing needs `settings.manage` |
| `GET` | `/api/accounts` | Connected accounts; without `files.all` or `providers.manage`, only each one's `id` and `provider`. `next_sync_at` is when an account is scanned again by itself |
| `POST` | `/api/accounts/{id}/scan` | Index an account's existing content (`202`; `200` if one is already running) |
| `DELETE` | `/api/accounts/{id}/scan` | Stop the scan in progress, keeping what it indexed (`404` if there is none) |
| `PUT` | `/api/accounts/{id}` | Scan the account again every `sync_interval_minutes`: 60 to 43200, or 0 for off |
| `GET` | `/api/version` | The running version, for signed-in users and API keys |
| `GET` | `/api/scans` | Latest scan per account: status, progress, items added, updated and removed, error |
| `GET` / `POST` | `/api/upload-requests` | [Upload requests](#upload-requests) that you manage (signed in, not with an API key, like the next three), or a new one: `{"folder_id":12,"title":"Your documents"}`, optionally with `message`, `max_files`, `max_file_bytes`, `allowed_ext` (a list), `require_review`, `password` and `expires_in_hours` (without it, it stays open until you close it) |
| `PUT` / `DELETE` | `/api/upload-requests/{id}` | Change one (send only what changes), or close it |
| `GET` | `/api/upload-requests/{id}/files` | What was sent, the last 500, what waits first; `/files/{file}/download` gets one that waits |
| `POST` | `/api/upload-requests/{id}/review` | `{"accept":[1,2],"reject":[3]}`. Answers with how many were `added`, `rejected` and `failed` to be deleted |
| `GET` | `/s/{token}` | A public link (no auth): the file, or a page for a folder, a password or a limited download. `404` if it doesn't work, `401` without the password, `410` when it's used up |
| `POST` | `/s/{token}` | Enter a link's password (form field `password`); `429` after too many wrong ones |
| `GET` | `/s/{token}/f/{id}`, `/s/{token}/zip?folder=<id>` | A file or folder in a linked folder, and a folder as a ZIP (without `folder`, all of it) |
| `GET` / `POST` | `/u/{token}` | The page of an upload request (no auth), and its password as above |
| `POST` | `/u/{token}/uploads` | Send a file for it: `{"name":"a.pdf","size":5000000}`, optionally with `sender_name` and `sender_email`. Then as for `/api/uploads`: `PUT` parts to `/u/{token}/uploads/{id}`, `GET` where it is, `DELETE` to give it up |

---

## Deployment

UniDisk **auto-detects the URL it's served at**, so it works with no config
whether reached by IP or domain, and behind a reverse proxy via the standard
`X-Forwarded-Proto` / `X-Forwarded-Host` headers — share links and OAuth
redirects come out correct automatically.

### Production checklist

- [ ] Set a strong `UNIDISK_ADMIN_PASSWORD` (and change it after first login).
- [ ] Set a fixed `UNIDISK_JWT_SECRET` (`openssl rand -hex 32`).
- [ ] Terminate **HTTPS** with a reverse proxy (Caddy/Nginx/Traefik/Cloudflare).
      UniDisk serves plain HTTP; most OAuth providers require https on real domains.
- [ ] Register the production redirect URIs in each provider's console.
- [ ] Back up the `/data` volume (it holds the DB and encryption key).

<details>
<summary>Example: Caddy reverse proxy (automatic HTTPS)</summary>

```caddy
unidisk.example.com {
    reverse_proxy localhost:8080
}
```
Caddy sets `X-Forwarded-*` automatically, so no UniDisk config is needed.
</details>

---

## Local development

Requires **Go 1.26+**, **Node 22+**, and a **C compiler** (the SQLite driver
uses cgo: `gcc`/`clang` on Linux and macOS, e.g. MinGW-w64 on Windows). Without
one the backend still compiles but exits at startup with a
`go-sqlite3 requires cgo` error.

```bash
# Backend (API on :8080)
cd backend
UNIDISK_DATA_DIR=./data UNIDISK_ADMIN_EMAIL=admin@local UNIDISK_ADMIN_PASSWORD=changeme123 \
  go run ./cmd/unidisk

# Frontend (Vite on :5173, proxies /api to :8080)
cd web && npm install && npm run dev
```

See [CONTRIBUTING.md](CONTRIBUTING.md) for the full workflow and how to add a
provider.

## Architecture

UniDisk is a **metadata layer with a router in front of it**. It remembers which
account holds each file; the bytes stream straight through the server to your
providers without ever landing on its disk.

```mermaid
flowchart TB
    SPA["React SPA<br/>TypeScript · Tailwind · shadcn/ui"]

    subgraph server["UniDisk container — one Go binary"]
        API["HTTP API + RBAC<br/>JWT · API keys · privileges"]
        POOL["Pool router<br/>round-robin under fill threshold"]
        DB[("SQLite<br/>file tree · users · roles<br/>encrypted credentials")]
    end

    subgraph providers["Your cloud accounts"]
        direction LR
        GD["Google Drive"]
        DX["Dropbox"]
        OD["OneDrive"]
        ETC["Box · pCloud · S3"]
    end

    SPA -->|"/api/*"| API --> POOL
    POOL <--> DB
    POOL -->|"streamed bytes"| GD & DX & OD & ETC
```

**What lives where.** File *contents* stay in your provider accounts. UniDisk's
SQLite database holds only the map — file names, sizes, folder structure, which
account each file went to — plus users, roles, and provider credentials
encrypted with AES-256-GCM. Back up `/data` regularly: it's everything
besides the contents, and an old backup doesn't know what was [compressed](#compress-files) since.

**How a file is placed.** New uploads are spread round-robin across every
account below the fill threshold (80% by default); when all are near-full, the
account with the most free space wins. Connect another free account and the pool
grows immediately, with new uploads landing there automatically.

```
backend/   Go API + SQLite metadata store; streams files through to providers
  internal/provider/   one package per provider, implementing a shared interface
  internal/pool/       routing + stream-through orchestration
  internal/discovery/  background, resumable indexing of existing provider content
  internal/store/      SQLite metadata + numbered schema migrations
  internal/api/        HTTP handlers, RBAC middleware, OAuth, presigned links
  internal/crypto/     AES-GCM encryption for credentials at rest
web/       React + TypeScript + Tailwind + shadcn/ui dashboard
  src/lib/demo/        in-browser backend used only by the public demo build
Dockerfile single multi-stage build → one container serving API + SPA
```

📐 **[Full architecture notes →](docs/architecture.md)** — request-path sequence
diagram, the routing rule, the storage table, and the access-control model.

## License

[MIT](LICENSE) © UniDisk contributors.
