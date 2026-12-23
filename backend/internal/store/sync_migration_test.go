package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

// The scans table is rebuilt: scans, their queue and the id counter survive.
func TestMigrateScheduledScans(t *testing.T) {
	path := filepath.Join(t.TempDir(), "unidisk.db")
	all := migrations
	migrations = all[:4] // v1.3.x
	st, err := Open(path)
	migrations = all
	if err != nil {
		t.Skipf("sqlite unavailable: %v", err) // CI requires sqlite; see the api tests
	}
	for _, q := range []string{
		`INSERT INTO roles (id, name) VALUES (1, 'r')`,
		`INSERT INTO users (id, email, password_hash, role_id) VALUES (1, 'a@x', 'h', 1)`,
		`INSERT INTO accounts (id, user_id, provider, display_name, credentials_json) VALUES (1, 1, 's3', 'b', 'x')`,
		`INSERT INTO scans (id, account_id, requested_by, status, items_seen, folders_done, folders_total, finished_at)
		 VALUES (3, 1, 1, 'completed', 7, 2, 2, '2026-12-01 10:00:00')`,
		`INSERT INTO scans (id, account_id, status, current_folder, page_token, items_seen) VALUES (4, 1, 'running', 'dir', 'tok', 5)`,
		`INSERT INTO scan_queue (scan_id, remote_id, done) VALUES (4, '', 1), (4, 'dir', 0)`,
		`UPDATE sqlite_sequence SET seq = 9 WHERE name = 'scans'`, // later scans went with their account
	} {
		mustExec(t, st.db, q)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	st, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	old, err := st.ScanByID(ctx, 3)
	if err != nil || old.Status != ScanCompleted || old.ItemsSeen != 7 || old.ItemsAdded != 0 || old.RequestedBy == nil || old.FinishedAt == nil {
		t.Errorf("finished scan after the migration: %+v, %v", old, err)
	}
	folder, token, ok, err := st.NextScanFolder(ctx, 4)
	if err != nil || !ok || folder != "dir" || token != "tok" {
		t.Errorf("the interrupted scan continues at %q %q %v, %v", folder, token, ok, err)
	}
	if a, err := st.AccountByID(ctx, 1); err != nil || a.SyncIntervalMinutes != nil {
		t.Errorf("account after the migration: %+v, %v", a, err)
	}
	if err := st.CancelScan(ctx, 4, 1); err != nil {
		t.Fatal(err)
	}
	var queued int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM scan_queue`).Scan(&queued); err != nil || queued != 0 {
		t.Errorf("%d queued folders after cancelling, %v", queued, err)
	}
	if sc, err := st.CreateScan(ctx, 1, nil); err != nil || sc.ID != 10 {
		t.Errorf("next scan: %+v, %v; want id 10, never used before", sc, err)
	}
	// The rebuilt table keeps its constraints: one active scan per account, and
	// scans and their queue go with the account.
	if _, err := st.CreateScan(ctx, 1, nil); !errors.Is(err, ErrScanActive) {
		t.Errorf("second active scan: %v, want ErrScanActive", err)
	}
	if err := st.DeleteAccount(ctx, 1); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := st.db.QueryRow(`SELECT (SELECT COUNT(*) FROM scans) + (SELECT COUNT(*) FROM scan_queue)`).Scan(&left); err != nil || left != 0 {
		t.Errorf("%d scans and queued folders left after deleting the account, %v", left, err)
	}
}
