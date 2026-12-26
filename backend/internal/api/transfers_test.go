package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type transfersJSON struct {
	Uploads   []uploadJSON   `json:"uploads"`
	Downloads []downloadView `json:"downloads"`
}

func (e *matrixEnv) transfers(actor string) transfersJSON {
	e.t.Helper()
	return decode[transfersJSON](e.t, e.as(actor, http.MethodGet, "/api/transfers", nil, nil))
}

func TestUploadPlaces(t *testing.T) {
	old := uploadWait
	uploadWait = 20 * time.Millisecond
	t.Cleanup(func() { uploadWait = old })
	tr, ctx := newTransfers(), context.Background()
	take := func(user int64, want error) func() {
		t.Helper()
		release, err := tr.acquire(ctx, user, 2, 3)
		if !errors.Is(err, want) {
			t.Fatalf("user %d: %v, want %v", user, err, want)
		}
		return release
	}
	a := take(1, nil)
	take(1, nil)
	take(1, errTooManyUploads) // their own limit
	b := take(2, nil)
	take(2, errTooManyUploads) // everyone's
	b()
	b() // counts once
	take(2, nil)
	take(3, errTooManyUploads)

	// Who waits gets the place that becomes free.
	uploadWait = 10 * time.Second
	got := make(chan error, 1)
	go func() {
		_, err := tr.acquire(ctx, 3, 2, 3)
		got <- err
	}()
	select {
	case err := <-got:
		t.Fatalf("didn't wait: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	a()
	if err := <-got; err != nil {
		t.Error(err)
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := tr.acquire(gone, 3, 2, 3); !errors.Is(err, context.Canceled) {
		t.Errorf("the client left: %v", err)
	}
}

func TestUploadLimits(t *testing.T) {
	old := uploadWait
	uploadWait = 20 * time.Millisecond
	t.Cleanup(func() { uploadWait = old })
	e := newMatrixEnv(t)
	for _, body := range []string{`{"max_concurrent_uploads_per_user":0}`, `{"max_concurrent_uploads_per_user":65}`, `{"max_concurrent_uploads":0}`, `{"max_concurrent_uploads":513}`} {
		if rec := e.do(http.MethodPut, "/api/settings", []byte(body), nil); rec.Code != 400 {
			t.Errorf("%s: %d", body, rec.Code)
		}
	}
	if rec := e.do(http.MethodPut, "/api/settings", []byte(`{"max_concurrent_uploads_per_user":2,"max_concurrent_uploads":3}`), nil); rec.Code != 200 {
		t.Fatalf("settings: %d %s", rec.Code, rec.Body)
	}
	// Two chunks of the owner's are being stored.
	e.prov.ChunkSize = 10
	entered, release := make(chan bool), make(chan bool)
	e.prov.SendHook = func(int64) error { entered <- true; <-release; return nil }
	done := make(chan int, 2)
	for i := range 2 {
		u, _ := e.start("owner", map[string]any{"name": fmt.Sprintf("f%d", i), "size": 3})
		go func() {
			_, code := e.chunk("owner", u.ID, "bytes 0-2/3", "abc", "")
			done <- code
		}()
		<-entered
	}
	third, _ := e.start("owner", map[string]any{"name": "f3", "size": 3})
	inside := "/api/files/" + itoa(e.item["inside"]) + "/content"
	for what, send := range map[string]func() *httptest.ResponseRecorder{
		"chunk": func() *httptest.ResponseRecorder {
			return e.as("owner", http.MethodPut, "/api/uploads/"+third.ID, []byte("abc"), map[string]string{"Content-Range": "bytes 0-2/3"})
		},
		"file": func() *httptest.ResponseRecorder {
			return e.as("owner", http.MethodPost, "/api/files/upload", []byte("abc"), map[string]string{"X-Filename": "x"})
		},
		"new content": func() *httptest.ResponseRecorder { return e.as("owner", http.MethodPut, inside, []byte("abc"), nil) },
	} {
		if rec := send(); rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
			t.Errorf("%s: %d %s", what, rec.Code, rec.Body)
		}
	}
	e.upload("editUser", nil, "someone else's")
	if tr := e.transfers("owner"); len(tr.Uploads) != 3 {
		t.Errorf("%d uploads, want 3", len(tr.Uploads))
	}
	close(release)
	go func() {
		for range entered {
		}
	}()
	for range 2 {
		if code := <-done; code != 200 {
			t.Errorf("first ones: %d", code)
		}
	}
	// Every place was given back, also after what went wrong.
	for _, span := range []string{"bytes 0-2/3", "bytes 0-2/3", "bytes 0-2/3"} {
		_, _ = e.chunk("owner", third.ID, span, "ab", "")
		_, _ = e.chunk("owner", third.ID, span, "abc", "sha256=00")
	}
	if got, code := e.chunk("owner", third.ID, "bytes 0-2/3", "abc", ""); code != 200 || got.Status != "completed" {
		t.Errorf("third: %d %+v", code, got)
	}
	e.upload("owner", nil, "y")
	if s := e.srv.transfers; s.total != 0 || len(s.uploads) != 0 {
		t.Errorf("%d places taken, by %v", s.total, s.uploads)
	}
}

// stopWriter calls during once something was written.
type stopWriter struct {
	*httptest.ResponseRecorder
	during func()
}

func (w *stopWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseRecorder.Write(p)
	if w.during != nil {
		during := w.during
		w.during = nil
		during()
	}
	return n, err
}

func TestTransfers(t *testing.T) {
	e := newMatrixEnv(t)
	e.prov.ChunkSize = 4
	active, _ := e.start("owner", map[string]any{"name": "active", "size": 10})
	if _, code := e.chunk("owner", active.ID, "bytes 0-3/10", "0123", ""); code != 200 {
		t.Fatal(code)
	}
	ended, _ := e.start("owner", map[string]any{"name": "ended", "size": 3})
	if _, code := e.chunk("owner", ended.ID, "bytes 0-2/3", "abc", ""); code != 200 {
		t.Fatal(code)
	}
	cancelled, _ := e.start("owner", map[string]any{"name": "cancelled", "size": 3})
	if c := e.code("owner", http.MethodDelete, "/api/uploads/"+cancelled.ID); c != http.StatusNoContent {
		t.Fatal(c)
	}
	byID := map[string]uploadJSON{}
	for _, u := range e.transfers("owner").Uploads {
		byID[u.ID] = u
	}
	if len(byID) != 2 || byID[active.ID].Offset != 4 || byID[ended.ID].Status != "completed" || byID[ended.ID].File == nil {
		t.Errorf("uploads %+v", byID)
	}
	for _, actor := range []string{"admin", "adminKey", "editUser"} {
		if tr := e.transfers(actor); len(tr.Uploads) != 0 {
			t.Errorf("%s sees %+v", actor, tr.Uploads)
		}
	}

	// The history lasts a week.
	list := func(in time.Duration) int {
		l, err := e.store.Uploads(context.Background(), e.ids["owner"], time.Now().Add(in))
		if err != nil {
			t.Fatal(err)
		}
		return len(l)
	}
	if a, b, c := list(0), list(6*24*time.Hour), list(8*24*time.Hour); a != 2 || b != 1 || c != 0 {
		t.Errorf("%d now, %d in 6 days, %d in 8", a, b, c)
	}
	if err := e.store.ForgetUploads(context.Background(), time.Now().Add(6*24*time.Hour)); err != nil || list(0) != 2 {
		t.Errorf("forgotten too early (%v)", err)
	}

	// A download on its way, seen by its user only.
	file := "/api/files/" + itoa(e.item["public"]) + "/download"
	get := func(actor, target, span string, during func()) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Header.Set("Authorization", "Bearer "+e.tok[actor])
		if span != "" {
			req.Header.Set("Range", span)
		}
		seen := false
		w := &stopWriter{ResponseRecorder: httptest.NewRecorder(), during: func() { seen = true; during() }}
		e.handler.ServeHTTP(w, req)
		if !seen {
			t.Fatalf("%s %s: %d %s", actor, target, w.Code, w.Body)
		}
	}
	size := int64(len("content of public.txt"))
	for _, tc := range []struct {
		actor, span, key string
	}{{"owner", "", ""}, {"adminKey", "bytes=5-", "k"}} {
		get(tc.actor, file, tc.span, func() {
			l := e.transfers(tc.actor).Downloads
			if len(l) != 1 || l[0].Name != "public.txt" || l[0].SizeBytes != size || l[0].APIKey != tc.key || l[0].FileID != e.item["public"] {
				t.Errorf("%s: %+v", tc.actor, l)
			}
			if l := e.transfers("editUser").Downloads; len(l) != 0 {
				t.Errorf("another user sees %+v", l)
			}
		})
		if l := e.transfers(tc.actor).Downloads; len(l) != 0 {
			t.Errorf("after the end: %+v", l)
		}
	}
	get("owner", file+"?inline=1", "", func() {
		if l := e.transfers("owner").Downloads; len(l) != 0 {
			t.Errorf("a preview is listed: %+v", l)
		}
	})
	raw := e.as("owner", http.MethodGet, "/api/transfers", nil, nil).Body.String()
	if strings.Contains(raw, "state") || !json.Valid([]byte(raw)) {
		t.Errorf("%s", raw)
	}
}
