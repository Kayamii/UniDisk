package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/unidisk/unidisk/internal/store"
)

type statsJSON struct {
	Accounts []accountSummary `json:"accounts"`
	Content  struct {
		store.Content
		Largest []struct {
			Name   string `json:"name"`
			Folder string `json:"folder"`
		} `json:"largest"`
	} `json:"content"`
}

func TestStatsContent(t *testing.T) {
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

	// Whoever manages accounts but not files gets the totals and no names,
	// whoever's request the cache was filled by.
	for _, actor := range []string{"storage", "admin", "storage"} {
		rec := e.as(actor, http.MethodGet, "/api/stats", nil, nil)
		body := rec.Body.String()
		s := decode[statsJSON](t, rec)
		c := s.Content
		if c.Files != 4 || c.Folders != 2 || c.ByOrigin.Managed.Files != 3 || c.ByOrigin.Discovered.Files != 1 {
			t.Errorf("%s: content = %+v, want 3 uploads, 1 indexed file, and 2 folders (one is the account's)", actor, c)
		}
		if len(c.ByAccount) != 1 || *c.ByAccount[0].AccountID != s.Accounts[0].ID || c.ByAccount[0].Files != 4 {
			t.Errorf("%s: by account = %+v", actor, c.ByAccount)
		}
		if actor == "admin" {
			if len(c.Largest) != 4 || c.Largest[0].Name != "private.txt" || c.Largest[1].Folder != "Shared" {
				t.Errorf("admin's largest = %+v", c.Largest)
			}
		} else if strings.Contains(body, "largest") || strings.Contains(body, ".txt") {
			t.Errorf("storage manager sees file names: %s", body)
		}
	}

	// A deleted file leaves the list at once.
	if rec := e.as("admin", http.MethodDelete, "/api/files/"+itoa(e.item["private"]), nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	s := decode[statsJSON](t, e.as("admin", http.MethodGet, "/api/stats", nil, nil))
	if len(s.Content.Largest) != 3 {
		t.Errorf("after a delete: %d largest, want 3", len(s.Content.Largest))
	}

	// Disconnecting an account shows at once.
	if rec := e.as("admin", http.MethodDelete, "/api/accounts/"+itoa(s.Accounts[0].ID), nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("disconnect: %d %s", rec.Code, rec.Body)
	}
	c := decode[statsJSON](t, e.as("admin", http.MethodGet, "/api/stats", nil, nil)).Content
	if c.Files != 2 || c.ByOrigin.Discovered.Files != 0 || len(c.ByAccount) != 1 || c.ByAccount[0].AccountID != nil {
		t.Errorf("after disconnecting: %+v, want the two uploads left, on no account", c)
	}
}

func TestStatsContentOfAnEmptyPool(t *testing.T) {
	e := newTestEnv(t)
	s := decode[struct {
		Content map[string]json.RawMessage `json:"content"`
	}](t, e.do(http.MethodGet, "/api/stats", nil, nil))
	for _, list := range []string{"by_account", "by_type", "largest"} {
		if string(s.Content[list]) != "[]" {
			t.Errorf("%s = %s, want []", list, s.Content[list])
		}
	}
}

func TestContentCache(t *testing.T) {
	e := newTestEnv(t)
	var c contentCache
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	files := func() int64 {
		t.Helper()
		got, err := c.get(gone, e.store) // the client leaving doesn't stop it
		if err != nil {
			t.Fatal(err)
		}
		return got.Files
	}
	add := func(name string) {
		t.Helper()
		if _, err := e.store.CreateFile(context.Background(), &store.File{UserID: e.adminID, Name: name}); err != nil {
			t.Fatal(err)
		}
	}
	if n := files(); n != 0 {
		t.Fatalf("%d files, want none", n)
	}
	if c.until.After(time.Now().Add(contentMaxAge)) {
		t.Errorf("kept until %v, want a minute at most", c.until)
	}
	c.until = time.Now().Add(time.Hour)
	add("one")
	if n := files(); n != 0 {
		t.Errorf("%d files meanwhile, want the kept 0", n)
	}
	c.until = time.Now()
	if n := files(); n != 1 {
		t.Errorf("%d files later, want 1", n)
	}
	add("two")
	c.clear()
	if n := files(); n != 2 {
		t.Errorf("%d files once cleared, want 2", n)
	}

	// Many at once, some of them clearing it.
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			if i%5 == 0 {
				c.clear()
			}
			if got, err := c.get(context.Background(), e.store); err != nil || got.Files != 2 {
				t.Errorf("concurrent get = %+v (%v), want 2 files", got, err)
			}
		})
	}
	wg.Wait()
}
