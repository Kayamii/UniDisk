package store

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"testing"
	"time"
)

// recordObjects adds what's missing for rows that a test wrote by hand.
func recordObjects(t *testing.T, s *Store) {
	t.Helper()
	mustExec(t, s.db, `INSERT INTO objects (account_id, remote_id, stored_size, owned, created_at)
		SELECT account_id, remote_id, MAX(size_bytes), MAX(origin = 'managed'), 1 FROM files
		 WHERE is_dir = 0 AND account_id IS NOT NULL AND remote_id IS NOT NULL GROUP BY 1, 2 ON CONFLICT DO NOTHING`)
	mustExec(t, s.db, `INSERT INTO representations (file_id, object_id, original_size, created_at)
		SELECT f.id, o.id, f.size_bytes, 1 FROM files f JOIN objects o ON o.account_id = f.account_id AND o.remote_id = f.remote_id
		 WHERE f.is_dir = 0 AND NOT EXISTS (SELECT 1 FROM representations r WHERE r.file_id = f.id AND r.version_id IS NULL)`)
	if err := s.CheckObjects(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// v18Database is one that v1.8.0 left: files uploaded and found, one of each
// deleted or without an account, versions, a file that waits for review, and two
// files for one object.
func v18Database(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "unidisk.db")
	all := migrations
	migrations = all[:14]
	st, err := Open(path)
	migrations = all
	if err != nil {
		t.Skipf("sqlite unavailable: %v", err) // CI requires sqlite; see the api tests
	}
	defer func() { _ = st.Close() }()
	for _, q := range []string{
		`INSERT INTO roles (id, name) VALUES (1, 'r')`,
		`INSERT INTO users (id, email, password_hash, role_id) VALUES (1, 'a@x', 'h', 1)`,
		`INSERT INTO accounts (id, user_id, provider, display_name, credentials_json) VALUES (1, 1, 's3', 'b', 'x'), (2, 1, 's3', 'c', 'x')`,
		`INSERT INTO files (id, user_id, parent_id, name, is_dir, size_bytes, account_id, remote_id, sha256, origin, trash_id, content_at, created_at) VALUES
			(1, 1, NULL, 'Docs', 1, 0, NULL, NULL, NULL, 'managed', NULL, NULL, '2026-01-02 03:04:05'),
			(2, 1, 1, 'a.txt', 0, 10, 1, 'a3', 'sum', 'managed', NULL, 500, '2026-01-02 03:04:05'),
			(3, 1, 1, 'same.txt', 0, 4, 1, 'same', NULL, 'managed', NULL, NULL, '2026-01-02 03:04:05'),
			(4, 1, NULL, 'same.txt', 0, 4, 1, 'same', NULL, 'managed', NULL, NULL, '2026-01-02 03:04:05.123+01:00'),
			(5, 1, NULL, 'lost.txt', 0, 4, NULL, 'gone', NULL, 'managed', NULL, NULL, '2026-01-02 03:04:05'),
			(6, 1, NULL, 'bin.txt', 0, 5, 2, 'a3', NULL, 'managed', 6, NULL, '2026-01-02 03:04:05'),
			(7, 1, NULL, 'b', 1, 0, 1, '', NULL, 'discovered', NULL, NULL, '2026-01-02 03:04:05'),
			(8, 1, 7, 'found.txt', 0, 7, 1, 'found', NULL, 'discovered', NULL, NULL, '2026-01-02 03:04:05')`,
		`INSERT INTO trash (file_id, owner_id, deleted_at, expires_at) VALUES (6, 1, 1, 2)`,
		`INSERT INTO file_versions (id, file_id, account_id, remote_id, size_bytes, mime_type, uploaded_at, replaced_at, sha256) VALUES
			(1, 2, 1, 'a1', 8, 'text/plain', 100, 200, NULL), (2, 2, 2, 'a2', 9, 'text/plain', 200, 300, 'old')`,
		`INSERT INTO upload_requests (id, token, created_by, title, message, password_hash, max_files, max_file_bytes, allowed_ext, require_review, created_at)
			VALUES (1, 't', 1, 'x', '', '', 5, 9, '', 1, 1)`,
		`INSERT INTO received_files (request_id, status, account_id, remote_id, name, size_bytes, mime_type, sha256, sender_name, sender_email, received_at) VALUES
			(1, 'waiting', 1, 'w1', 'w', 3, 'text/plain', 'ws', '', '', 700), (1, 'added', 1, 'elsewhere', 'x', 3, 'text/plain', '', '', '', 700)`,
	} {
		mustExec(t, st.db, q)
	}
	return path
}

func TestMigrateObjects(t *testing.T) {
	st, err := Open(v18Database(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	ctx := context.Background()
	if err := st.CheckObjects(ctx); err != nil {
		t.Error(err)
	}
	rows, err := st.db.Query(`SELECT account_id || '/' || remote_id || ' ' || stored_size || ' ' || sha256 || ' ' || owned || ' ' || status || ' ' ||
		(SELECT COUNT(*) FROM representations r WHERE r.object_id = o.id) || ' ' || created_at FROM objects o ORDER BY account_id, remote_id`)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		got = append(got, s)
	}
	_ = rows.Close()
	want := []string{
		"1/a1 8  1 available 1 100", "1/a3 10 sum 1 available 1 500", "1/found 7  0 available 1 1767323045", "1/same 4  1 available 2 1767319445",
		"1/w1 3 ws 1 available 0 700", "2/a2 9 old 1 available 1 200", "2/a3 5  1 available 1 1767323045",
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("objects:\n%q\nwant\n%q", got, want)
	}
	for _, c := range []struct {
		file, version int64
		want          Stored
	}{{2, 0, Stored{AccountID: 1, RemoteID: "a3", SizeBytes: 10, StoredAs: 10}}, {2, 2, Stored{AccountID: 2, RemoteID: "a2", SizeBytes: 9, StoredAs: 9}}, {4, 0, Stored{AccountID: 1, RemoteID: "same", SizeBytes: 4, StoredAs: 4}}, {8, 0, Stored{AccountID: 1, RemoteID: "found", SizeBytes: 7, StoredAs: 7}}, {5, 0, Stored{}}, {1, 0, Stored{}}} {
		if got, err := st.StoredContent(ctx, c.file, c.version); got != c.want || (err == nil) != (c.want != Stored{}) {
			t.Errorf("content of %d.%d: %+v %v", c.file, c.version, got, err)
		}
	}
	if used, err := st.FileBytesByAccount(ctx, []int64{1, 2}); err != nil || used[1] != 32 || used[2] != 14 {
		t.Errorf("used: %v %v, want what's shared counted once", used, err)
	}
}

func claim(t *testing.T, s *Store, items ...StoredObject) (remove, done []StoredObject) {
	t.Helper()
	remove, done, err := s.ClaimDeletion(context.Background(), items)
	if err != nil {
		t.Fatal(err)
	}
	return remove, done
}

func (s *Store) count(t *testing.T, query string, args ...any) (n int) {
	t.Helper()
	if err := s.db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// What two files share is only deleted with the second one, whatever UniDisk
// didn't store never, and what a provider refuses to delete stays.
func TestClaimDeletion(t *testing.T) {
	st, err := Open(v18Database(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	ctx := context.Background()
	first, second := StoredObject{FileID: 3, AccountID: 1, RemoteID: "same"}, StoredObject{FileID: 4, AccountID: 1, RemoteID: "same"}

	for what, o := range map[string]StoredObject{
		"found by a scan":     {FileID: 8, AccountID: 1, RemoteID: "found"},
		"replaced meanwhile":  {FileID: 2, AccountID: 1, RemoteID: "a1"},
		"on another account":  {FileID: 2, AccountID: 2, RemoteID: "a3"},
		"version of another":  {FileID: 3, VersionID: 1, AccountID: 1, RemoteID: "same"},
		"received, not found": {FileID: 2, Received: true, AccountID: 1, RemoteID: "elsewhere"},
	} {
		if remove, _ := claim(t, st, o); len(remove) != 0 {
			t.Errorf("%s: may be deleted", what)
		}
	}
	if n := st.count(t, `SELECT COUNT(*) FROM objects WHERE status <> 'available'`); n != 0 {
		t.Errorf("%d objects marked", n)
	}

	// Both at once: the bytes go once.
	if remove, done := claim(t, st, first, second); len(done) != 1 || done[0] != first || len(remove) != 1 || remove[0] != second {
		t.Fatalf("remove %+v, done %+v", remove, done)
	}
	if _, err := st.AnyFileByID(ctx, 3); !errors.Is(err, ErrNotFound) {
		t.Errorf("the first one: %v", err)
	}
	if err := st.KeepObjects(ctx, []StoredObject{second}); err != nil {
		t.Fatal(err)
	}
	if err := st.CheckObjects(ctx); err != nil {
		t.Error(err)
	}
	if n := st.count(t, `SELECT COUNT(*) FROM objects WHERE status <> 'available'`); n != 0 {
		t.Error("the provider didn't delete it, but it's still marked")
	}
	if remove, _ := claim(t, st, second); len(remove) != 1 {
		t.Fatal("again: not to be deleted")
	}
	if err := st.Forget(ctx, []StoredObject{second}); err != nil {
		t.Fatal(err)
	}
	if n := st.count(t, `SELECT COUNT(*) FROM objects WHERE remote_id = 'same'`); n != 0 {
		t.Error("the object is still known")
	}

	// A received one; and marks that a restart left.
	w := StoredObject{FileID: 1, Received: true, AccountID: 1, RemoteID: "w1"}
	if remove, _ := claim(t, st, w); len(remove) != 1 {
		t.Error("a received file can't be deleted")
	}
	if err := st.KeepAllObjects(ctx); err != nil {
		t.Fatal(err)
	}
	if err := st.CheckObjects(ctx); err != nil {
		t.Error(err)
	}
	claim(t, st, w)
	if err := st.ForgetReceived(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if n := st.count(t, `SELECT COUNT(*) FROM objects WHERE remote_id = 'w1'`); n != 0 {
		t.Error("a rejected file's object is still known")
	}

	// Without its account, nothing is left of what was there.
	if err := st.DeleteAccount(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if err := st.CheckObjects(ctx); err != nil {
		t.Error(err)
	}
	if n := st.count(t, `SELECT COUNT(*) FROM objects`); n != 2 {
		t.Errorf("%d objects left, want the 2 on the other account", n)
	}
	if _, done := claim(t, st, StoredObject{FileID: 2, AccountID: 1, RemoteID: "a3"}); len(done) != 1 {
		t.Error("a file without its account can't be forgotten")
	}
}

// Whatever happens in whatever order, the bytes of every file and version that
// still exists are there, and nothing else is.
func TestObjectsHoldUnderRandomUse(t *testing.T) {
	f := newAccessFixture(t)
	ctx, s, me := context.Background(), f.st, f.alice
	acct, err := s.CreateAccount(ctx, &Account{UserID: me.UserID, Provider: "s3", DisplayName: "b", CredentialsJSON: "x", Status: "active"})
	if err != nil {
		t.Fatal(err)
	}
	seed := uint64(time.Now().UnixNano())
	r := rand.New(rand.NewPCG(seed, 0))
	defer func() {
		if t.Failed() {
			t.Logf("seed %d", seed)
		}
	}()
	there := map[string]bool{} // what the provider has
	next := 0
	// Now and then the same id as before, like v1.0.0 with OneDrive.
	remote := func() string {
		if len(there) > 0 && r.IntN(5) == 0 {
			for id := range there {
				return id
			}
		}
		next++
		id := fmt.Sprint("r", next)
		there[id] = true
		return id
	}
	pick := func(query string) (id int64) {
		_ = s.db.QueryRow(query + ` ORDER BY RANDOM() LIMIT 1`).Scan(&id)
		return id
	}
	const files = `SELECT id FROM files WHERE is_dir = 0 AND origin = 'managed' AND account_id IS NOT NULL`
	now := time.Now()
	for step := range 400 {
		now = now.Add(time.Minute)
		what := ""
		switch r.IntN(7) {
		case 0, 1:
			what = "create"
			id := remote()
			if _, err := s.CreateFile(ctx, &File{UserID: me.UserID, Name: fmt.Sprint("f", step), SizeBytes: 1, AccountID: &acct.ID, RemoteID: &id}); err != nil {
				t.Fatal(err)
			}
		case 2:
			what = "replace"
			if id := pick(files + ` AND trash_id IS NULL`); id != 0 {
				if _, err := s.ReplaceContent(ctx, me, id, FileContent{AccountID: acct.ID, RemoteID: remote(), SizeBytes: 1}, now, noneDeleting); err != nil {
					t.Fatal(err)
				}
			}
		case 3:
			what = "restore a version"
			if v := pick(`SELECT v.id FROM file_versions v JOIN files f ON f.id = v.file_id WHERE f.trash_id IS NULL`); v != 0 {
				var id int64
				_ = s.db.QueryRow(`SELECT file_id FROM file_versions WHERE id = ?`, v).Scan(&id)
				if _, err := s.RestoreVersion(ctx, me, id, v, now, noneDeleting, noneDeleting); err != nil {
					t.Fatal(err)
				}
			}
		case 4:
			what = "compress"
			id := pick(files + ` AND trash_id IS NULL AND id IN (SELECT file_id FROM representations WHERE encoding = 'identity' AND version_id IS NULL)`)
			if id == 0 {
				break
			}
			if err := s.QueueCompression(ctx, id, func(string, string, int64) string { return "" }); err != nil {
				t.Fatal(err)
			}
			c, err := s.NextToCompress(ctx, now)
			if err != nil || c == nil || c.FileID != id {
				t.Fatalf("step %d: queued %d, got %+v, %v", step, id, c, err)
			}
			next++
			small := fmt.Sprint("r", next)
			there[small] = true
			u, err := s.AddPending(ctx, acct.ID, small, 1, "", now)
			if err != nil {
				t.Fatal(err)
			}
			if r.IntN(4) == 0 { // stopped meanwhile
				if err := s.StopCompression(ctx, id); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := s.UseCompressed(ctx, c, u, "", "tag", now, noneDeleting); err != nil {
				t.Fatal(err)
			}
			unused, err := s.UnusedObjects(ctx, now, 0, 10)
			if err != nil {
				t.Fatal(err)
			}
			for _, u := range unused {
				if mine, err := s.ClaimUnused(ctx, u); err != nil || !mine {
					t.Fatalf("step %d: %+v: %v, %v", step, u, mine, err)
				}
				delete(there, u.RemoteID)
				if err := s.ForgetUnused(ctx, u); err != nil {
					t.Fatal(err)
				}
			}
		default:
			what = "delete"
			id := pick(files)
			if id == 0 {
				break
			}
			all, err := s.StoredUnder(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if r.IntN(2) == 0 && len(all) > 1 {
				all = all[:1] // only a version
			}
			for _, o := range all { // versions first
				remove, done := claim(t, s, o)
				if len(remove)+len(done) != 1 {
					t.Fatalf("step %d: refused %+v", step, o)
				}
				if len(remove) == 1 && r.IntN(4) == 0 { // the provider doesn't
					if err := s.KeepObjects(ctx, remove); err != nil {
						t.Fatal(err)
					}
					break
				}
				for _, o := range remove {
					delete(there, o.RemoteID)
				}
				if err := s.Forget(ctx, append(remove, done...)); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := s.CheckObjects(ctx); err != nil {
			t.Fatalf("step %d, %s: %v", step, what, err)
		}
		rows, err := s.db.Query(`SELECT remote_id FROM files WHERE account_id IS NOT NULL AND is_dir = 0 UNION SELECT remote_id FROM file_versions`)
		if err != nil {
			t.Fatal(err)
		}
		needed := 0
		for rows.Next() {
			var id string
			_ = rows.Scan(&id)
			if needed++; !there[id] {
				t.Errorf("step %d, %s: %s is needed, but was deleted", step, what, id)
			}
		}
		_ = rows.Close()
		if t.Failed() {
			return
		}
		if n := s.count(t, `SELECT COUNT(*) FROM objects`); n != needed || n != len(there) {
			t.Fatalf("step %d, %s: %d objects, %d needed, %d stored", step, what, n, needed, len(there))
		}
	}
}

// Two deletions of the same version overlap: one got rid of the bytes, the other
// failed after that.
func TestForgetAfterAnotherDeletionFailed(t *testing.T) {
	f := newAccessFixture(t)
	ctx, s := context.Background(), f.st
	acct, err := s.CreateAccount(ctx, &Account{UserID: f.alice.UserID, Provider: "s3", DisplayName: "b", CredentialsJSON: "x", Status: "active"})
	if err != nil {
		t.Fatal(err)
	}
	first := "r1"
	file, err := s.CreateFile(ctx, &File{UserID: f.alice.UserID, Name: "a", SizeBytes: 1, AccountID: &acct.ID, RemoteID: &first})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReplaceContent(ctx, f.alice, file.ID, FileContent{AccountID: acct.ID, RemoteID: "r2", SizeBytes: 1}, time.Now(), noneDeleting); err != nil {
		t.Fatal(err)
	}
	all, err := s.StoredUnder(ctx, file.ID)
	if err != nil || len(all) != 2 {
		t.Fatalf("%v, %v", all, err)
	}
	for _, o := range all { // the version, then the file
		one, _ := claim(t, s, o)
		two, _ := claim(t, s, o)
		if len(one) != 1 || len(two) != 1 {
			t.Fatalf("claimed %v and %v", one, two)
		}
		if err := s.KeepObjects(ctx, two); err != nil {
			t.Fatal(err)
		}
		if err := s.Forget(ctx, one); err != nil {
			t.Fatal(err)
		}
		if err := s.CheckObjects(ctx); err != nil {
			t.Error(err)
		}
	}
	if n := s.count(t, `SELECT COUNT(*) FROM objects`); n != 0 {
		t.Errorf("%d objects left", n)
	}
}
