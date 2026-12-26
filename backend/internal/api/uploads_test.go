package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

type uploadJSON struct {
	ID        string    `json:"id"`
	ChunkSize int64     `json:"chunk_size"`
	Offset    int64     `json:"offset"`
	Status    string    `json:"status"`
	Error     string    `json:"error"`
	File      *fileJSON `json:"file"`
	Replaced  bool      `json:"replaced"`
	Sending   bool      `json:"sending"`
}

func (e *matrixEnv) start(actor string, body map[string]any) (uploadJSON, int) {
	e.t.Helper()
	raw, _ := json.Marshal(body)
	rec := e.as(actor, http.MethodPost, "/api/uploads", raw, nil)
	if strings.Contains(rec.Body.String(), "session-") || strings.Contains(rec.Body.String(), "state") {
		e.t.Errorf("the provider's state is told: %s", rec.Body)
	}
	return decode[uploadJSON](e.t, rec), rec.Code
}

func (e *matrixEnv) chunk(actor, id, contentRange, body, sum string) (uploadJSON, int) {
	e.t.Helper()
	h := map[string]string{"Content-Range": contentRange}
	if sum != "" {
		h["Upload-Checksum"] = sum
	}
	rec := e.as(actor, http.MethodPut, "/api/uploads/"+id, []byte(body), h)
	return decode[uploadJSON](e.t, rec), rec.Code
}

func TestUploadInChunks(t *testing.T) {
	e := newMatrixEnv(t)
	e.prov.ChunkSize = 4
	u, code := e.start("owner", map[string]any{"name": "new.txt", "parent_id": e.item["shared"], "size": 10, "mime": "x/y"})
	if code != http.StatusCreated || u.ChunkSize != 4 || u.Offset != 0 || u.Status != "active" {
		t.Fatalf("start: %d %+v", code, u)
	}
	if got, code := e.chunk("owner", u.ID, "bytes 0-3/10", "0123", ""); code != 200 || got.Offset != 4 {
		t.Fatalf("first chunk: %d %+v", code, got)
	}
	// The wrong place, length or bytes; the upload stays where it is.
	good := sha256.Sum256([]byte("4567"))
	for _, tc := range []struct {
		span, body, sum string
		code            int
	}{
		{"bytes 0-3/10", "0123", "", 409},
		{"bytes 8-9/10", "89", "", 409},
		{"bytes 4-7/10", "456", "", 400},
		{"bytes 4-7/10", "45678", "", 413},
		{"bytes 4-5/10", "45", "", 400},
		{"bytes 4-9/10", "456789", "", 413},
		{"bytes 4-7/11", "4567", "", 400},
		{"bytes 4-7", "4567", "", 400},
		{"bytes -4-7/10", "4567", "", 400},
		{"bytes 4-99999999999999999999/10", "4567", "", 400},
		{"", "4567", "", 400},
		{"bytes 4-7/10", "4567", "sha256=" + strings.Repeat("0", 64), 422},
	} {
		if _, code := e.chunk("owner", u.ID, tc.span, tc.body, tc.sum); code != tc.code {
			t.Errorf("%q with %q: %d, want %d", tc.span, tc.body, code, tc.code)
		}
	}
	// Nobody else gets to it, also not an admin.
	for _, actor := range []string{"admin", "adminKey", "editUser", "stranger"} {
		if _, code := e.chunk(actor, u.ID, "bytes 4-7/10", "4567", ""); code != 404 {
			t.Errorf("%s sends a chunk: %d", actor, code)
		}
		if a, b := e.code(actor, http.MethodGet, "/api/uploads/"+u.ID), e.code(actor, http.MethodDelete, "/api/uploads/"+u.ID); a != 404 || b != 404 {
			t.Errorf("%s: get %d, delete %d", actor, a, b)
		}
	}
	// The provider fails once: nothing is lost.
	e.prov.SendHook = func(int64) error { return errors.New("secret detail") }
	got, code := e.chunk("owner", u.ID, "bytes 4-7/10", "4567", "")
	if code != 502 || got.Offset != 4 || got.Status != "active" || got.Error == "" || strings.Contains(got.Error, "secret") {
		t.Errorf("the provider fails: %d %+v", code, got)
	}
	e.prov.SendHook = nil
	if got, code := e.chunk("owner", u.ID, "bytes 4-7/10", "4567", "sha256="+hex.EncodeToString(good[:])); code != 200 || got.Offset != 8 {
		t.Fatalf("second chunk: %d %+v", code, got)
	}
	for i := range 2 { // the answer may get lost
		got, code = e.chunk("owner", u.ID, "bytes 8-9/10", "89", "")
		if code != 200 || got.Status != "completed" || got.File == nil || got.File.Name != "new.txt" || got.File.MimeType != "text/plain; charset=utf-8" && got.File.MimeType != "text/plain" {
			t.Fatalf("last chunk, try %d: %d %+v %+v", i, code, got, got.File)
		}
	}
	if got := e.body("viewUser", "/api/files/"+itoa(got.File.ID)+"/download"); got != "0123456789" {
		t.Errorf("who the folder is shared with gets %q", got)
	}
	if c := e.code("owner", http.MethodDelete, "/api/uploads/"+u.ID); c != 409 {
		t.Errorf("cancel after the end: %d", c)
	}
}

func TestStartUpload(t *testing.T) {
	e := newMatrixEnv(t)
	e.prov.ChunkSize = 100
	shared, inside := e.item["shared"], e.item["inside"]
	for _, tc := range []struct {
		actor string
		body  map[string]any
		want  int
	}{
		{"owner", map[string]any{"name": "a", "size": 0}, 400},
		{"owner", map[string]any{"name": "a", "size": -1}, 400},
		{"owner", map[string]any{"name": "a/b", "size": 1}, 400},
		{"owner", map[string]any{"name": "a", "size": 1, "on_conflict": "x"}, 400},
		{"owner", map[string]any{"name": "a", "size": 1, "visibility": "x"}, 400},
		{"owner", map[string]any{"name": "a", "size": 1, "parent_id": 999}, 400},
		{"owner", map[string]any{"name": "inside.txt", "size": 1, "parent_id": shared}, 409},
		{"editUser", map[string]any{"name": "e", "size": 1, "parent_id": shared}, 201},
		{"viewUser", map[string]any{"name": "e", "size": 1, "parent_id": shared}, 403},
		{"stranger", map[string]any{"name": "e", "size": 1, "parent_id": shared}, 400},
		{"viewerEdit", map[string]any{"name": "e", "size": 1, "parent_id": shared}, 403},
		{"editUser", map[string]any{"replace_id": inside, "size": 1}, 201},
		{"viewUser", map[string]any{"replace_id": inside, "size": 1}, 403},
		{"stranger", map[string]any{"replace_id": inside, "size": 1}, 404},
		{"admin", map[string]any{"replace_id": e.item["found"], "size": 1}, 403},
		{"owner", map[string]any{"replace_id": shared, "size": 1}, 400},
	} {
		if _, code := e.start(tc.actor, tc.body); code != tc.want {
			t.Errorf("%s starts %v: %d, want %d", tc.actor, tc.body, code, tc.want)
		}
	}

	// New content for a file, which keeps its id; by name and by id.
	for i, body := range []map[string]any{
		{"replace_id": inside, "size": 3},
		{"name": "inside.txt", "parent_id": shared, "size": 3, "on_conflict": "version"},
	} {
		u, _ := e.start("editUser", body)
		got, code := e.chunk("editUser", u.ID, "bytes 0-2/3", fmt.Sprintf("v%d.", i), "")
		if code != 200 || !got.Replaced || got.File == nil || got.File.ID != inside {
			t.Errorf("%v: %d %+v", body, code, got)
		}
	}
	if l := e.versions("owner", inside); len(l.Versions) != 2 {
		t.Errorf("%d versions, want 2", len(l.Versions))
	}

	// Shared as asked at the start.
	u, _ := e.start("owner", map[string]any{"name": "all.txt", "size": 3, "visibility": "everyone"})
	got, _ := e.chunk("owner", u.ID, "bytes 0-2/3", "abc", "")
	if c := e.body("stranger", "/api/files/"+itoa(got.File.ID)+"/download"); c != "abc" {
		t.Errorf("shared with everyone: %s", c)
	}

	// The share ends during the upload.
	u, _ = e.start("editUser", map[string]any{"name": "late.txt", "size": 3, "parent_id": shared})
	if c := e.code("owner", http.MethodDelete, "/api/files/"+itoa(shared)); c != http.StatusNoContent {
		t.Fatalf("delete the folder: %d", c)
	}
	if _, code := e.chunk("editUser", u.ID, "bytes 0-2/3", "abc", ""); code != 400 {
		t.Errorf("into a folder that's gone: %d", code)
	}
	if c := e.code("editUser", http.MethodDelete, "/api/uploads/"+u.ID); c != http.StatusNoContent {
		t.Errorf("cancel: %d", c)
	}
	if c := e.code("editUser", http.MethodGet, "/api/uploads/"+u.ID); c != http.StatusNotFound {
		t.Errorf("cancelled: %d", c)
	}

	for _, body := range []string{`{"upload_chunk_mb":4}`, `{"upload_chunk_mb":61}`, `{"upload_session_ttl_hours":0}`, `{"upload_session_ttl_hours":145}`} {
		if rec := e.do(http.MethodPut, "/api/settings", []byte(body), nil); rec.Code != 400 {
			t.Errorf("%s: %d", body, rec.Code)
		}
	}
	if rec := e.do(http.MethodPut, "/api/settings", []byte(`{"upload_chunk_mb":20,"upload_session_ttl_hours":48}`), nil); rec.Code != 200 ||
		!strings.Contains(rec.Body.String(), `"upload_chunk_mb":20,"upload_session_ttl_hours":48`) {
		t.Errorf("settings: %d %s", rec.Code, rec.Body)
	}
}
