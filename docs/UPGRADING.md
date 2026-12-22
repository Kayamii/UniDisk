# Upgrading UniDisk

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
