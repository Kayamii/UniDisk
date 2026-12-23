# Upgrading UniDisk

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
  people's items under **Shared**; **Files** shows their own.
- **Only owners and admins can change those files.** Renaming, deleting or
  adding to someone else's folder now needs an *edit* share from its owner or
  an admin.
- **New files are private** unless the uploader chooses otherwise. An admin can
  change what new files start as under **Storage Pool → New files**.
- **Accounts connected from now on are visible to admins only** until you share
  their folder. An indexed account's folder is named after the account, so
  whoever you share it with sees that name.
- **Public links keep working** while the person who made them can still see
  the file. If you stop sharing a file with them, their link stops too.
- **Signed-in users can look each other up by email address** to share with
  them (from two letters typed, ten results at most).
- **Deleting a user** keeps their files and storage accounts: both move to the
  admin who deletes them.

### Custom roles

The new privilege **See and manage all files** (`files.all`) is added to the
Admin role only. A custom role that is meant to manage everyone's files, even
one with every other privilege, needs it ticked under **Roles**.

### API clients and monitoring

Existing API keys don't have `files.all`, including keys made by admins:

- They reach their user's own files and what's shared with that user, no longer
  everyone's. `GET /api/files` without a folder lists only the user's own items;
  the rest is under `GET /api/files/shared-with-me`.
- `GET /api/stats` answers 403.
- `GET /api/accounts` returns only each account's `id` and `provider`.

If a client needs any of this, create a new key with **See and manage all
files** ticked (you must have it yourself). Uploads through the API are private
too: add `?visibility=everyone` to share them.

### Making existing files private

If existing files should be private as well, an admin can stop sharing one item
at a time in its **Share** dialog, or everything at once with the commands
below (they need `curl` and `jq`). They remove the "everyone" share from every
top-level item, indexed accounts included; owners and admins keep access. Run
them right after upgrading: they also remove "everyone" from items people
have shared that way on purpose since.

```bash
URL=https://your-unidisk
TOKEN=$(curl -s $URL/api/auth/login -H 'Content-Type: application/json' \
  -d '{"email":"admin@example.com","password":"your-password"}' | jq -r .token)

curl -sf $URL/api/files -H "Authorization: Bearer $TOKEN" |
  jq -c '[.[].id] as $ids | range(0; $ids | length; 1000)
    | {ids: $ids[. : . + 1000], remove: [{principal_kind: "everyone"}]}' |
  while read -r body; do
    curl -sf -X PUT $URL/api/files/access -H "Authorization: Bearer $TOKEN" \
      -H 'Content-Type: application/json' -d "$body" || echo "failed: $body"
  done
```

To leave indexed accounts shared, replace `[.[].id]` with
`[.[] | select(.origin != "discovered") | .id]`.

### Rolling back to 1.2.0

1.2.0 refuses to start on the migrated database. Stop UniDisk, restore the
copy, then start the 1.2.0 image:

```bash
cp /data/unidisk.db.pre-v4-<timestamp>.bak /data/unidisk.db
rm -f /data/unidisk.db-wal /data/unidisk.db-shm
```

Changes made after the upgrade are not in the copy. Files uploaded since stay
in your provider accounts, but 1.2.0 won't list them until you scan the
account.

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
