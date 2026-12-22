package store

import (
	"context"
	"fmt"
	"testing"
)

// Upgraded instances share every top-level item with everyone, so a user's
// own items carry everyone-entries that match them. Those (and anything
// else that isn't top-most) must not crowd real shares out of the list.
func TestSharedWithMeIsNotCrowdedOutByOwnItems(t *testing.T) {
	f := newAccessFixture(t)
	ctx := context.Background()
	// Carol shared something with Bob, then Bob created 2100 top-level items
	// shared with everyone.
	carolFile, err := f.st.CreateFile(ctx, &File{UserID: f.carol.UserID, Name: "for-bob.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.Share(ctx, carolFile.ID, PrincipalUser, f.bob.UserID, PermissionView, f.carol.UserID); err != nil {
		t.Fatal(err)
	}
	tx, err := f.st.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2100; i++ {
		res, err := tx.Exec(`INSERT INTO files (user_id, name) VALUES (?, ?)`, f.bob.UserID, fmt.Sprintf("bob-%04d.txt", i))
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		if _, err := tx.Exec(`INSERT INTO file_access (file_id, principal_kind, principal_id, permission) VALUES (?, 'everyone', 0, 'view')`, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	items, err := f.st.SharedWithMe(ctx, f.bob, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, it := range items {
		if it.Name == "for-bob.txt" {
			found = true
		}
		if it.UserID == f.bob.UserID {
			t.Fatalf("Bob's own item %q is listed as shared with him", it.Name)
		}
	}
	if !found {
		t.Fatalf("the real share is missing among %d items", len(items))
	}
	// Bob's 2100 shared items, in pages.
	seen := 0
	for off := 0; ; off += 1000 {
		page, err := f.st.SharedByMe(ctx, f.bob, 1000, off)
		if err != nil {
			t.Fatal(err)
		}
		seen += len(page)
		if len(page) < 1000 {
			break
		}
	}
	if seen != 2100 {
		t.Fatalf("shared by Bob: %d items over all pages, want 2100", seen)
	}
}
