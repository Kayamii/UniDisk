# Upgrading UniDisk

## From 1.9.0 to 1.10.0

1.10.0 changes the database schema. Back up `/data` first (the automatic copy
doesn't include `unidisk.key`) and make sure there's room for one more copy of
`unidisk.db`. Then replace the image and restart: the first start copies the database to
`/data/unidisk.db.pre-v17-<timestamp>.bak` and migrates it, which takes seconds.
Upgrading straight from an older version works the same way, but read its
sections below too.

**Wait with compressing until you're sure you'll stay on 1.10.0.** The copy from before
the upgrade doesn't know about compressed files, and their originals are deleted. Nothing is
compressed unless you ask for it, or change **Compression** on the **Storage Pool** page.

**Compressing uses your providers and your disk.** Each file is downloaded twice and uploaded
once, which may cost something, and the compressed file is kept in the data directory until it's
uploaded. See [the README](../README.md#compress-files).

**If other programs read what UniDisk stores** in your accounts, compressed files get a new
object there, called `<name>.zst`.

**API clients:** nothing changes for them. New: `GET /api/compression`,
`/api/files/{id}/compression` and the setting `compression_auto`.

### Rolling back to 1.9.0

1.9.0 refuses to start on the migrated database. Stop UniDisk, restore the copy,
then start the 1.9.0 image. If you upgraded straight from an older version, this
is still the copy to restore: start that version's image with it. If there are
several `.pre-v17-` copies, because the upgrade needed more than one attempt, use
the oldest one from this upgrade. It replaces the current database, so copy
`/data` elsewhere first if you may need to look something up in it.

```bash
cp /data/unidisk.db.pre-v17-<timestamp>.bak /data/unidisk.db
rm -f /data/unidisk.db-wal /data/unidisk.db-shm
```

**Files that were compressed after the upgrade can't be opened then.** They're in the list,
but their originals are gone. Download the ones you need before you roll back. If it's too late for that,
their content is still in the account as `<name>.zst`: a [zstd](https://facebook.github.io/zstd/)
program opens it, and you can upload the result again.

Changes made after the upgrade are not in the copy; what that means for deleted,
replaced, moved and shared files is the same as [below](#rolling-back-to-150), and for public
links and upload requests as [here](#rolling-back-to-170).

## From 1.8.0 to 1.9.0

1.9.0 changes the database schema. Back up `/data` first (the automatic copy
doesn't include `unidisk.key`). Then replace the image and restart: the first start copies the
database to `/data/unidisk.db.pre-v16-<timestamp>.bak` and migrates it. Upgrading
straight from an older version works the same way, but read its sections below too.

**Large libraries need some time and space.** UniDisk doesn't answer until the migration is done.
With a million files and 100,000 older versions it took 20 seconds on a small server, and the
database grew from 350 to 610 MB. Make sure there's room for four times the size of
`unidisk.db`, and don't let a health check restart the container meanwhile: an
interrupted migration changes nothing, but starts over.

**UniDisk starts to ask the providers about uploaded files**, up to about 500 per account every
hour, beginning a minute after the start. That uses a few of the requests that providers allow, and on S3
costs what so many `HEAD` requests cost. If files were deleted or changed at a
provider in the past, admins now see a notice on the **Storage Pool** page. See
[the README](../README.md#files-that-disappear-at-a-provider).

**Two files with the same content since 1.0.0.** If two uploads of the same name to
OneDrive or pCloud ended up as one there with 1.0.0, both still show the later content.
Deleting one no longer affects the other. What the first one contained can't be brought back.

**API clients:** nothing changes for them. New: `GET /api/integrity` and
`POST /api/integrity/check`.

### Rolling back to 1.8.0

1.8.0 refuses to start on the migrated database. Stop UniDisk, restore the copy,
then start the 1.8.0 image. If you upgraded straight from an older version, this
is still the copy to restore: start that version's image with it. If there are
several `.pre-v16-` copies, because the upgrade needed more than one attempt, use
the oldest one from this upgrade. It replaces the current database, so copy
`/data` elsewhere first if you may need to look something up in it.

```bash
cp /data/unidisk.db.pre-v16-<timestamp>.bak /data/unidisk.db
rm -f /data/unidisk.db-wal /data/unidisk.db-shm
```

Changes made after the upgrade are not in the copy; what that means for deleted,
replaced, moved and shared files is the same as [below](#rolling-back-to-150), and for public
links and upload requests as [here](#rolling-back-to-170).

## From 1.7.0 to 1.8.0

1.8.0 changes the database schema. Back up `/data` first (the automatic copy
doesn't include `unidisk.key`) and make sure there's room for two more copies of
`unidisk.db`: one stays, the other is only needed during the upgrade. Then
replace the image and restart: the first start copies the database to
`/data/unidisk.db.pre-v14-<timestamp>.bak` and migrates it, which takes seconds.
Upgrading straight from an older version works the same way, but read its
sections below too.

**Public links keep their addresses and what they do**: a link to a file without a
password or limit is still the download itself. But one now stops while whoever made it may
not download files, not only while they can't open the item. If you took `files.download`
away from a role, check whether its members' links should go on; they work again once the
privilege is back.

**Admins can see everyone's public links** on the new page, with the new privilege
`shares.manage`. Custom roles don't have it until you tick it.

**Anyone who can upload can now ask outsiders for files.** With `files.upload` and edit
access to a folder, people can make a link to send files into it. By default what arrives
waits for review. There's no switch to turn this off for a role other than taking away `files.upload`.

**If a proxy is in front of UniDisk,** the new addresses under `/u/` have to reach it like those
under `/s/`: a rule that only lets some paths through needs `/u/` added. Set
`UNIDISK_TRUSTED_PROXIES`, or all visitors count as one for the limits on wrong
passwords and on files sent. If the proxy limits how long a request takes, allow enough for the
largest folder that can be downloaded.

**API clients:**

- `GET /api/presigned` also lists your links that were revoked in the last 90 days, and those whose item
  you can't open now, with an empty `file_name` and `url`. Go by the new `status`: only
  `working` ones work.
- `DELETE /api/presigned/{id}` revokes a link; it stays in the list for 90 days.
- `expires_in_hours` for a link can be up to 87,840 (10 years). More is refused with `400`.
- With a password or a limit, a link to a file answers with a page; add `?download=1`. Links without
  either still are the file.
- New: `GET /api/files/{id}/zip`, `PUT /api/presigned/{id}`, `/api/upload-requests` and `/u/{token}`.

### Rolling back to 1.7.0

1.7.0 refuses to start on the migrated database. Stop UniDisk, restore the copy,
then start the 1.7.0 image. If you upgraded straight from an older version, this
is still the copy to restore: start that version's image with it. If there are
several `.pre-v14-` copies, because the upgrade needed more than one attempt, use
the oldest one from this upgrade. It replaces the current database, so copy
`/data` elsewhere first if you may need to look something up in it.

```bash
cp /data/unidisk.db.pre-v14-<timestamp>.bak /data/unidisk.db
rm -f /data/unidisk.db-wal /data/unidisk.db-shm
```

Changes made after the upgrade are not in the copy; what that means for deleted,
replaced, moved and shared files is the same as [below](#rolling-back-to-150). Public links
made since then stop working, and **those you revoked since then work again**: remove them in
1.7.0 as well. Upload requests are gone. Files sent for them, reviewed or not, stay at the
storage provider without UniDisk knowing them: accept and download what you need first, or
find them with a scan.

## From 1.6.0 to 1.7.0

1.7.0 changes the database schema. Back up `/data` first (the automatic copy
doesn't include `unidisk.key`) and make sure there's room for two more copies of
`unidisk.db`: one stays, the other is only needed during the upgrade. Then
replace the image and restart: the first start copies the database to
`/data/unidisk.db.pre-v11-<timestamp>.bak` and migrates it. Upgrading straight from
an older version works the same way, but read its sections below too.

**Uploads at a time are limited**, to 4 for each user and 32 for all. The app sends one
file after another, so this is about scripts: another upload waits up to 10 seconds,
and is then refused with `429` and `Retry-After`. If yours send more at a time, raise
the limit under **Storage Pool** (up to 64 for each user), or have them try again. An
upload on which nothing arrives for a minute is given up.

**Large uploads are sent in parts** of 8 MB by the app. If a proxy in front of UniDisk
limits the size of a request, it now only has to allow one part and some room, 10 MB
say; scripts that send files in one request still need more. While a part is on its way,
the server holds it in memory: with the default limits that's up to 32 parts, so 256 MB
if that many people upload at once. Uploads to pCloud, which takes no parts, use up to
10 GB in the data directory instead. Set `UNIDISK_UPLOAD_SPOOL_GB` to change that.

**If you use `docker-compose.yml`:** take over the new one, or add the lines for
`UNIDISK_TRUSTED_PROXIES` and `UNIDISK_UPLOAD_SPOOL_GB` to yours. Until now, setting
`UNIDISK_TRUSTED_PROXIES` in `.env` had no effect. If it's in there, check that it's
right: it decides whose word UniDisk takes for a visitor's address.

**API clients:**

- Uploads can answer `429`; see above.
- Files uploaded from now on have a `sha256`. Older ones and those found by a scan
  don't.
- Downloads answer a `Range` header with `206` and that part. Before, they ignored it
  and sent everything.
- A public link's `downloads` no longer goes up for `HEAD` requests, nor when a
  download goes on later in the file.
- New: `/api/uploads` to send files in parts, `GET /api/transfers`, and
  `POST /api/files/{id}/stream`. API keys can use the first two with the privileges
  they have.

### Rolling back to 1.6.0

1.6.0 refuses to start on the migrated database. Stop UniDisk, restore the copy,
then start the 1.6.0 image. If you upgraded straight from an older version, this
is still the copy to restore: start that version's image with it. If there are
several `.pre-v11-` copies, because the upgrade needed more than one attempt, use
the oldest one from this upgrade. It replaces the current database, so copy
`/data` elsewhere first if you may need to look something up in it.

```bash
cp /data/unidisk.db.pre-v11-<timestamp>.bak /data/unidisk.db
rm -f /data/unidisk.db-wal /data/unidisk.db-shm
```

Changes made after the upgrade are not in the copy; what that means for deleted,
replaced, moved and shared files is the same as [below](#rolling-back-to-150). Uploads
that aren't finished are lost, and their parts can take up space for a while: most
providers delete them within a week or so. On S3, delete unfinished multipart uploads
yourself, or with a lifecycle rule. The folder `/data/uploads` can be deleted.

## From 1.5.0 to 1.6.0

1.6.0 changes the database schema. Back up `/data` first (the automatic copy
doesn't include `unidisk.key`) and make sure there's room for two more copies of
`unidisk.db`: one stays, the other is only needed during the upgrade. Then
replace the image and restart: the first start copies the database to
`/data/unidisk.db.pre-v9-<timestamp>.bak` and migrates it, which takes seconds
even with a million files. Upgrading straight from an older version works the
same way, but read its sections below too.

**Deleting a file or folder no longer frees its space right away.** It moves to
the recycle bin and is deleted for good, also at the storage provider, after 30
days. If your accounts are nearly full, or something must be gone at once, delete
it in the **Recycle bin** too. Many providers, as before, then keep it for a
while in a trash of their own. Under **Storage Pool**, choose another number of
days, or turn the bin off to delete for good as before. That only counts for
what's deleted from then on.

**Replacing a file keeps what it contained**, up to 10 older versions of each
file, and each takes up space like a file of its own. You can keep fewer, but at
least one, under **Storage Pool**. Unlike with the bin, that also deletes versions
that are already there. Files get versions only once they're replaced in 1.6.0.

People with `settings.manage` who can't see the pool find both settings under
**My storage**.

**People with *Can edit* on a folder** can now replace the files in it. A public
link to such a file then serves the new content. They can also open a file's
older versions, so if something mustn't be seen any more, delete the version in
**Version history** too. What they delete goes to the bin, from where they or the
owner can restore it if their role has `files.delete`. As long as the bin is on,
only the owner and `files.all` can delete for good; before, people with *Can
edit* could too. They can still push out a file's oldest versions by replacing it
many times.

**API clients:**

- `DELETE /api/files/{id}` moves the item to the recycle bin. **A script that
  deletes files to make room needs `?permanent=true`** to do what it did before.
  Only the owner or `files.all` can do that while the bin is on; others get 403.
  1.5.0 ignores the parameter, so you can add it before upgrading.
- API keys with `files.upload` can now replace files too. An upload does so only
  with `?on_conflict=version`. Without `on_conflict`, a name that's taken in a
  folder still answers 409, and names can still repeat at the top level.
- API keys can also use what's new with the privileges they have: with
  `files.delete`, restore from the bin and empty it; with `files.view` and
  `files.download`, open older versions of files their user can change.
- In `GET /api/stats` and `GET /api/me/usage`, the bin and older versions are
  counted apart, under `trash` and `versions`, and not in the files' totals. In
  the accounts' `used_bytes` they are included.

### Rolling back to 1.5.0

1.5.0 refuses to start on the migrated database. Stop UniDisk, restore the copy,
then start the 1.5.0 image. If you upgraded straight from an older version, this
is still the copy to restore: start that version's image with it. If there are
several `.pre-v9-` copies, because the upgrade needed more than one attempt, use
the oldest one from this upgrade. It replaces the current database, so copy
`/data` elsewhere first if you may need to look something up in it.

```bash
cp /data/unidisk.db.pre-v9-<timestamp>.bak /data/unidisk.db
rm -f /data/unidisk.db-wal /data/unidisk.db-shm
```

Changes made after the upgrade are not in the copy:

- Files and folders you deleted since then are listed again, **shared with the
  same people as before, and their public links work again**. Those that were still
  in the recycle bin can be opened; those already deleted for good can't.
- Files replaced since then have the content from before the upgrade, **also for
  the people and public links they're shared with**. If that version was deleted
  meanwhile, also automatically, they can't be opened.
- Files uploaded since then, also those in the recycle bin, and newer versions of
  files, are still at the provider, and a scan finds them, but as read-only indexed files. **Whoever the
  account's folder is shared with can see them, even those that were private.**
- Files and folders moved since then are back where they were. **Whoever could
  open them there can open them again.** The same goes for sharing you changed.
- **Users, API keys and public links you removed since then work again**, and
  passwords and roles are as they were. Remove them again after rolling back.
- Accounts connected since then have to be connected again. Those you disconnected
  are listed again.
- Box accounts, and possibly OneDrive ones, may have to be reconnected under
  **Providers**, because the copy holds an older sign-in.

## From 1.4.0 to 1.5.0

1.5.0 changes the database schema. Back up `/data` first (the automatic copy
doesn't include `unidisk.key`) and make sure there's room for one more copy of
`unidisk.db`. Then replace the image and restart: the first start copies the
database to `/data/unidisk.db.pre-v7-<timestamp>.bak` and adds two empty tables,
for recent files and favorites. Upgrading straight from an older version works
the same way, but read its sections below too.

**Whoever can rename a file or folder can now also move it**, to any folder they
can add to. What's in a folder belongs to the folder's owner and is open to
whoever the folder is shared with, so a move can change both. The app says so
before it happens. Nothing moves at the storage provider.

**This includes people with *Can edit* on someone's folders.** They can't take
anything away from its owner, but they can move things between that owner's
folders they can edit, and so change who can open them. Before, only the owner
and admins could. If that matters, check who has *Can edit* on more than one of
your folders, or on a folder with subfolders that are shared with other people
too.

**UniDisk now remembers the last 200 files each person opened, downloaded or
uploaded**, starting with the upgrade. Only they can see their list, and what's
done with an API key isn't in it. It can't be turned off or cleared. It is stored
in the database, so it's also in your backups.

**API clients:**

- `GET /api/files` answers 400 to a `sort`, `order` or `type` it doesn't know.
  Before, it ignored them. Without them it answers as before.
- API keys with `files.upload` can now move files too, with
  `POST /api/files/move`. It moves them without asking: send `"dry_run": true`
  first to see what would change for people.
- `GET /api/stats` also adds up every file, under `content`. With a million
  files that takes about a second, during which other requests wait. The totals
  are then kept for up to a minute. With `files.all`, the ten largest files are
  looked up on every request, which is quicker.

### Rolling back to 1.4.0

1.4.0 refuses to start on the migrated database. Stop UniDisk, restore the copy,
then start the 1.4.0 image. If you upgraded straight from an older version, this
is still the copy to restore: start that version's image with it. If there are
several `.pre-v7-` copies, because the upgrade needed more than one attempt, use
the oldest one from this upgrade. It replaces the current database, so copy
`/data` elsewhere first if you may need to look something up in it.

```bash
cp /data/unidisk.db.pre-v7-<timestamp>.bak /data/unidisk.db
rm -f /data/unidisk.db-wal /data/unidisk.db-shm
```

Changes made after the upgrade are not in the copy:

- Files and folders moved since then are back where they were. **Whoever could
  open them there can open them again.** The same goes for sharing you changed.
- Files uploaded since then are still at the provider, and a scan finds them, but
  as read-only indexed files. **Whoever the account's folder is shared with can
  see them, even those that were private.**
- Files deleted since then are listed again, but can't be opened.
- **Users, API keys and public links you removed since then work again**, and
  passwords and roles are as they were. Remove them again after rolling back.
- Box accounts, and possibly OneDrive ones, may have to be reconnected under
  **Providers**, because the copy holds an older sign-in.

## From 1.3.1 to 1.4.0

1.4.0 changes the database schema. Back up `/data` first (the automatic copy
doesn't include `unidisk.key`) and make sure there's room for one more copy of
`unidisk.db`, plus about 150 MB per million files. Then replace the image and
restart: the first start copies the database to
`/data/unidisk.db.pre-v6-<timestamp>.bak` and migrates it, which takes seconds
even with a million files. Upgrading straight from an older version works the
same way, but read its sections below too.

**No account is rescanned by itself until you turn it on.** Set **Auto-rescan**
for an account under **Providers**. Each scan lists the whole account, so choose
a longer interval for very large ones, or for providers that limit requests.
Auto-rescan pauses while an account needs to be reconnected.

**What a rescan finds is visible to whoever the account's folder is shared
with**, as before. With Auto-rescan that happens without anyone starting it.

**Search works a little differently.** It looks for every word, in any order,
where it used to look for the exact phrase, and also finds folders. The newest
come first, going by the provider's date for indexed files.

**API clients:**

- `GET /api/files/search` without the new parameters returns only files, at most
  100, as before. Further results are available through the `X-Next-Cursor`
  header. A page can hold fewer results than asked for and still have more after
  it. More than 200 characters in `q` answers 400.
- A scan in `GET /api/scans` can now have the status `cancelled`.

**If you build the image yourself**, it calls itself `dev` unless you pass the
version. In a POSIX shell:

```bash
git fetch --tags && git checkout v1.4.0
UNIDISK_VERSION=$(git describe --tags) docker compose up -d --build
```

### Rolling back to 1.3.1

1.3.1 refuses to start on the migrated database. Stop UniDisk, restore the copy,
then start the 1.3.1 image. If there are several `.pre-v6-` copies, because the
upgrade needed more than one attempt, use the oldest one from this upgrade:

```bash
cp /data/unidisk.db.pre-v6-<timestamp>.bak /data/unidisk.db
rm -f /data/unidisk.db-wal /data/unidisk.db-shm
```

Changes made after the upgrade are not in the copy:

- Files uploaded since then are still at the provider, and a scan finds them, but
  as read-only indexed files. **Whoever the account's folder is shared with can
  see them, even those that were private.**
- Files deleted since then are listed again, but can't be opened.
- **Users, API keys and public links you removed since then work again**, and
  passwords and roles are as they were. Remove them again after rolling back.
- Box accounts, and possibly OneDrive ones, may have to be reconnected under
  **Providers**, because the copy holds an older sign-in.

## From 1.3.0 to 1.3.1

No schema change: replace the image and restart. You can roll back to 1.3.0
the same way. Coming from 1.2.0 or older, read the next section too.

**Deleting a folder now deletes the files in it at the storage provider.**
Many providers move deleted files to their own trash, so the space may only
free up once that is emptied. A big folder takes a while. If a reverse proxy
gives up waiting, the deletion still finishes, unless UniDisk is restarted;
then delete the folder again.

**Files deleted before may still use space.** Earlier versions left the files
of a deleted folder at the provider, and also single files whose deletion
failed there. UniDisk has no record of them any more and doesn't clean them
up. To find them, scan the account under **Providers**: they appear in the
account's folder as indexed, read-only files, next to anything else that was
put there outside UniDisk. Delete the ones you don't need at the provider
itself. **Whoever the account's folder is shared with sees them too:** for
accounts indexed before 1.3.0 that is everyone, unless you changed it. If that
matters, stop sharing the folder before you scan.

**A file its provider won't delete now stays listed**, on its own or in a
folder, so you can try again. If the account needs it, reconnect it under
**Providers** first. If the account no longer works at all, disconnect it, then
delete the files: that removes them from UniDisk only. For API clients,
`DELETE /api/files/{id}` answers 502 instead of 204 in that case, and 409 while
the same item is still being deleted.

## From 1.2.0 to 1.3.0

1.3.0 makes files private to whoever uploads them, and adds sharing with
people, roles and everyone. It changes the database schema. Replace the image
and restart: the first start copies the database to
`/data/unidisk.db.pre-v4-<timestamp>.bak`, then migrates it. Upgrading straight
from 1.1.x works the same way. Before you start, back up `/data` (the copy
doesn't include `unidisk.key`) and make sure there's room for one more copy of
`unidisk.db`.

### What changes for people

- **Nothing disappears.** Everything already at the top level, including
  indexed accounts, is shared with everyone, view only. People find other
  people's items under **Shared**; **Files** shows their own. For admins,
  **Files** still shows everyone's.
- **Only owners and admins can change those files.** Everything in a top-level
  folder belongs to whoever created that folder, including files other people
  put there: they can still open them, but no longer rename or delete them. To
  let people add, rename and delete inside a folder, its owner or an admin
  gives them *Can edit* on it. The shared folder itself, and single top-level
  files, can only be changed by their owner or an admin.
- **New files and folders at the top level are private** unless the uploader
  chooses otherwise. Someone with `settings.manage` can change what they start
  as, under **Storage Pool → New files**.
- **Inside a folder, new files follow the folder.** Folders from before the
  upgrade are shared with everyone, so **files added to them are visible to
  everyone** until you stop sharing the folder. The same goes for what a new
  scan finds in an account that was already indexed.
- **Accounts indexed for the first time from now on** are visible to admins
  only until you share their folder. The folder is named after the account, so
  whoever you share it with sees that name.
- **Public links keep working** while the person who made them can still see
  the file. If you stop sharing a file with them, their link stops too.
- **Signed-in users can look each other up by email address** to share with
  them (from two letters typed, ten results at most).
- **Deleting a user** keeps their files and storage accounts: both move to
  whoever deletes the user. Their API keys and public links are deleted.

### Custom roles

The new privilege **See and manage all files** (`files.all`) is added to the
Admin role only. A custom role that is meant to manage everyone's files, even
one with every other privilege, needs it ticked under **Roles**. Anyone who can
manage users or roles can give it to themselves.

### API clients and monitoring

Existing API keys don't have `files.all`, including keys made by admins:

- They can still read everything that existed before the upgrade, as it's
  shared with everyone, but only change their user's own files. Renaming,
  deleting or uploading into other people's folders answers 403, unless the
  folder is shared with that user to edit.
- `GET /api/files` without a folder lists only the user's own items. The rest is
  under `GET /api/files/shared-with-me`, 200 items at a time (`?limit=` up to
  1000, and `&offset=`).
- `GET /api/stats` answers 403.
- `GET /api/accounts` returns only each account's `id` and `provider`.

If a client needs any of this back, create a new key under **API Keys** with
**All files, whoever owns them** (`files.all`) ticked; your own role must have
it.

Uploads through the API follow the same rules as in the app: at the top level
they start private, or as set under **New files**, unless you add
`?visibility=everyone`; inside a folder they follow the folder.

### Making existing files private

If existing files should be private as well, an admin can stop sharing one item
at a time in its **Share** dialog, or everything at once with the commands
below (in `bash`, with `curl` and `jq`, signed in as an admin). They remove the
"everyone" share from every top-level item, indexed accounts included. Run them
right after upgrading: they also remove "everyone" from items people have
shared that way on purpose since.

Owners and admins keep access. Everyone else loses it, also to files they put
in someone else's folder, and public links they made to other people's files
stop working, until the files are shared with them again.

```bash
URL=https://your-unidisk
EMAIL=admin@example.com
read -rsp "Password: " PASSWORD; echo

TOKEN=$(jq -n --arg e "$EMAIL" --arg p "$PASSWORD" '{email: $e, password: $p}' |
  curl -sSf "$URL/api/auth/login" -H 'Content-Type: application/json' -d @- |
  jq -er .token)

curl -sSf "$URL/api/files" -H "Authorization: Bearer $TOKEN" |
  jq -c '[.[].id] as $ids | range(0; $ids | length; 1000)
    | {ids: $ids[. : . + 1000], remove: [{principal_kind: "everyone"}]}' |
  while read -r body; do
    curl -sSf -X PUT "$URL/api/files/access" -H "Authorization: Bearer $TOKEN" \
      -H 'Content-Type: application/json' -d "$body" &&
      echo "done: $(jq '.ids | length' <<<"$body") items"
  done
```

It prints one "done" line per 1000 items. If there's no such line, nothing was
changed. To leave indexed accounts shared, replace `[.[].id]` with
`[.[] | select(.origin != "discovered") | .id]`.

### Rolling back to 1.2.0

1.2.0 refuses to start on the migrated database. Stop UniDisk, restore the
copy, then start the 1.2.0 image:

```bash
cp /data/unidisk.db.pre-v4-<timestamp>.bak /data/unidisk.db
rm -f /data/unidisk.db-wal /data/unidisk.db-shm
```

Changes made after the upgrade are not in the copy. **1.2.0 has no private
files:** everyone sees everything again. Files uploaded since the upgrade stay in
your provider accounts; once you scan the account, they appear to everyone as
read-only indexed content, including those that were private.

## From 1.1.1 to 1.2.0

No schema change: replace the image and restart. You can roll back to 1.1.1
the same way.

**S3 accounts now show how much they hold.** The figure is the total size of
the files UniDisk knows in the bucket: those uploaded through UniDisk plus
those found by a scan. Scan an S3 account once after upgrading to include
objects that were already in the bucket.

**API clients reading `GET /api/stats`:**

- `available_bytes` is now the free space of accounts that have a quota,
  added up per account. It used to be total quota minus total usage, so with
  S3 usage now counted it would have dropped, possibly to 0, although no
  quota-limited account filled up. Accounts above their quota no longer pull
  it down either.
- `used_bytes` now includes usage on accounts without a quota (such as S3),
  while `total_bytes` still adds up quotas only. So `used_bytes` can be
  larger than `total_bytes`: use `available_bytes` for free space, not
  `total_bytes - used_bytes`.

The interface works on phones and tablets: below 1024 px the sidebar becomes
a menu opened from the top bar. Nothing needs to change.

## From 1.1.0 to 1.1.1

No schema change: replace the image and restart. You can roll back to 1.1.0
the same way.

**Behind a reverse proxy, set `UNIDISK_TRUSTED_PROXIES`.** 1.1.1 throttles
repeated failed sign-ins per client. Without this setting, every request
seems to come from the proxy, so all users share one limit and someone
guessing passwords could lock everyone out for 15 minutes. Set it to the
address UniDisk sees the proxy connect from, for example
`UNIDISK_TRUSTED_PROXIES=172.18.0.5`, and publish UniDisk's port on
`127.0.0.1` only, or not at all if the proxy shares its Docker network. That
address is not always the obvious one: a proxy on the host reaching a port
published on `127.0.0.1` arrives from Docker's bridge gateway (often
`172.17.0.1`). While the setting is empty, UniDisk logs a warning naming the
address, once per start, the first time it sees `X-Forwarded-For` from a
private or loopback address. See [Configuration](../README.md#configuration).

Large uploads to OneDrive, Dropbox and Box now use chunked upload sessions.
Nothing needs to change, but OneDrive and Box need the upload's
`Content-Length` for this. Browsers always send it. A client that streams
without one keeps the old single-request limit (250 MB on OneDrive, 50 MB on
Box).

## From 1.0.x to 1.1.0

1.1.0 changes the database schema. The upgrade is automatic: on first start
the new version migrates `/data/unidisk.db` in place.

### What happens on first start

1. If the database already holds data, UniDisk first writes a full copy next to
   it, for example:

   ```
   /data/unidisk.db.pre-v2-20261217T174852Z.bak
   ```

   The log says so: `database backed up to … before migrating schema v0 → v2`.
2. The migrations run, each in its own transaction:
   - **1:** the `files` table gains origin and provider-metadata columns.
     Existing rows, ids and names are kept as they are.
   - **2:** the `scans` and `scan_queue` tables are added.

   A migration that fails is rolled back, and UniDisk exits with the error
   instead of starting on a half-migrated database.
3. The schema version is recorded in SQLite's `user_version`. Later starts do
   nothing and write no further backups.

Nothing in your provider accounts is touched by the migration.

### Behaviour changes

- **Indexed content appears in the file manager.** After you scan an account
  (or connect a new one), a read-only folder named after it appears at the
  top level. See [Indexing existing files](../README.md#index-files-already-in-your-accounts).
- **Disconnecting an account also removes its index.** Files you uploaded
  through UniDisk are kept, as before.
- **The `:latest` image tag** now moves only when a stable version is released.
  Use `:main` for unreleased builds.

### Before you upgrade

- Back up `/data` anyway. The automatic copy covers the database but not the
  encryption key `unidisk.key`, which you need to read stored credentials.
- Make sure the volume has room for one more copy of `unidisk.db`.

### Rolling back to 1.0.x

1. Stop UniDisk.
2. Restore the pre-migration copy:

   ```bash
   cp /data/unidisk.db.pre-v2-<timestamp>.bak /data/unidisk.db
   rm -f /data/unidisk.db-wal /data/unidisk.db-shm
   ```

3. Start the 1.0.x image.

Changes made after the upgrade (new uploads, users, …) are not in the copy.
Files uploaded after the upgrade stay in your provider accounts, but 1.0.x will
not know about them.

Do not run 1.0.x on a migrated database without restoring the backup. It can
read the migrated schema, but it would treat indexed provider content as
ordinary files and allow deleting them.

A 1.1.0 binary refuses to start on a database migrated by a newer version, and
says which version it found.
