package store

import (
	"context"
	"testing"
)

func TestStoredUnderAndDeleteEmptied(t *testing.T) {
	f := newAccessFixture(t)
	ctx := context.Background()
	acct, err := f.st.CreateAccount(ctx, &Account{UserID: f.alice.UserID, Provider: "s3", DisplayName: "b", CredentialsJSON: "x", Status: "active"})
	if err != nil {
		t.Fatal(err)
	}
	// Give everything a remote object, then see that only uploaded files count.
	if _, err := f.st.db.Exec(`UPDATE files SET account_id = ?, remote_id = 'r' || id`, acct.ID); err != nil {
		t.Fatal(err)
	}
	check := func(what string, id int64, want ...int64) {
		t.Helper()
		got, err := f.st.StoredUnder(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != len(want) {
			t.Fatalf("%s: %+v, want files %v", what, got, want)
		}
		for i := range got {
			if got[i].FileID != want[i] || got[i].AccountID != acct.ID {
				t.Errorf("%s: %+v, want files %v", what, got, want)
			}
		}
	}
	check("a tree", f.projects, f.plan, f.bobNotes)
	check("a file", f.aliceRoot, f.aliceRoot)
	check("indexed content", f.indexed)

	if done, err := f.st.DeleteEmptied(ctx, f.projects); done || err != nil {
		t.Fatalf("deleted a folder that still holds files: %v %v", done, err)
	}
	check("after the refused delete", f.projects, f.plan, f.bobNotes)
	if err := f.st.Forget(ctx, []StoredObject{{FileID: f.plan}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.db.Exec(`UPDATE files SET account_id = NULL WHERE id = ?`, f.bobNotes); err != nil {
		t.Fatal(err) // its account was disconnected
	}
	check("no account", f.projects)
	if done, err := f.st.DeleteEmptied(ctx, f.projects); !done || err != nil {
		t.Fatalf("delete the emptied folder: %v %v", done, err)
	}
	if _, err := f.st.FileByID(ctx, f.bobNotes); err != ErrNotFound {
		t.Errorf("a file in the deleted folder is still there: %v", err)
	}
	if _, err := f.st.FileByID(ctx, f.bobRoot); err != nil {
		t.Errorf("a file elsewhere: %v", err)
	}
	if done, err := f.st.DeleteEmptied(ctx, f.projects); done || err != nil {
		t.Errorf("a node that's gone: %v %v", done, err)
	}
}
