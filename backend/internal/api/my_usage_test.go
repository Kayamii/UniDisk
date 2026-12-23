package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/unidisk/unidisk/internal/store"
)

// Storage use counts what's in your own folders, whoever put it there, and
// nothing else; only pool managers see accounts and other users' figures.
func TestMyUsage(t *testing.T) {
	e := newMatrixEnv(t)
	shared := e.item["shared"]
	// editUser adds a file to the owner's folder, and keeps one of their own.
	e.upload("editUser", &shared, "bigger-added-file.png")
	e.upload("editUser", nil, "mine.zip")

	type usage struct {
		Files   int64 `json:"files"`
		Bytes   int64 `json:"bytes"`
		Types   []store.TypeUsage
		Largest []struct {
			Name   string `json:"name"`
			Folder string `json:"folder"`
		} `json:"largest"`
		SharedByMe   int64 `json:"shared_by_me"`
		SharedWithMe int64 `json:"shared_with_me"`
	}
	get := func(actor string) usage {
		t.Helper()
		return decode[usage](t, e.as(actor, http.MethodGet, "/api/me/usage", nil, nil))
	}
	size := func(names ...string) (n int64) {
		for _, name := range names {
			n += int64(len("content of " + name))
		}
		return n
	}

	o := get("owner")
	if want := size("private.txt", "inside.txt", "public.txt", "bigger-added-file.png"); o.Files != 4 || o.Bytes != want {
		t.Errorf("owner: %d files, %d bytes; want 4 and %d (including what others added)", o.Files, o.Bytes, want)
	}
	if len(o.Types) != 2 || o.Types[0].Type != "document" || o.Types[0].Files != 3 || o.Types[1].Type != "image" {
		t.Errorf("owner's types = %+v, want 3 documents then 1 image", o.Types)
	}
	if len(o.Largest) != 4 || o.Largest[0].Name != "bigger-added-file.png" || o.Largest[0].Folder != "Shared" || o.Largest[1].Folder != "" {
		t.Errorf("owner's largest = %+v", o.Largest)
	}
	if o.SharedByMe != 2 || o.SharedWithMe != 0 {
		t.Errorf("owner shares %d and has %d shared with them, want 2 and 0", o.SharedByMe, o.SharedWithMe)
	}
	if u := get("editUser"); u.Files != 1 || u.Bytes != size("mine.zip") || u.Types[0].Type != "archive" || u.SharedByMe != 0 || u.SharedWithMe != 2 {
		t.Errorf("editUser = %+v, want only mine.zip, and two items shared with them", u)
	}
	// The counts match the lists they describe.
	for _, actor := range actors {
		u := get(actor)
		for list, n := range map[string]int64{"by": u.SharedByMe, "with": u.SharedWithMe} {
			if got := len(decode[[]any](t, e.as(actor, http.MethodGet, "/api/files/shared-"+list+"-me", nil, nil))); int64(got) != n {
				t.Errorf("%s shared-%s-me: usage says %d, the list has %d", actor, list, n, got)
			}
		}
	}
	// files.all doesn't make everyone's files the admin's.
	if a := get("admin"); a.Files != 0 || a.Bytes != 0 || a.Types == nil || a.Largest == nil {
		t.Errorf("admin = %+v, want nothing, as empty lists", a)
	}
	if body := e.as("stranger", http.MethodGet, "/api/me/usage", nil, nil).Body.String(); strings.Contains(body, "account") || strings.Contains(body, "fake") {
		t.Errorf("usage tells about accounts: %s", body)
	}
}

func TestPoolIsForItsManagers(t *testing.T) {
	e := newMatrixEnv(t)
	role, err := e.store.CreateRole(context.Background(), "Storage", []store.Privilege{store.PrivFilesView, store.PrivProvidersManage})
	if err != nil {
		t.Fatal(err)
	}
	u, err := e.store.CreateUser(context.Background(), "storage@test.local", "x", role.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	e.tok["storage"], _ = e.tokens.Issue(u.ID)

	for _, actor := range append([]string{"storage"}, actors...) {
		manages := actor == "admin" || actor == "storage"
		want := http.StatusForbidden
		if manages {
			want = http.StatusOK
		}
		for _, target := range []string{"/api/stats", "/api/stats/users"} {
			if rec := e.as(actor, http.MethodGet, target, nil, nil); rec.Code != want {
				t.Errorf("%s %s: %d, want %d", actor, target, rec.Code, want)
			}
		}
		accounts := decode[[]map[string]json.RawMessage](t, e.as(actor, http.MethodGet, "/api/accounts", nil, nil))
		if len(accounts) != 1 {
			t.Fatalf("%s sees %d accounts", actor, len(accounts))
		}
		if manages != (accounts[0]["quota_bytes"] != nil) || (!manages && len(accounts[0]) != 2) {
			t.Errorf("%s sees account fields %v", actor, accounts[0])
		}
	}

	totals := map[string]store.UserTotal{}
	list := decode[[]store.UserTotal](t, e.as("admin", http.MethodGet, "/api/stats/users", nil, nil))
	for _, u := range list {
		totals[strings.TrimSuffix(u.Email, "@test.local")] = u
	}
	if list[0].Email != "owner@test.local" || totals["owner"].Files != 3 || totals["stranger"].Files != 0 {
		t.Errorf("usage by user = %+v, want the owner first with 3 files, and users without files too", list)
	}
}
