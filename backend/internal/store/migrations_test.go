package store

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// openRaw opens a SQLite file without running migrations, skipping the test
// when the cgo driver is unavailable (unless CI requires it).
func openRaw(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", path+"?_foreign_keys=on")
	if err == nil {
		err = db.Ping()
	}
	if err != nil {
		if strings.Contains(err.Error(), "CGO_ENABLED=0") && os.Getenv("UNIDISK_REQUIRE_SQLITE") == "" {
			t.Skip("sqlite3 driver unavailable (built without cgo)")
		}
		t.Fatal(err)
	}
	return db
}

func mustExec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func userVersion(t *testing.T, db *sql.DB) int {
	t.Helper()
	var v int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// v100Database writes a database exactly as UniDisk v1.0.0 could have left
// it: the baseline schema, populated, including
//   - duplicate names at the root (v1.0.0's UNIQUE(parent_id, name) did not
//     cover NULL parents);
//   - two rows for one provider object (v1.0.0's OneDrive and pCloud uploads
//     overwrote a same-named file and returned the same id);
//   - a deleted file, so the AUTOINCREMENT counter is ahead of the max id.
func v100Database(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "unidisk.db")
	db := openRaw(t, path)
	defer func() { _ = db.Close() }()
	mustExec(t, db, schema)
	mustExec(t, db, `INSERT INTO roles (id, name, is_system) VALUES (1, 'Admin', 1)`)
	mustExec(t, db, `INSERT INTO users (id, email, password_hash, role_id) VALUES (1, 'a@x', 'h', 1)`)
	mustExec(t, db, `INSERT INTO accounts (id, user_id, provider, display_name, credentials_json)
	                 VALUES (1, 1, 's3', 'bucket', 'enc')`)
	mustExec(t, db, `INSERT INTO files (id, user_id, parent_id, name, is_dir, mime_type) VALUES
		(1, 1, NULL, 'Docs', 1, 'inode/directory'),
		(2, 1, NULL, 'Docs', 1, 'inode/directory'),
		(3, 1, NULL, 'Docs (2)', 0, 'text/plain')`)
	mustExec(t, db, `INSERT INTO files (id, user_id, parent_id, name, size_bytes, mime_type, account_id, remote_id)
	                 VALUES (4, 1, 1, 'report.pdf', 42, 'application/pdf', 1, 'ab12cd34/report.pdf')`)
	mustExec(t, db, `INSERT INTO files (id, user_id, parent_id, name, size_bytes, mime_type, account_id, remote_id) VALUES
		(5, 1, NULL, 'same.pdf', 1, 'application/pdf', 1, 'FILEID-77'),
		(6, 1, 1, 'same.pdf', 1, 'application/pdf', 1, 'FILEID-77')`)
	mustExec(t, db, `INSERT INTO files (id, user_id, name) VALUES (9, 1, 'deleted later')`)
	mustExec(t, db, `DELETE FROM files WHERE id = 9`)
	mustExec(t, db, `INSERT INTO presigned_urls (token, file_id, created_by) VALUES ('tok', 4, 1)`)
	if v := userVersion(t, db); v != 0 {
		t.Fatalf("baseline user_version = %d, want 0", v)
	}
	return path
}

func TestMigrateV100DatabasePreservesData(t *testing.T) {
	path := v100Database(t)
	st, err := Open(path)
	if err != nil {
		t.Fatalf("open v1.0.0 database: %v", err)
	}
	defer func() { _ = st.Close() }()
	ctx := context.Background()

	if v := userVersion(t, st.db); v != SchemaVersion() {
		t.Fatalf("user_version = %d, want %d", v, SchemaVersion())
	}

	// Rows, ids and links survive; v1.0.0 rows become "managed".
	f, err := st.FileByID(ctx, 4)
	if err != nil {
		t.Fatal(err)
	}
	if f.Name != "report.pdf" || *f.ParentID != 1 || *f.AccountID != 1 || *f.RemoteID != "ab12cd34/report.pdf" ||
		f.SizeBytes != 42 || f.Origin != OriginManaged || !f.Downloadable {
		t.Fatalf("migrated file = %+v", f)
	}
	var links int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM presigned_urls WHERE file_id = 4`).Scan(&links); err != nil || links != 1 {
		t.Fatalf("presigned link lost: %d, %v", links, err)
	}

	if l, _, err := st.ResolvePresigned(ctx, "tok"); err != nil || l.HasPassword || l.MaxDownloads != nil || l.ExpiresAt != nil || l.RevokedAt != nil || l.IsDir {
		t.Fatalf("an old link: %+v, %v", l, err)
	}

	// Names are untouched, duplicates at the root included.
	names := map[int64]string{}
	rows, err := st.db.Query(`SELECT id, name FROM files WHERE parent_id IS NULL`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id int64
		var n string
		_ = rows.Scan(&id, &n)
		names[id] = n
	}
	_ = rows.Close()
	if names[1] != "Docs" || names[2] != "Docs" || names[3] != "Docs (2)" {
		t.Fatalf("root names after migration = %v", names)
	}

	// Both rows that share one provider object survived.
	var shared int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM files WHERE remote_id = 'FILEID-77'`).Scan(&shared); err != nil || shared != 2 {
		t.Fatalf("rows sharing a remote id = %d (%v), want 2", shared, err)
	}

	// Ids of deleted v1.0.0 files are not reused.
	nf, err := st.CreateFile(ctx, &File{UserID: 1, Name: "new after upgrade"})
	if err != nil {
		t.Fatal(err)
	}
	if nf.ID <= 9 {
		t.Fatalf("new file got id %d, reusing a deleted v1.0.0 id", nf.ID)
	}

	// Referential integrity holds.
	fk, err := st.db.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	if fk.Next() {
		t.Fatal("foreign key violations after migration")
	}
	_ = fk.Close()

	// A full pre-migration copy was written and is still a v1.0.0 database.
	backups, _ := filepath.Glob(path + ".pre-v*.bak")
	if len(backups) != 1 {
		t.Fatalf("backups = %v, want exactly one", backups)
	}
	bdb := openRaw(t, backups[0])
	defer func() { _ = bdb.Close() }()
	var n int
	if err := bdb.QueryRow(`SELECT COUNT(*) FROM files`).Scan(&n); err != nil || n != 6 {
		t.Fatalf("backup has %d files (%v), want 6", n, err)
	}
	if v := userVersion(t, bdb); v != 0 {
		t.Fatalf("backup user_version = %d, want 0", v)
	}
}

func TestMigratedSchemaConstraints(t *testing.T) {
	st, err := Open(v100Database(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	ctx := context.Background()

	// As in v1.0.0, names are unique within a folder (not at the root).
	if _, err := st.CreateFile(ctx, &File{UserID: 1, Name: "Docs", IsDir: true}); err != nil {
		t.Fatalf("v1.0.0 allowed a duplicate name at the root; now: %v", err)
	}
	parent := int64(1)
	if _, err := st.CreateFile(ctx, &File{UserID: 1, ParentID: &parent, Name: "report.pdf"}); err == nil {
		t.Fatal("duplicate managed name in a folder was accepted")
	}
	// Discovered nodes mirror the provider, which may repeat names.
	for _, rid := range []string{"x1", "x2"} {
		if _, err := st.db.Exec(`INSERT INTO files (user_id, parent_id, name, account_id, remote_id, origin)
		                         VALUES (1, 1, 'same.txt', 1, ?, 'discovered')`, rid); err != nil {
			t.Fatalf("discovered duplicate name rejected: %v", err)
		}
	}
	// One index entry per provider object.
	if _, err := st.db.Exec(`INSERT INTO files (user_id, name, account_id, remote_id, origin)
	                         VALUES (1, 'again', 1, 'x1', 'discovered')`); err == nil {
		t.Fatal("the same provider object was indexed twice")
	}
	// A managed upload of an object a scan already indexed takes it over:
	// the discovered entry goes, the managed one stays.
	acct, rid := int64(1), "x2"
	if _, err := st.CreateFile(ctx, &File{UserID: 1, Name: "upload.txt", AccountID: &acct, RemoteID: &rid}); err != nil {
		t.Fatalf("managed row for an indexed object: %v", err)
	}
	var origins []string
	r2, _ := st.db.Query(`SELECT origin FROM files WHERE account_id = 1 AND remote_id = 'x2'`)
	for r2.Next() {
		var o string
		_ = r2.Scan(&o)
		origins = append(origins, o)
	}
	_ = r2.Close()
	if len(origins) != 1 || origins[0] != OriginManaged {
		t.Fatalf("rows for x2 after upload = %v, want just the managed one", origins)
	}
	if _, err := st.db.Exec(`INSERT INTO files (user_id, name, origin) VALUES (1, 'bad', 'other')`); err == nil {
		t.Fatal("unknown origin accepted")
	}
}

func TestReopenIsIdempotent(t *testing.T) {
	path := v100Database(t)
	for i := 0; i < 3; i++ {
		st, err := Open(path)
		if err != nil {
			t.Fatalf("open #%d: %v", i+1, err)
		}
		_ = st.Close()
	}
	if backups, _ := filepath.Glob(path + ".pre-v*.bak"); len(backups) != 1 {
		t.Fatalf("backups after reopening = %v, want one", backups)
	}
}

func TestFreshDatabaseNeedsNoBackup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fresh.db")
	db := openRaw(t, path) // skips without sqlite
	_ = db.Close()
	_ = os.Remove(path)
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	if v := userVersion(t, st.db); v != SchemaVersion() {
		t.Fatalf("fresh user_version = %d", v)
	}
	if backups, _ := filepath.Glob(path + ".pre-v*.bak"); len(backups) != 0 {
		t.Fatalf("fresh install wrote a backup: %v", backups)
	}
}

func TestNewerDatabaseIsRefused(t *testing.T) {
	path := v100Database(t)
	db := openRaw(t, path)
	mustExec(t, db, `PRAGMA user_version = 99`)
	_ = db.Close()
	if _, err := Open(path); err == nil || !strings.Contains(err.Error(), "newer") && !strings.Contains(err.Error(), "only knows") {
		t.Fatalf("opening a newer schema = %v, want a clear refusal", err)
	}
}

// v1.0.0's own queries must still run against a migrated database, so that
// an operator who rolls the binary back without restoring the backup gets a
// working (if discovery-unaware) instance rather than a crash.
func TestV100QueriesRunOnMigratedSchema(t *testing.T) {
	st, err := Open(v100Database(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	rows, err := st.db.Query(`SELECT id, user_id, parent_id, name, is_dir, size_bytes, mime_type,
		account_id, remote_id, created_at, updated_at FROM files WHERE parent_id IS NULL
		ORDER BY is_dir DESC, name COLLATE NOCASE ASC`)
	if err != nil {
		t.Fatalf("v1.0.0 listing query: %v", err)
	}
	_ = rows.Close()
	if _, err := st.db.Exec(`INSERT INTO files (user_id, parent_id, name, is_dir, size_bytes, mime_type, account_id, remote_id)
		VALUES (1, NULL, 'from-v100', 0, 1, 'text/plain', 1, 'k')`); err != nil {
		t.Fatalf("v1.0.0 insert: %v", err)
	}
}
