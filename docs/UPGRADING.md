# Upgrading UniDisk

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
   - **2:** the `scans` and `scan_queue` tables are added.

   A migration that fails is rolled back, and UniDisk exits with the error
   instead of starting on a half-migrated database.
3. The schema version is recorded in SQLite's `user_version`. Later starts do
   nothing and write no further backups.

Nothing in your provider accounts is touched by the migration.

### Behaviour changes

- **Duplicate names at the root.** 1.0.x enforced unique names within a folder,
  except at the top level. If your database has two top-level items with the
  same name, the newer ones are renamed to `name (2)`, `name (3)`, …. This only
  changes UniDisk's metadata; the files in your providers are not touched.
  From now on, creating a duplicate at the top level returns `409` like
  anywhere else.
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
