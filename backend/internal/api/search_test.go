package api

import (
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type resultJSON struct {
	Name   string `json:"name"`
	IsDir  bool   `json:"is_dir"`
	Access string `json:"access"`
	Path   []struct {
		Name   string `json:"name"`
		Access string `json:"access"`
	} `json:"path"`
}

func (e *matrixEnv) search(actor, query string) (names, next string) {
	e.t.Helper()
	rec := e.as(actor, http.MethodGet, "/api/files/search?"+query, nil, nil)
	if rec.Code != http.StatusOK {
		e.t.Fatalf("%s search %s: %d %s", actor, query, rec.Code, rec.Body)
	}
	var out []string
	for _, f := range decode[[]resultJSON](e.t, rec) {
		where := ""
		for _, p := range f.Path {
			where += p.Name + "/"
		}
		out = append(out, where+f.Name)
	}
	return strings.Join(out, " "), rec.Header().Get(nextCursorHeader)
}

func TestSearchAPI(t *testing.T) {
	e := newMatrixEnv(t)
	for _, c := range []struct{ actor, query, want string }{
		{"owner", "", ""},
		{"owner", "sort=name&limit=5", ""}, // nothing asked
		{"owner", "q=shared", ""},          // only files unless asked
		{"owner", "q=shared&type=any", "Shared"},
		{"owner", "type=folder", "Shared"},
		{"owner", "q=i&sort=name", "Shared/inside.txt private.txt public.txt"},
		{"owner", "q=i&sort=name&order=desc", "public.txt private.txt Shared/inside.txt"},
		{"viewUser", "q=i&sort=name", "Shared/inside.txt public.txt"},
		{"stranger", "q=i&sort=name", "public.txt"},
		{"admin", "q=found", "fake/found.txt"},
		{"admin", "q=i&min_size=100", ""},
		{"admin", "q=i&modified_before=2020-01-01T00:00:00Z", ""},
	} {
		if got, _ := e.search(c.actor, c.query); got != c.want {
			t.Errorf("%s ?%s: %q, want %q", c.actor, c.query, got, c.want)
		}
	}
	for _, bad := range []string{
		"type=x", "q=a&sort=x", "q=a&order=x", "account_id=x", "min_size=-1", "max_size=x", "modified_after=yesterday",
		"q=a&limit=0", "q=a&limit=201", "q=a&cursor=x", "q=" + strings.Repeat("a", 201),
	} {
		if rec := e.do(http.MethodGet, "/api/files/search?"+bad, nil, nil); rec.Code != http.StatusBadRequest {
			t.Errorf("?%s: %d, want 400", bad, rec.Code)
		}
	}
}

func TestSearchCursor(t *testing.T) {
	e := newMatrixEnv(t)
	first, next := e.search("owner", "q=i&sort=name&limit=2")
	if first != "Shared/inside.txt private.txt" || next == "" {
		t.Fatalf("first page %q, cursor %q", first, next)
	}
	// It can be at an item the caller can't see: they can't read it.
	if raw, _ := base64.RawURLEncoding.DecodeString(next); strings.Contains(string(raw), "private") {
		t.Errorf("the cursor shows a name: %s", raw)
	}
	rest, end := e.search("owner", "q=i&sort=name&limit=2&cursor="+url.QueryEscape(next))
	if rest != "public.txt" || end != "" {
		t.Errorf("second page %q, cursor %q", rest, end)
	}
	if rec := e.as("owner", http.MethodGet, "/api/files/search?q=i&sort=size&cursor="+next, nil, nil); rec.Code != http.StatusBadRequest {
		t.Errorf("cursor of another order: %d, want 400", rec.Code)
	}
}
