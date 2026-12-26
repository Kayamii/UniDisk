package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/unidisk/unidisk/internal/store"
)

func TestRequestedRange(t *testing.T) {
	const etag = `"abc"`
	whole := byteRange{length: 100}
	for _, c := range []struct {
		header, ifRange, etag string
		want                  byteRange
		err                   bool
	}{
		{"", "", etag, whole, false},
		{"bytes=0-9", "", etag, byteRange{0, 10, true}, false},
		{"bytes=90-", "", etag, byteRange{90, 10, true}, false},
		{"bytes=0-", "", etag, byteRange{0, 100, true}, false},
		{"bytes=-5", "", etag, byteRange{95, 5, true}, false},
		{"bytes=-500", "", etag, byteRange{0, 100, true}, false},
		{"bytes=90-500", "", etag, byteRange{90, 10, true}, false},
		{"bytes=99-99", "", etag, byteRange{99, 1, true}, false},
		{"bytes=100-", "", etag, whole, true},
		{"bytes=-0", "", etag, whole, true},
		{"bytes=99999999999999999999-", "", etag, whole, true},
		{"bytes=5-99999999999999999999", "", etag, byteRange{5, 95, true}, false},
		// Not understood: everything.
		{"bytes=9-5", "", etag, whole, false},
		{"bytes=--5", "", etag, whole, false},
		{"bytes=+1-5", "", etag, whole, false},
		{"bytes=-", "", etag, whole, false},
		{"bytes=5", "", etag, whole, false},
		{"bytes=a-b", "", etag, whole, false},
		{"bytes=0-1,5-6", "", etag, whole, false},
		{"items=0-1", "", etag, whole, false},
		// Only while the content is certainly the same.
		{"bytes=0-9", etag, etag, byteRange{0, 10, true}, false},
		{"bytes=0-9", `"other"`, etag, whole, false},
		{"bytes=0-9", "Sat, 26 Dec 2026 00:00:00 GMT", etag, whole, false},
		{"bytes=0-9", `W/"abc"`, `W/"abc"`, whole, false},
	} {
		h := http.Header{}
		h.Set("Range", c.header)
		h.Set("If-Range", c.ifRange)
		got, err := requestedRange(h, 100, c.etag)
		if (err != nil) != c.err || got != c.want {
			t.Errorf("Range %q, If-Range %q: %+v, %v; want %+v, error %v", c.header, c.ifRange, got, err, c.want, c.err)
		}
	}
	h := http.Header{"Range": {"bytes=0-"}}
	if got, err := requestedRange(h, 0, etag); err != nil || got.partial {
		t.Errorf("of an empty file: %+v, %v; want everything", got, err)
	}
}

func TestDownloadParts(t *testing.T) {
	e := newMatrixEnv(t)
	get := func(actor, path string, h map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		return e.as(actor, http.MethodGet, path, nil, h)
	}
	path := "/api/files/" + itoa(e.item["inside"]) + "/download" // "content of inside.txt"
	full := get("owner", path, nil)
	etag := full.Header().Get("ETag")
	if full.Code != 200 || full.Header().Get("Accept-Ranges") != "bytes" || full.Header().Get("Content-Length") != "21" || !strings.HasPrefix(etag, `"`) {
		t.Fatalf("whole: %d %v", full.Code, full.Header())
	}
	part := get("owner", path, map[string]string{"Range": "bytes=8-9", "If-Range": etag})
	if part.Code != 206 || part.Body.String() != "of" || part.Header().Get("Content-Range") != "bytes 8-9/21" || part.Header().Get("Content-Length") != "2" {
		t.Errorf("part: %d %q %v", part.Code, part.Body, part.Header())
	}
	if r := get("owner", path, map[string]string{"Range": "bytes=21-"}); r.Code != 416 || r.Header().Get("Content-Range") != "bytes */21" {
		t.Errorf("past the end: %d %v", r.Code, r.Header())
	}
	if r := get("stranger", path, map[string]string{"Range": "bytes=0-1"}); r.Code != 404 {
		t.Errorf("a stranger asking for a part: %d, want 404", r.Code)
	}
	calls := len(e.prov.Ranges())
	if r := e.as("owner", http.MethodHead, path, nil, map[string]string{"Range": "bytes=0-1"}); r.Code != 200 || r.Header().Get("Content-Length") != "21" || len(e.prov.Ranges()) != calls {
		t.Errorf("HEAD: %d %v, provider asked %d times", r.Code, r.Header(), len(e.prov.Ranges())-calls)
	}

	// New content has another tag, so a download isn't resumed with it.
	if r := e.as("owner", http.MethodPut, "/api/files/"+itoa(e.item["inside"])+"/content", []byte("CONTENT OF INSIDE.TXT"), nil); r.Code != 200 {
		t.Fatalf("replace: %d %s", r.Code, r.Body)
	}
	if r := get("owner", path, map[string]string{"Range": "bytes=8-9", "If-Range": etag}); r.Code != 200 || r.Body.String() != "CONTENT OF INSIDE.TXT" {
		t.Errorf("resuming after a replacement: %d %q, want everything", r.Code, r.Body)
	}

	// Indexed files may change unnoticed: parts yes, resuming no.
	found := "/api/files/" + itoa(e.item["found"]) + "/download"
	weak := get("admin", found, nil).Header().Get("ETag")
	if !strings.HasPrefix(weak, `W/"`) || !strings.HasSuffix(weak, `"`) {
		t.Errorf("ETag of an indexed file = %s, want a weak one", weak)
	}
	if r := get("admin", found, map[string]string{"Range": "bytes=0-1"}); r.Code != 206 {
		t.Errorf("part of an indexed file: %d", r.Code)
	}
	if r := get("admin", found, map[string]string{"Range": "bytes=0-1", "If-Range": weak}); r.Code != 200 {
		t.Errorf("resuming an indexed file: %d, want 200", r.Code)
	}
}

// A file changed at its provider: no part of it is passed off as the old content.
func TestPartOfAChangedFile(t *testing.T) {
	e := newMatrixEnv(t)
	for _, id := range e.prov.Uploads() {
		e.prov.Edit(id, []byte("something else, and much longer than before"))
	}
	r := e.as("owner", http.MethodGet, "/api/files/"+itoa(e.item["inside"])+"/download", nil, map[string]string{"Range": "bytes=8-9"})
	if r.Code != http.StatusConflict {
		t.Errorf("part: %d %q, want 409", r.Code, r.Body)
	}
}

func TestPublicLinkParts(t *testing.T) {
	e := newMatrixEnv(t)
	body, _ := json.Marshal(map[string]any{"file_id": e.item["inside"]})
	link := decode[presignedResponse](t, e.as("owner", http.MethodPost, "/api/presigned", body, nil))
	ask := func(method, r string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/s/"+link.Token, nil)
		if r != "" {
			req.Header.Set("Range", r)
		}
		rec := httptest.NewRecorder()
		e.handler.ServeHTTP(rec, req)
		return rec
	}
	if r := ask("GET", ""); r.Code != 200 {
		t.Fatalf("whole: %d", r.Code)
	}
	if r := ask("GET", "bytes=8-9"); r.Code != 206 || r.Body.String() != "of" {
		t.Errorf("part: %d %q", r.Code, r.Body)
	}
	ask("HEAD", "")
	ask("GET", "bytes=0-3")
	ls, err := e.store.ListPresignedForFile(context.Background(), e.item["inside"])
	if err != nil || len(ls) != 1 || ls[0].Downloads != 2 {
		t.Errorf("downloads = %+v (%v), want 2: the two that started at the beginning", ls, err)
	}
}

func TestStream(t *testing.T) {
	e := newMatrixEnv(t)
	rec := e.as("owner", http.MethodPost, "/api/files/upload?parent="+itoa(e.item["shared"]), []byte("0123456789"),
		map[string]string{"X-Filename": "film.mp4", "Content-Type": "video/mp4"})
	film := decode[store.File](t, rec).ID
	start := func(actor string, id int64) *httptest.ResponseRecorder {
		return e.as(actor, http.MethodPost, "/api/files/"+itoa(id)+"/stream", nil, nil)
	}
	play := func(url string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, url, nil)
		req.Header.Set("Range", "bytes=2-4")
		rec := httptest.NewRecorder()
		e.handler.ServeHTTP(rec, req)
		return rec
	}
	type address struct{ URL string }
	a := decode[address](t, start("viewUser", film)).URL
	r := play(a)
	if r.Code != 206 || r.Body.String() != "234" || !strings.HasPrefix(r.Header().Get("Content-Disposition"), "inline") {
		t.Fatalf("play: %d %q %v", r.Code, r.Body, r.Header())
	}
	if c := start("stranger", film).Code; c != 404 {
		t.Errorf("a stranger: %d, want 404", c)
	}
	if c := start("owner", e.item["inside"]).Code; c != 400 {
		t.Errorf("a text file: %d, want 400", c)
	}

	// The address isn't a way in anywhere else, and no other token plays.
	token := strings.TrimPrefix(a, "/api/stream/")
	e.tok["player"] = token
	if c := e.as("player", http.MethodGet, "/api/files", nil, nil).Code; c != 401 {
		t.Errorf("signing in with it: %d, want 401", c)
	}
	if c := start("adminKey", e.item["public"]).Code; c != 403 {
		t.Errorf("an API key: %d, want 403", c)
	}
	state, _ := e.tokens.IssueState(e.adminID, 0)
	for _, bad := range []string{e.tok["viewUser"], state, token + "x", "x"} {
		if c := play("/api/stream/" + bad).Code; c != 404 {
			t.Errorf("playing with another token: %d, want 404", c)
		}
	}

	// It stops working with the share.
	if r := e.as("owner", http.MethodPut, "/api/files/"+itoa(e.item["shared"])+"/access", []byte(`{"entries":[]}`), nil); r.Code/100 != 2 {
		t.Fatalf("end the share: %d %s", r.Code, r.Body)
	}
	if c := play(a).Code; c != 404 {
		t.Errorf("after the share ended: %d, want 404", c)
	}
}
