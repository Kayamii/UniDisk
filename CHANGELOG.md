# Changelog

All notable changes to UniDisk are documented here. The format is based on
[Keep a Changelog](https://keepachangelog.com/), and this project adheres to
[Semantic Versioning](https://semver.org/).

## [Unreleased]

## [1.10.0] — 2026-12-31

Files that aren't compressed yet, such as logs, databases and text, can now take up less
space at your storage providers. You choose which, or have it done for everything you
upload. The upgrade changes the database, after a backup. **Once files are compressed, going back
to 1.9.0 with that backup leaves them unreadable there.** Read
[Upgrading](https://github.com/Kayamii/UniDisk/blob/v1.10.0/docs/UPGRADING.md#from-190-to-1100)
first.

### Added
- **Compression.** Whoever manages the storage accounts can compress a file or
  a folder, or on the **Storage Pool** page all uploaded files that get smaller. They then take up less
  space at their provider, and everything else works as before: downloads, also of a
  part, previews, shares and older versions. Photos, videos, archives and files under 1 MB
  are left alone. The original is only deleted after the compressed file was read back and
  compared. Off unless you use it. Make a new backup of `/data` after compressing: older ones
  can't open files that were compressed since.

## [1.9.0] — 2026-12-31

UniDisk now notices when files disappear or change directly at a storage provider, and
says which. Underneath, files are kept apart from what's stored at the providers, which
prepares for compression, storage tiers and copies. **It also fixes a loss of data for
files uploaded to OneDrive or pCloud with 1.0.0.** The upgrade migrates the
database, after a backup, and can only be undone by restoring that backup. Read
[Upgrading](https://github.com/Kayamii/UniDisk/blob/v1.9.0/docs/UPGRADING.md#from-180-to-190)
first.

### Added
- **UniDisk checks that your files are still at the providers.** Uploaded files are
  looked at about once a month, less often if there are very many, usually without downloading them. If
  some are missing or were changed there, the **Storage Pool** page says which, and
  they can be checked again after you've put them back. Nothing is ever deleted because of a
  check. Also as `GET /api/integrity`.

### Changed
- Work in the background, such as emptying the recycle bin, is now kept in the
  database. It goes on after a restart, and what fails is tried again sooner than after an hour.
- What's stored at the providers is now kept apart from the files in the database, to
  prepare for compression, storage tiers and copies on several accounts. Nothing changes
  in the app or the API. The upgrade migrates the database, after a backup, and takes
  longer the more files there are.

### Fixed
- Disconnecting an account with a very large index is finished also if the browser stops
  waiting, and lets other requests through in between.
- Deleting a file no longer deletes the content of another one that UniDisk 1.0.0 had
  stored in the same place, which happened with files of the same name on OneDrive and pCloud.

## [1.8.0] — 2026-12-26

Sharing works in both directions: public links can lead to whole folders and have a
password and a download limit, and with an upload request people without an account
send files to you. Folders can be downloaded as one ZIP. **A public link now stops
when whoever made it loses the privilege to download files.** The upgrade migrates the
database, after a backup, and can only be undone by restoring that backup. Read
[Upgrading](https://github.com/Kayamii/UniDisk/blob/v1.8.0/docs/UPGRADING.md#from-170-to-180)
first.

### Added
- **Folders can be downloaded** as a ZIP archive, from the folder's menu. It's made
  while it's sent, so it needs no disk space. What can't be downloaded, like Google
  Docs, is listed in a file in the archive. Admins choose how large a folder can be
  under Storage Pool (20 GB and 10,000 files and folders by default). API: `GET
  /api/files/{id}/zip`.
- **Public links to folders**: visitors look around in the folder and download files,
  or all of it as a ZIP, without an account.
- **Public links can have a password, a download limit and a note**, and can be
  changed later. A new page, **Public links**, lists yours with how they were
  used, to change or revoke them.
- **Upload requests**: a link where people without an account send files into one of
  your folders. You choose how many files, how large and of which types, for how
  long, and whether there's a password. What arrives waits until you accept or reject it,
  unless you turn that off. Large files are sent in parts and go on after a
  dropped connection, also after closing the page.
- `shares.manage`, a privilege to see and revoke everyone's public links. Admins have it.

### Changed
- Removing a public link now keeps it in the list for 90 days, as revoked.
- A public link stops working when whoever made it loses the privilege to download files.
- API: `GET /api/presigned` lists your links also when they're revoked or the item can't be
  opened now. `status` says whether one works; `working` is only about who made it.
- A public link that doesn't work shows people a page that says so. Programs still get JSON.

## [1.7.0] — 2026-12-26

Large files survive a bad connection: uploads and downloads go on where they broke
off, videos start at once, and a new page shows what's on its way. **Scripts that send
more than 4 files at a time with one user's key now have to wait or get `429`.** The
upgrade migrates the database, after a backup, and can only be undone by restoring that
backup. Read
[Upgrading](https://github.com/Kayamii/UniDisk/blob/v1.7.0/docs/UPGRADING.md#from-160-to-170)
first.

### Added
- **Videos and sound start playing at once** in the preview and can be skipped
  through, instead of being loaded whole first. API: `POST
  /api/files/{id}/stream` makes an address for a player (signed-in sessions only).
- **Downloads can be resumed**: a download in the app that breaks off goes on by
  itself, and so do downloads through public links in browsers and tools that can.
  Files found by a scan start over, as they may have changed. API: downloads,
  public links and older versions take a `Range` header and send an `ETag`.
- **Large uploads go on after the connection breaks off**, also after a reload once
  the same file is chosen again. Files from 16 MB on are sent in parts, so a proxy in
  front of UniDisk no longer has to allow requests as large as the file. Admins choose the
  size of the parts and how long an upload can go on under Storage Pool. API: `POST
  /api/uploads`, `PUT`, `GET` and `DELETE /api/uploads/{id}`.
- `UNIDISK_UPLOAD_SPOOL_GB` limits the disk space that large uploads to pCloud use
  while their parts come in (10 GB by default); the other providers need none.
- **Transfers page**: what's being uploaded and downloaded, with cancel and try again;
  interrupted uploads to go on with; and what became of large uploads in the last 7
  days. API: `GET /api/transfers`.
- The SHA-256 of uploaded files is recorded and returned by the API as `sha256`.

### Changed
- **Uploads at a time are limited**: 4 for each user and 32 for all. Another one waits
  up to 10 seconds, and is then refused with `429`. If your scripts send more at a
  time, raise the limit under Storage Pool (up to 64 for each user).
- An upload on which nothing arrives for a minute is given up.
- A public link counts a download once it starts at the beginning of the file, so
  resuming one doesn't count again. Checking a link with `HEAD` doesn't count
  either, and no longer fetches the file from its provider.

### Fixed
- `docker-compose.yml` passes `UNIDISK_TRUSTED_PROXIES` on to UniDisk. Set in
  `.env`, it had no effect.

## [1.6.0] — 2026-12-26

Mistakes can be undone: deleted files and folders wait in a recycle bin, and a
file that's replaced keeps its older versions. **Deleting no longer frees space
right away.** The upgrade migrates the database, after a backup, and can only be
undone by restoring that backup. Read
[Upgrading](https://github.com/Kayamii/UniDisk/blob/v1.6.0/docs/UPGRADING.md#from-150-to-160)
first.

### Added
- **Recycle bin**: deleted files and folders can be restored for 30 days, with
  their sharing, public links and favorites. **Undo** right after deleting, or
  find them under **Recycle bin**. After that they're deleted for good, also at
  the storage provider. Admins choose under Storage Pool how long things are
  kept, or turn the bin off. API: `GET` and `DELETE /api/trash`,
  `POST /api/trash/{id}/restore`, `DELETE /api/trash/{id}`.
- **File versions**: uploading a file whose name is taken asks whether to replace
  it, keep both or skip it, instead of failing. A replaced file keeps its sharing
  and links, and what it contained stays as an older version: **Version history**
  in its menu lists them to download, restore or delete. The last 10 of each file
  are kept; admins choose how many, and for how long, under Storage Pool. API:
  `?on_conflict=version|rename` for uploads, `POST /api/files/conflicts`,
  `PUT /api/files/{id}/content`, `/api/files/{id}/versions`, and in
  `PUT /api/settings` `versions_keep` (1 to 100) and `versions_max_age_days` (0
  for no limit, up to 3650).
- Storage Pool and My storage say how much the recycle bin and older versions
  take. API: `trash` and `versions` in `GET /api/me/usage` and in `content` of
  `GET /api/stats`.

### Changed
- **`DELETE /api/files/{id}` moves the item to the recycle bin** instead of
  deleting it for good, so its space isn't freed right away. Add
  `?permanent=true` for what it did before, which only the owner or `files.all`
  can do while the bin is on; or turn the bin off, with `trash_retention_days` 0
  in `PUT /api/settings` (30 by default, up to 3650).
- The app no longer asks before it moves something to the recycle bin: **Undo**
  brings it back.
- The database moves to schema version 9, after a backup. Earlier versions
  can't use it afterwards.

### Fixed
- Uploading to a Box account failed when it already held a file with that name,
  for example from another UniDisk folder.

## [1.5.0] — 2026-12-26

Everyday file work gets easier: move files and folders, sort and filter them,
and get back to recent files and favorites. Admins see what takes the space. The
upgrade migrates the database, after a backup, and can only be undone by
restoring that backup. Read
[Upgrading](https://github.com/Kayamii/UniDisk/blob/v1.5.0/docs/UPGRADING.md#from-140-to-150)
first.

### Added
- **Move files and folders**: with **Move to…** in an item's menu, or by dragging
  onto a folder or the path above the list. Select several with the checkboxes,
  or with Ctrl, Cmd or Shift held. When a move changes who owns the items or who
  can open them, UniDisk says so first. People with *Can edit* on a folder can
  move what's inside it, between its owner's folders they can edit. Files found by
  a scan stay where their provider has them. API: `POST /api/files/move`.
- **Sort folders** by name, size or date by clicking a column's title, or also by
  type with the menu above the list, and **show only one type of file** in a folder.
  Search results can also be sorted by clicking a title. API: `sort`, `order` and
  `type` on `GET /api/files`.
- **Recent**: the files you last opened, downloaded or uploaded. Only you see
  your list. API: `GET /api/files/recent` (signed-in sessions only).
- **Favorites**: click the star next to a file or folder, or choose **Add to
  favorites** in its menu, to find it under Favorites. This also works for what is
  shared with you or indexed. API: `GET /api/files/favorites` and
  `PUT`/`DELETE /api/files/{id}/favorite` (signed-in sessions only).
- **What's stored**: Storage Pool shows what takes the space, by type and by how
  it got there (uploaded or indexed), how many files each account has, and, for
  people who can see all files, the largest ones. API: `content` in
  `GET /api/stats`.

### Changed
- On phones, the search box has its own line, and a file's size is under its name.
- For roles and API keys, the upload privilege's label now says that it also covers
  renaming, moving and sharing.
- `GET /api/files` answers 400 to a `sort`, `order` or `type` it doesn't know.
  Before, it ignored them.
- The database moves to schema version 7, after a backup. Earlier versions
  can't use it afterwards.

## [1.4.0] — 2026-12-24

UniDisk keeps its index of your accounts up to date by itself, if you want it
to, and search finds files and folders across all of them, with filters. The
upgrade migrates the database, after a backup, and can only be undone by
restoring that backup. Read
[Upgrading](https://github.com/Kayamii/UniDisk/blob/v1.4.0/docs/UPGRADING.md#from-131-to-140)
first.

### Added
- **Auto-rescan**: each account can be indexed again by itself every hour, 6
  hours, day or week. It's off until you turn it on under Providers, or with
  `PUT /api/accounts/{id}`.
- A scan in progress can be stopped (**Stop**, or
  `DELETE /api/accounts/{id}/scan`). What it indexed so far stays.
- A finished scan says how many items were new, changed and removed.
- **Search filters**: by type, storage, size and date, with or without a name,
  sorted by date, name or size. `GET /api/files/search` takes the same as
  parameters, and gives further pages through the `X-Next-Cursor` header.
- Search finds folders too, and says which folder each result is in, with a link
  to it. In the API, folders need `type=any` or `type=folder`.
- The running version shows at the bottom of the sidebar, with a link to its
  release notes, in `GET /api/version` for signed-in users, in the log at
  startup and with `unidisk --version`.

### Changed
- Search looks for every word in any order, instead of the exact phrase, and
  returns the most recently modified first, going by the provider's date for
  indexed files. Searching for more than 200 characters is refused.
- The database moves to schema version 6, after a backup. Earlier versions
  can't use it afterwards.

## [1.3.1] — 2026-12-23

Deleting a folder now also deletes its files at the storage providers, instead
of leaving them there using space. No migration from 1.3.0. Files left behind
by earlier versions aren't cleaned up: see
[Upgrading](https://github.com/Kayamii/UniDisk/blob/v1.3.1/docs/UPGRADING.md#from-130-to-131).

### Fixed
- Deleting a folder now also deletes the files in it from their storage
  provider. Before, they disappeared from UniDisk but kept using space there.
- A file that its provider fails to delete stays in UniDisk, with a message, so
  it can be tried again (`DELETE /api/files/{id}` answers 502). Before, it
  was forgotten and kept using space. A file already gone from the provider
  counts as deleted, and files on an account that has been disconnected are
  only removed from UniDisk.
- After a deletion UniDisk checks how full the account is, so uploads can use
  the freed space. Before, a full account could stay "full".
- When a proxy in front of UniDisk gives up waiting, the app says so.
- Deleting an item that is already being deleted answers 409 instead of
  starting again.

## [1.3.0] — 2026-12-23

New files are private to the person who uploads them, and shared on purpose:
with people, roles or everyone. Inside a folder, files follow the folder. The
upgrade migrates the database (after a backup) and keeps what people see today
visible to everyone, also what's added to existing folders later, but only
owners and admins can change it. Existing API keys can only change their
user's own files, and no longer read the pool's capacity. Read
[Upgrading](https://github.com/Kayamii/UniDisk/blob/v1.3.0/docs/UPGRADING.md#from-120-to-130)
first.

### Added
- Sharing in the app. Uploading or creating a folder at the top level asks
  who can see it (only me, everyone, or specific people and roles). **Share**
  in an item's menu adds people and roles, opens it to everyone and manages
  its public links in one place, and always shows who can really open the
  item, including through a folder above. A **Shared** page lists what's
  shared with you and by you; people who can't upload start there. Shared
  items are marked, and only actions that will work are offered.
- Uploads continue while you move around the app, and past a file that
  fails; what couldn't be uploaded is listed at the end.
- An item's owner sees every public link to it, also those made by people
  it's shared with, and can remove them (`GET /api/presigned?file_id=`;
  needs `files.download`, like all public links). Each link says who made it
  (`created_by`) and whether it still works (`working`).
- **My storage** for people who aren't admins: how much they store, by type,
  their largest files, what they share and how much room is left
  (`GET /api/me/usage`). Admins see usage by user on the Storage Pool page
  (`GET /api/stats/users`).
- Admins see everyone's files with their owners, or just their own, and
  choose under Storage Pool what new files start as.
- Listings and search say what the caller can do with each item (`access`,
  `can_modify`) and, to its owner, whether it's `shared` (itself or
  through a folder above);
  `GET /api/files?owner=me` lists only the caller's own top-level items;
  `GET /api/files/{id}/access` includes shares inherited from folders above.
- Sharing API: choose who sees a new upload or folder (`visibility` =
  private, everyone, or custom roles and users, with view or edit); manage
  an item's shares (`GET`/`PUT /api/files/{id}/access`) or many at once
  (`PUT /api/files/access`); list `shared-with-me` (each shared folder once)
  and `shared-by-me`, both paged; a directory of users and roles to share
  with (signed-in sessions only). Only an item's owner or a `files.all`
  user manages its shares, and changing them needs `files.upload` (a
  read-only API key can't); indexed content can only be shared to view.
- JSON request bodies are limited to 1 MiB.
- Setting `default_upload_visibility` (`private` or `everyone`) for new
  top-level items; private by default.
- Users with `files.all` see each top-level item's owner.

### Security
- Files are private to the user who uploaded them. Everything inside a
  top-level folder belongs to that folder's owner, including what others
  add to it. Other users reach someone's files only when they're shared
  with them, their role or everyone (view or edit, covering everything
  inside a folder). Changing other people's files needs ownership or an
  edit share on the folder holding them. Items a user can't reach never
  show up in lists or search, and opening, changing or linking to them
  answers 404.
- A public link works only while its creator can still see the file, so
  revoking a share also stops the links made through it.
- New privilege `files.all` ("See and manage all files"). The Admin role has
  it; it can be added to custom roles and to API keys of users who hold it.

### Fixed
- Deleting a user no longer deletes the records of their files and of the
  storage accounts they connected (which left the objects orphaned in the
  providers): both move to whoever deletes the user.
- Uploading a file whose name is taken in that folder says so (409) before
  anything is sent to a provider, instead of blaming the provider (502).

### Changed
- The connected accounts and their capacity are shown only to users with
  `files.all` or `providers.manage`. For others, and for API keys without
  `files.all`, `GET /api/stats` answers 403 and `GET /api/accounts` returns
  only each account's `id` and `provider`. An indexed account's folder is
  named after the account, so people it's shared with still see that name.
- Upgrading shares every existing top-level item with everyone, view only,
  so nobody loses sight of a file; new uploads are private.
- A user's root folder lists the items they own (everything for `files.all`).
- `PUT /api/settings` changes only the fields it's sent.
- Indexed provider content is visible to `files.all` users until it's shared.

## [1.2.0] — 2026-12-22

A livelier interface, a layout for phones and tablets, and real usage figures
for S3 accounts. No migration. If you read `available_bytes` from the API,
see [Upgrading](https://github.com/Kayamii/UniDisk/blob/v1.2.0/docs/UPGRADING.md#from-111-to-120).

### Added
- Phone and tablet layout: below 1024 px the sidebar becomes a drawer opened
  from a top bar, so content gets the full width. Below 640 px pages use
  tighter margins, the Files toolbar stacks, a file's date, a user's status
  and an API key's prefix and permissions move under the name instead of
  their own columns, provider actions move under each account, and buttons
  get larger tap targets. Below 768 px form fields use 16 px text so iOS
  doesn't zoom in.
- Dialogs keep a margin on small screens and scroll when taller than the
  window.

### Changed
- The Storage Pool bar now shows the pool as its accounts side by side, each
  as wide as its quota and filled as far as it's used. In the account list,
  accounts above the routing threshold or almost full are marked with an
  icon, a label and a colour, and each account's bar shows where the
  threshold is; in the bar, the state is in each segment's tooltip and
  accessible name. The headline counts accounts that report a quota, and
  usage on accounts without one is listed separately.
- Motion and feedback across the app: the sidebar highlight slides to the
  current page, a folder's rows settle in when it opens (and new rows when
  they appear), dialogs and menus open from where they belong, buttons
  respond to presses, and an upload shows activity before its first bytes
  arrive. With reduced motion turned on in the system, nothing slides or
  scales: the sidebar highlight moves without sliding, and dialogs, menus,
  tooltips and new rows only fade.
- Provider names are shown as "Google Drive", "S3", … instead of internal ids.
- File dates are shorter: a time for today's changes, a date otherwise, in
  the browser's language, with the full date and time on hover.
- Text selection, the text cursor and scrollbars follow the theme. A grid
  item's actions can be reached with the keyboard, and icon-only buttons
  have accessible names.
- API: `available_bytes` in `GET /api/stats` is the free space of accounts
  that have a quota, added up per account. Usage on accounts without a quota
  (such as S3) or above their quota no longer reduces it, so `used_bytes` can
  now be larger than `total_bytes`.

### Fixed
- S3-compatible accounts showed 0 B used whatever they held. They now show
  the total size of the files UniDisk knows in the bucket (uploaded through
  UniDisk, or found by a scan) on the Storage Pool and Providers pages.
- Error text and destructive menu items are readable in both themes (the
  dark theme's red was about 2:1 against the background, the light theme's
  3.8:1), and destructive buttons have white text at 4.5:1 or more, hover
  included.

## [1.1.1] — 2026-12-18

Upgrading from 1.1.0 needs no migration. If UniDisk runs behind a reverse
proxy, see [Upgrading](https://github.com/Kayamii/UniDisk/blob/v1.1.1/docs/UPGRADING.md#from-110-to-111).

### Security
- Repeated failed sign-ins are throttled: after 5 failures for an account
  from one client (or 30 from one client across accounts) within 15 minutes,
  further attempts — even with the right password — get
  `429 Too Many Requests` with `Retry-After` until the 15 minutes are up. A
  client is an IPv4 address or an IPv6 /64. Wrong
  current passwords when changing the password are limited to 5 per user.
  Behind a reverse proxy, set the new `UNIDISK_TRUSTED_PROXIES` to the
  proxy's address so clients are told apart.

### Fixed
- Uploads larger than 250 MB to OneDrive, 150 MB to Dropbox and 50 MB to Box
  no longer fail: large files now go through the providers' chunked upload
  sessions, holding one chunk in memory and retrying a failed chunk. For
  OneDrive and Box this needs the upload's `Content-Length` (browsers always
  send it); an upload without one keeps the old limit.
- Dropbox uploads escape non-ASCII file names (e.g. `résumé.pdf`) in the
  request header, as Dropbox's API requires; they were sent unescaped.
- Uploads sent without a `Content-Length` are recorded with their real size
  instead of 0 bytes.

## [1.1.0] — 2026-12-17

### Security
- OAuth `state` tokens are no longer accepted as session tokens.
- pCloud network errors no longer include the access token in their message.
- Upload/download errors no longer return raw provider responses to the
  client; details are logged server-side.
- File and folder names are validated (no `/`, `\`, `.`/`..`, control
  characters, max 255 bytes), so a name can't escape its S3 key prefix.
- File downloads (including public share links) are sent with
  `X-Content-Type-Options: nosniff` and a sandboxing Content-Security-Policy,
  so a stored MIME type can never make a file run as active content on
  UniDisk's origin.
- Go dependencies updated (x/net, grpc, otel) and the toolchain moved to the
  supported Go 1.26 line; frontend dependencies patched via `npm audit fix`.
- Frontend: react-router-dom 6 → 7 (open-redirect and ReDoS advisories) and
  Vite 5 → 6 (dev-server advisories, including esbuild's). `npm audit`
  reports no known vulnerabilities.

### Added
- **Indexing of existing provider content (UD-001).** A scan lists what an
  account already holds, using metadata APIs only, and shows it in the file
  manager under a folder named after the account. Indexed items are read-only
  in UniDisk: browse, search, preview, download and share, but no rename,
  delete or upload into them. Supported for all six providers.
  - New accounts are scanned automatically. **Providers → Scan / Rescan** runs
    a scan on demand and shows live progress and errors.
  - Scans run in the background, retry transient failures, and resume after a
    restart.
  - Rescans are idempotent. Objects removed from the provider leave the index
    only when a scan completes.
  - Files uploaded through UniDisk are not indexed twice.
  - New endpoints: `POST /api/accounts/{id}/scan` and `GET /api/scans`
    (`providers.manage`).
- `GET /api/files` accepts optional `limit`/`offset` paging. The file manager
  loads large folders 500 entries at a time.
- Numbered schema migrations, with an automatic database backup before
  migrating. See [docs/UPGRADING.md](docs/UPGRADING.md).
- **Reconnect** for an existing provider account whose authorization expired.
  It re-authorizes the same account, so files stored on it stay linked; the
  sign-in must be the same provider login.

### Fixed
- The browser-tab icon is now the full-colour UniDisk mark without the dark
  tile, with a thin outline so it stays visible on light and dark tab bars
  (it also follows the system light/dark theme where browsers support SVG
  icons). The sidebar and sign-in page show the full-colour mark instead of a
  monochrome glyph in a white square.
- Box and OneDrive accounts no longer stop working after their refresh token
  rotates: refreshed tokens are now saved (encrypted) and access tokens are
  reused until they expire. Refreshes are serialized per account, so
  concurrent operations can't spend Box's single-use refresh token twice. An
  account whose authorization is revoked is marked "needs reconnection" and
  skipped for new uploads.
- OneDrive and pCloud uploads no longer overwrite an existing file with the
  same name in the account; they rename instead.
- Creating a folder or uploading into a parent that doesn't exist or isn't a
  folder now returns 400 (and nothing is sent to a provider).
- GitHub Release notes list the image tags that actually exist (`:1.2.3`,
  not `:v1.2.3`), and mention Docker Hub only when it is configured.
- Multi-arch release images build by cross-compiling instead of under QEMU
  emulation, which had made the arm64 publish exceed the 6-hour CI limit.

### Changed
- Disconnecting an account also removes its index of existing content. Nothing
  is deleted in the provider.
- `main` is the only long-lived branch; the `dev` branch and `:dev` image are
  retired. See CONTRIBUTING.md for branch naming.
- The `:latest` image tag now moves only when a stable version is released;
  merges to `main` publish `:main` only, and pre-release tags (e.g.
  `v1.2.0-rc.1`) never move `:latest` or become the latest GitHub Release.
- CI now also runs gofmt, golangci-lint, the race detector, store-backed API
  tests, ESLint, and an arm64 image build on every pull request.

## [1.0.0] — 2026-06-06

First stable release. 🎉

### Storage providers
- Unified storage pool across **6 provider types**: Google Drive, Dropbox,
  OneDrive, Box, pCloud, and any **S3-compatible** store (Amazon S3, Backblaze
  B2, Wasabi, Cloudflare R2, MinIO, DigitalOcean Spaces).
- Connect **unlimited accounts** per provider — capacity grows as you add more.
- One-click OAuth **"Connect"** flow for the cloud providers, plus a manual
  credential form for S3. Credentials are verified live before saving.
- **Round-robin routing** with a configurable fill threshold; falls back to the
  account with the most free space when all are near full.

### File management
- Folders, **drag-and-drop upload**, search, grid/list views, rename, delete.
- **Stream-through** transfers (no server-side disk buffering) with live upload
  speed and download progress.
- In-app **preview** for images, PDF, video, audio, and text/code.
- File-type icons.

### Access control & sharing
- **RBAC** with built-in Admin and Viewer roles plus custom roles and granular
  privileges. Admin-managed users with forced first-login password change. No
  open sign-up; the first admin is seeded from the environment.
- **Scoped API keys** (file permissions only, never exceeding the owner) for
  programmatic upload/download.
- **Presigned share links** — public, expiring, direct-download URLs.

### Security
- Provider credentials are **AES-256-GCM encrypted at rest**.
- Auto-detects its public URL, so links and OAuth redirects work by IP, by DNS,
  or behind a reverse proxy with no configuration.
- CI: build/test, `govulncheck`, CodeQL, and Trivy container scanning.

### Deployment
- Single container (Go API + React SPA + SQLite). Multi-arch images
  (`linux/amd64`, `linux/arm64`) on GHCR and Docker Hub.

[Unreleased]: https://github.com/Kayamii/UniDisk/compare/v1.10.0...HEAD
[1.10.0]: https://github.com/Kayamii/UniDisk/releases/tag/v1.10.0
[1.9.0]: https://github.com/Kayamii/UniDisk/releases/tag/v1.9.0
[1.8.0]: https://github.com/Kayamii/UniDisk/releases/tag/v1.8.0
[1.7.0]: https://github.com/Kayamii/UniDisk/releases/tag/v1.7.0
[1.6.0]: https://github.com/Kayamii/UniDisk/releases/tag/v1.6.0
[1.5.0]: https://github.com/Kayamii/UniDisk/releases/tag/v1.5.0
[1.4.0]: https://github.com/Kayamii/UniDisk/releases/tag/v1.4.0
[1.3.1]: https://github.com/Kayamii/UniDisk/releases/tag/v1.3.1
[1.3.0]: https://github.com/Kayamii/UniDisk/releases/tag/v1.3.0
[1.2.0]: https://github.com/Kayamii/UniDisk/releases/tag/v1.2.0
[1.1.1]: https://github.com/Kayamii/UniDisk/releases/tag/v1.1.1
[1.1.0]: https://github.com/Kayamii/UniDisk/releases/tag/v1.1.0
[1.0.0]: https://github.com/Kayamii/UniDisk/releases/tag/v1.0.0
