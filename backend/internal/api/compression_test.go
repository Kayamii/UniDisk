package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/unidisk/unidisk/internal/jobs"
	"github.com/unidisk/unidisk/internal/store"
)

func TestCompression(t *testing.T) {
	e := newMatrixEnv(t)
	ctx := context.Background()
	r := jobs.New(e.store)
	if err := e.srv.pool.UseJobs(ctx, r); err != nil {
		t.Fatal(err)
	}
	var content bytes.Buffer
	for i := 0; content.Len() < 3<<20; i++ {
		fmt.Fprintf(&content, "%d: nothing to report\n", i)
	}
	size := content.Len()
	owner := store.Caller{UserID: e.ids["owner"]}
	f, err := e.srv.pool.Upload(ctx, owner.UserID, nil, "server.log", int64(size), "text/plain", bytes.NewReader(content.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	keeper, err := e.store.CreateRole(ctx, "Keeper", []store.Privilege{store.PrivFilesView, store.PrivProvidersManage})
	if err != nil {
		t.Fatal(err)
	}
	u, err := e.store.CreateUser(ctx, "keeper@test.local", "x", keeper.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	e.tok["keeper"], _ = e.tokens.Issue(u.ID)

	path := fmt.Sprintf("/api/files/%d/compression", f.ID)
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
		if c := e.code("owner", method, path); c != http.StatusForbidden {
			t.Errorf("%s without providers.manage: %d", method, c)
		}
		if c := e.code("keeper", method, path); c != http.StatusNotFound { // can't see it
			t.Errorf("%s of someone else's file: %d", method, c)
		}
	}
	if c := e.code("admin", http.MethodPost, fmt.Sprintf("/api/files/%d/compression", e.item["found"])); c != http.StatusConflict {
		t.Errorf("a file that a scan found: %d", c)
	}
	type answer struct {
		store.Compression
		NoSpace *bool `json:"no_space"`
	}
	ask := func(method, path string) (a answer) {
		t.Helper()
		rec := e.as("admin", method, path, nil, nil)
		if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil || rec.Code/100 != 2 || a.NoSpace == nil {
			t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body)
		}
		return a
	}
	if a := ask(http.MethodPost, path); a.Queued != 1 || a.QueuedBytes != int64(size) {
		t.Errorf("asked for: %+v", a)
	}
	if a := ask(http.MethodDelete, path); a.Queued != 0 {
		t.Errorf("stopped: %+v", a)
	}
	whole := func(h map[string]string) (int, string, http.Header) {
		rec := e.as("owner", http.MethodGet, fmt.Sprintf("/api/files/%d/download", f.ID), nil, h)
		return rec.Code, rec.Body.String(), rec.Header()
	}
	_, _, before := whole(nil)
	ask(http.MethodPost, path)
	if err := r.Start(); err != nil {
		t.Fatal(err)
	}
	defer r.Shutdown(ctx)
	for end := time.Now().Add(20 * time.Second); ask(http.MethodGet, path).Files == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("not compressed in time")
		}
	}
	if a := ask(http.MethodGet, "/api/compression"); a.Files != 1 || a.OriginalBytes != int64(size) || a.StoredBytes >= int64(size)/2 {
		t.Errorf("in all: %+v", a)
	}
	code, body, h := whole(nil)
	if code != http.StatusOK || body != content.String() || h.Get("ETag") != before.Get("ETag") || h.Get("Content-Length") != fmt.Sprint(size) ||
		h.Get("Content-Type") != "text/plain" || h.Get("Content-Encoding") != "" {
		t.Errorf("download: %d, %d bytes, %v; before %v", code, len(body), h, before)
	}
	// A download that began before goes on.
	code, body, h = whole(map[string]string{"Range": "bytes=2000000-2000099", "If-Range": before.Get("ETag")})
	if code != http.StatusPartialContent || body != content.String()[2_000_000:2_000_100] || h.Get("Content-Range") != fmt.Sprintf("bytes 2000000-2000099/%d", size) {
		t.Errorf("part: %d %q %v", code, body, h)
	}
}
