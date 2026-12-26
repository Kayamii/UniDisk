package store

import (
	"context"
	"testing"
	"time"
)

// Deleting a user closes their requests and hands on what waits; old history
// goes after a while, but nothing that waits.
func TestUploadRequestsOutliveTheirMaker(t *testing.T) {
	f := newAccessFixture(t)
	ctx, s, a, b := context.Background(), f.st, f.alice.UserID, f.bob.UserID
	acct, err := s.CreateAccount(ctx, &Account{UserID: a, Provider: "fake", DisplayName: "x", CredentialsJSON: "", Status: "active", Priority: 100})
	if err != nil {
		t.Fatal(err)
	}
	q, err := s.CreateUploadRequest(ctx, &UploadRequest{Token: "t", CreatedBy: b, FolderID: &f.plans, Title: "x", MaxFiles: 5, MaxFileBytes: 10, AllowedExt: []string{"pdf", "txt"}})
	if err != nil || len(q.AllowedExt) != 2 || !q.Allows("A.PDF") || q.Allows("pdf") {
		t.Fatalf("%+v %v", q, err)
	}
	for _, r := range []*ReceivedFile{{Name: "waits", Waiting: true, RemoteID: "1"}, {Name: "added", RemoteID: "2"}} {
		r.RequestID, r.AccountID, r.SizeBytes = q.ID, acct.ID, 7
		if err := s.NoteReceived(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	// What waits takes up space; what was added counts as a file instead.
	if used, err := s.FileBytesByAccount(ctx, []int64{acct.ID}); err != nil || used[acct.ID] != 7 {
		t.Errorf("used: %v %v", used, err)
	}
	if err := s.DeleteUser(ctx, b, a); err != nil {
		t.Fatal(err)
	}
	q, err = s.UploadRequestByID(ctx, q.ID)
	if err != nil || q.CreatedBy != a || q.RevokedAt == nil || q.Waiting != 1 {
		t.Fatalf("after its maker was deleted: %+v %v", q, err)
	}
	if _, err := s.UploadRequestByToken(ctx, "t"); err != ErrNotFound {
		t.Errorf("still open: %v", err)
	}
	later := time.Now().Add(LinkHistory + time.Hour)
	if err := s.ForgetUploadRequests(ctx, later); err != nil {
		t.Fatal(err)
	}
	files, err := s.ReceivedFiles(ctx, q.ID, 10)
	if err != nil || len(files) != 1 || files[0].Name != "waits" {
		t.Fatalf("history: %+v %v", files, err)
	}
	if err := s.ForgetReceived(ctx, files[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := s.ForgetUploadRequests(ctx, later); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UploadRequestByID(ctx, q.ID); err != ErrNotFound {
		t.Errorf("an old closed request stays: %v", err)
	}
}
