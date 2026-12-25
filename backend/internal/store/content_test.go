package store

import (
	"context"
	"fmt"
	"testing"
)

func TestPoolContent(t *testing.T) {
	f := newAccessFixture(t)
	ctx := context.Background()
	mustExec(t, f.st.db, `DELETE FROM files`)
	c, err := f.st.PoolContent(ctx)
	if err != nil || c.Files != 0 || c.Folders != 0 || c.ByAccount == nil || c.ByType == nil {
		t.Fatalf("empty pool = %+v (%v), want zeros and empty lists", c, err)
	}

	var accounts [2]int64
	for i := range accounts {
		a, err := f.st.CreateAccount(ctx, &Account{UserID: f.alice.UserID, Provider: "s3", DisplayName: fmt.Sprint(i), CredentialsJSON: "x", Status: "active"})
		if err != nil {
			t.Fatal(err)
		}
		accounts[i] = a.ID
	}
	add := func(name, mime, origin string, dir bool, size int64, account any) {
		t.Helper()
		mustExec(t, f.st.db, `INSERT INTO files (user_id, name, mime_type, origin, is_dir, size_bytes, account_id, remote_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, f.alice.UserID, name, mime, origin, dir, size, account, name)
	}
	add("folder", "", "managed", true, 7, nil) // a folder's stored size must not count
	add("found folder", "", "discovered", true, 0, accounts[0])
	add("a.jpg", "image/jpeg", "managed", false, 100, accounts[0])
	add("b.png", "image/png", "discovered", false, 50, accounts[0])
	add("c.PDF", "application/pdf", "discovered", false, 400, accounts[1])
	add("d.txt", "text/plain", "managed", false, 1, accounts[1])
	add("google doc", "application/vnd.google-apps.document", "discovered", false, 0, accounts[1])
	add("orphan.zip", "application/zip", "managed", false, 30, nil) // its account was disconnected

	if c, err = f.st.PoolContent(ctx); err != nil {
		t.Fatal(err)
	}
	var files, folders, bytes int64
	if err := f.st.db.QueryRow(`SELECT SUM(is_dir = 0), SUM(is_dir), SUM(CASE WHEN is_dir = 0 THEN size_bytes END) FROM files`).Scan(&files, &folders, &bytes); err != nil {
		t.Fatal(err)
	}
	if c.Files != files || c.Folders != folders || c.Bytes != bytes || files != 6 || bytes != 581 {
		t.Errorf("content = %d files, %d folders, %d bytes; the table has %d, %d, %d", c.Files, c.Folders, c.Bytes, files, folders, bytes)
	}
	if got := fmt.Sprint(c.ByType); got != "[{document 2 401} {image 2 150} {archive 1 30} {other 1 0}]" {
		t.Errorf("by type = %s", got)
	}
	if c.ByOrigin.Managed != (Totals{3, 131}) || c.ByOrigin.Discovered != (Totals{3, 450}) {
		t.Errorf("by origin = %+v", c.ByOrigin)
	}
	byAccount := map[int64]Totals{}
	for _, a := range c.ByAccount {
		id := int64(0)
		if a.AccountID != nil {
			id = *a.AccountID
		}
		byAccount[id] = a.Totals
	}
	if len(c.ByAccount) != 3 || byAccount[0] != (Totals{1, 30}) || byAccount[accounts[0]] != (Totals{2, 150}) || byAccount[accounts[1]] != (Totals{3, 401}) {
		t.Errorf("by account = %v (%d entries)", byAccount, len(c.ByAccount))
	}

	// Ten at most, equal sizes in a steady order, never folders or empty files.
	for i := range 9 {
		add(fmt.Sprintf("same %d", i), "", "managed", false, 50, accounts[0])
	}
	large, err := f.st.LargestFiles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, l := range large {
		names = append(names, l.Name)
	}
	if got := fmt.Sprint(names); got != "[c.PDF a.jpg b.png same 0 same 1 same 2 same 3 same 4 same 5 same 6]" {
		t.Errorf("largest = %s", got)
	}
}
