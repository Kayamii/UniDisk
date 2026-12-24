package api

import (
	"bytes"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"
)

type personalJSON struct {
	Name     string    `json:"name"`
	Access   string    `json:"access"`
	Favorite bool      `json:"favorite"`
	Used     string    `json:"used"`
	UsedAt   time.Time `json:"used_at"`
	Path     []struct {
		Name string `json:"name"`
	} `json:"path"`
}

func (e *matrixEnv) personal(actor, target string) []personalJSON {
	e.t.Helper()
	rec := e.as(actor, http.MethodGet, target, nil, nil)
	if rec.Code != http.StatusOK {
		e.t.Fatalf("%s %s: %d %s", actor, target, rec.Code, rec.Body)
	}
	if !bytes.HasPrefix(rec.Body.Bytes(), []byte("[")) {
		e.t.Fatalf("%s: not a list: %s", target, rec.Body)
	}
	return decode[[]personalJSON](e.t, rec)
}

// recent lists "folder/name:used" of the user's recent files.
func (e *matrixEnv) recent(actor string) string {
	e.t.Helper()
	var out []string
	for _, f := range e.personal(actor, "/api/files/recent") {
		name := f.Name
		for i := len(f.Path) - 1; i >= 0; i-- {
			name = f.Path[i].Name + "/" + name
		}
		if since := time.Since(f.UsedAt); since < 0 || since > time.Minute {
			e.t.Errorf("%s used %v ago", f.Name, since)
		}
		out = append(out, name+":"+f.Used)
	}
	return strings.Join(out, " ")
}

func TestRecentRecordsWhatThePersonDid(t *testing.T) {
	e := newMatrixEnv(t)
	get := func(actor, item, params string, want int) {
		t.Helper()
		if rec := e.as(actor, http.MethodGet, "/api/files/"+itoa(e.item[item])+"/download"+params, nil, nil); rec.Code != want {
			t.Fatalf("%s gets %s: %d", actor, item, rec.Code)
		}
	}
	if got := e.recent("owner"); got != "public.txt:uploaded Shared/inside.txt:uploaded private.txt:uploaded" {
		t.Errorf("after uploading: %q", got)
	}
	get("viewUser", "inside", "?inline=1", http.StatusOK)
	get("viewUser", "public", "", http.StatusOK)
	get("viewUser", "private", "", http.StatusNotFound) // refused: not recorded
	if got := e.recent("viewUser"); got != "public.txt:downloaded Shared/inside.txt:opened" {
		t.Errorf("viewUser's: %q", got)
	}
	if got := e.recent("stranger"); got != "" {
		t.Errorf("someone else's activity: %q", got)
	}
	// The admin sees every file, but not who opened it; and what their API key
	// does isn't listed.
	get("adminKey", "public", "", http.StatusOK)
	e.upload("adminKey", nil, "by-key.txt")
	if rec := e.as("admin", http.MethodHead, "/api/files/"+itoa(e.item["public"])+"/download", nil, nil); rec.Code != http.StatusOK {
		t.Errorf("HEAD: %d", rec.Code)
	}
	if got := e.recent("admin"); got != "" {
		t.Errorf("admin's: %q", got)
	}
	if got := e.personal("owner", "/api/files/recent?limit=1"); len(got) != 1 {
		t.Errorf("limit=1: %d", len(got))
	}
	for _, limit := range []string{"0", "201", "x"} {
		if rec := e.as("owner", http.MethodGet, "/api/files/recent?limit="+limit, nil, nil); rec.Code != http.StatusBadRequest {
			t.Errorf("limit=%s: %d", limit, rec.Code)
		}
	}
}

func TestFavoritesAPI(t *testing.T) {
	e := newMatrixEnv(t)
	set := func(method, actor, item string) {
		t.Helper()
		if rec := e.as(actor, method, "/api/files/"+itoa(e.item[item])+"/favorite", nil, nil); rec.Code != http.StatusNoContent {
			t.Fatalf("%s %s %s: %d %s", actor, method, item, rec.Code, rec.Body)
		}
	}
	names := func(actor, params string) string {
		t.Helper()
		var out []string
		for _, f := range e.personal(actor, "/api/files/favorites"+params) {
			if !f.Favorite {
				t.Errorf("%s isn't marked as a favorite", f.Name)
			}
			out = append(out, f.Name)
		}
		return strings.Join(out, " ")
	}
	set(http.MethodPut, "viewUser", "inside")
	set(http.MethodPut, "viewUser", "public")
	set(http.MethodPut, "viewUser", "shared")
	set(http.MethodPut, "viewerEdit", "public") // only needs files.view
	if got := names("viewUser", ""); got != "Shared inside.txt public.txt" {
		t.Errorf("viewUser's: %q", got)
	}
	if got := names("viewUser", "?type=file&order=desc"); got != "public.txt inside.txt" {
		t.Errorf("files, Z to A: %q", got)
	}
	if rec := e.as("viewUser", http.MethodGet, "/api/files/favorites?sort=x", nil, nil); rec.Code != http.StatusBadRequest {
		t.Errorf("sort=x: %d", rec.Code)
	}

	// Every listing marks them, for that user alone.
	marked := func(actor, target string) string {
		var out []string
		for _, f := range e.personal(actor, target) {
			if f.Favorite {
				out = append(out, f.Name)
			}
		}
		sort.Strings(out)
		return strings.Join(out, " ")
	}
	in := "/api/files?parent=" + itoa(e.item["shared"])
	for _, c := range []struct{ actor, target, want string }{
		{"viewUser", in, "inside.txt"},
		{"viewUser", "/api/files/search?q=.txt&type=any&sort=name", "inside.txt public.txt"},
		{"viewUser", "/api/files/shared-with-me", "Shared public.txt"},
		{"owner", in, ""},
		{"owner", "/api/files", ""},
		{"owner", "/api/files/shared-by-me", ""},
	} {
		if got := marked(c.actor, c.target); got != c.want {
			t.Errorf("%s %s marks %q, want %q", c.actor, c.target, got, c.want)
		}
	}

	set(http.MethodDelete, "viewUser", "public")
	set(http.MethodDelete, "viewUser", "private") // says nothing about an item they can't see
	if got := names("viewUser", "?type=file"); got != "inside.txt" {
		t.Errorf("after removing one: %q", got)
	}

	// Personal lists are for sessions, not API keys.
	for _, c := range [][2]string{
		{http.MethodGet, "/api/files/favorites"},
		{http.MethodGet, "/api/files/recent"},
		{http.MethodDelete, "/api/files/" + itoa(e.item["public"]) + "/favorite"},
	} {
		if rec := e.as("adminKey", c[0], c[1], nil, nil); rec.Code != http.StatusForbidden {
			t.Errorf("API key %s %s: %d", c[0], c[1], rec.Code)
		}
	}
}
