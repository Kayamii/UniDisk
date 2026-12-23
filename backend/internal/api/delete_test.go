package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/unidisk/unidisk/internal/store"
)

// stored puts n files with bytes at the provider into a folder and returns
// their remote ids.
func (e *matrixEnv) stored(parent int64, prefix string, n int) []string {
	e.t.Helper()
	accounts, err := e.store.ListAccounts(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	ids := make([]string, n)
	for i := range ids {
		name := fmt.Sprintf("%s%03d.txt", prefix, i)
		ids[i] = e.prov.AddFile("", name, []byte(name))
		if _, err := e.store.CreateFile(context.Background(), &store.File{
			UserID: e.adminID, ParentID: &parent, Name: name, SizeBytes: 1,
			AccountID: &accounts[0].ID, RemoteID: &ids[i],
		}); err != nil {
			e.t.Fatal(err)
		}
	}
	return ids
}

func (e *matrixEnv) names(actor string, parent int64) string {
	e.t.Helper()
	var names []string
	for _, f := range decode[[]fileJSON](e.t, e.as(actor, http.MethodGet, "/api/files?parent="+itoa(parent), nil, nil)) {
		names = append(names, f.Name)
	}
	return strings.Join(names, ",")
}

func TestDeletingAFolderDeletesItsFilesAtTheProvider(t *testing.T) {
	e := newMatrixEnv(t)
	top := e.folder("owner", nil, "Top")
	sub := e.folder("owner", &top, "Sub")
	want := map[string]bool{}
	for _, id := range append(e.stored(top, "a", 5), e.stored(sub, "b", 230)...) { // several batches
		want[id] = true
	}
	if rec := e.as("owner", http.MethodDelete, "/api/files/"+itoa(top), nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	got := e.prov.Deletes()
	for _, id := range got {
		if !want[id] {
			t.Errorf("deleted %s, which is not in the folder", id)
		}
		delete(want, id)
	}
	if len(want) != 0 || len(got) != 235 {
		t.Errorf("%d provider deletes, %d files left behind; want 235 and 0", len(got), len(want))
	}
	if rec := e.as("owner", http.MethodGet, "/api/files?parent="+itoa(top), nil, nil); rec.Code != http.StatusNotFound {
		t.Errorf("the folder is still there: %d", rec.Code)
	}
}

func TestFilesTheProviderKeepsStayInUniDisk(t *testing.T) {
	e := newMatrixEnv(t)
	top := e.folder("owner", nil, "Top")
	sub := e.folder("owner", &top, "Sub")
	e.stored(top, "a", 3)
	stuck := e.stored(sub, "stuck", 1)[0]
	e.stored(sub, "b", 3)
	e.prov.DeleteHook = func(id string) error {
		if id == stuck {
			return errors.New("secret provider detail")
		}
		return nil
	}
	rec := e.as("owner", http.MethodDelete, "/api/files/"+itoa(top), nil, nil)
	if body := rec.Body.String(); rec.Code != http.StatusBadGateway || !strings.Contains(body, "1 of 7 files") || strings.Contains(body, "secret") {
		t.Fatalf("partly failed delete: %d %s", rec.Code, body)
	}
	if got := e.names("owner", top) + "/" + e.names("owner", sub); got != "Sub/stuck000.txt" {
		t.Errorf("left in UniDisk: %s, want only the file that failed", got)
	}

	// A single file is kept the same way.
	for _, f := range decode[[]fileJSON](t, e.as("owner", http.MethodGet, "/api/files?parent="+itoa(sub), nil, nil)) {
		if rec := e.as("owner", http.MethodDelete, "/api/files/"+itoa(f.ID), nil, nil); rec.Code != http.StatusBadGateway {
			t.Errorf("failed file delete: %d %s", rec.Code, rec.Body)
		}
	}
	if got := e.names("owner", sub); got != "stuck000.txt" {
		t.Errorf("after the failed file delete: %q", got)
	}

	e.prov.DeleteHook = nil
	if rec := e.as("owner", http.MethodDelete, "/api/files/"+itoa(top), nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("second try: %d %s", rec.Code, rec.Body)
	}
	if d := e.prov.Deletes(); len(d) != 7 {
		t.Errorf("%d provider deletes, want each of the 7 files once: %v", len(d), d)
	}
}

func TestDeleteRetriesAndGivesUpOnAFailingAccount(t *testing.T) {
	e := newMatrixEnv(t)
	top := e.folder("owner", nil, "Top")
	e.stored(top, "a", 60)
	var calls atomic.Int64
	e.prov.DeleteHook = func(string) error { calls.Add(1); return errors.New("down") }
	rec := e.as("owner", http.MethodDelete, "/api/files/"+itoa(top), nil, nil)
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "60 of 60 files") {
		t.Fatalf("delete with the provider down: %d %s", rec.Code, rec.Body)
	}
	// 10 files may fail (plus those already being tried), 3 tries each.
	if n := calls.Load(); n < 30 || n > 39 {
		t.Errorf("%d calls to a provider that's down, want 30 to 39", n)
	}

	// One failure is retried without anybody noticing.
	calls.Store(0)
	e.prov.DeleteHook = func(string) error {
		if calls.Add(1) == 1 {
			return errors.New("too many requests")
		}
		return nil
	}
	if rec := e.as("owner", http.MethodDelete, "/api/files/"+itoa(top), nil, nil); rec.Code != http.StatusNoContent {
		t.Errorf("delete with one hiccup: %d %s", rec.Code, rec.Body)
	}
}

func TestDeleteAFolderAfterItsAccountWasDisconnected(t *testing.T) {
	e := newMatrixEnv(t)
	top := e.folder("owner", nil, "Top")
	e.stored(top, "a", 2)
	accounts, _ := e.store.ListAccounts(context.Background())
	if rec := e.as("admin", http.MethodDelete, "/api/accounts/"+itoa(accounts[0].ID), nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("disconnect: %d %s", rec.Code, rec.Body)
	}
	if rec := e.as("owner", http.MethodDelete, "/api/files/"+itoa(top), nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	if d := e.prov.Deletes(); len(d) != 0 {
		t.Errorf("deleted %v on a disconnected account", d)
	}
}

// Closing the browser halfway doesn't leave half a folder.
func TestDeleteFinishesWhenTheClientLeaves(t *testing.T) {
	e := newMatrixEnv(t)
	top := e.folder("owner", nil, "Top")
	e.stored(top, "a", 150)
	ctx, leave := context.WithCancel(context.Background())
	defer leave()
	e.prov.DeleteHook = func(string) error { leave(); return nil }
	req := httptest.NewRequest(http.MethodDelete, "/api/files/"+itoa(top), nil).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+e.tok["owner"])
	e.handler.ServeHTTP(httptest.NewRecorder(), req)
	if n := len(e.prov.Deletes()); n != 150 {
		t.Errorf("%d of 150 files deleted", n)
	}
	if _, err := e.store.FileByID(context.Background(), top); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the folder is still there: %v", err)
	}
}
