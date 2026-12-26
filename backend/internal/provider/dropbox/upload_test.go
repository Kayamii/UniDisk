package dropbox

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/unidisk/unidisk/internal/provider"
	"github.com/unidisk/unidisk/internal/provider/providertest"
	"golang.org/x/oauth2"
)

// fakeUpload is Dropbox's upload API: single upload plus sessions. It can
// lose the response of one append after storing the chunk.
type fakeUpload struct {
	mu         sync.Mutex
	got        []byte
	paths      []string
	args       []string
	loseAppend int // append call number whose response is lost
	appends    int
	maxChunk   int
	finished   map[string]any
	full       int // finish calls that store the chunk but find no space for the file
}

func (f *fakeUpload) ctx(t *testing.T) context.Context {
	t.Helper()
	return context.WithValue(context.Background(), oauth2.HTTPClient, &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if strings.Contains(r.URL.Path, "/oauth2/token") {
			return respond(200, `{"access_token":"at","token_type":"bearer","expires_in":3600}`), nil
		}
		raw := r.Header.Get("Dropbox-API-Arg")
		for _, c := range raw {
			if c > 127 {
				t.Errorf("non-ASCII Dropbox-API-Arg header: %q", raw)
				break
			}
		}
		var arg map[string]any
		if err := json.Unmarshal([]byte(raw), &arg); err != nil {
			t.Errorf("Dropbox-API-Arg is not JSON: %q", raw)
		}
		body, _ := io.ReadAll(r.Body)
		if len(body) > f.maxChunk {
			f.maxChunk = len(body)
		}
		f.paths = append(f.paths, r.URL.Path)
		f.args = append(f.args, raw)
		offsetOK := func() (bool, *http.Response) {
			cur := arg["cursor"].(map[string]any)
			if off := int(cur["offset"].(float64)); off != len(f.got) {
				return false, respond(409, fmt.Sprintf(`{"error_summary":"incorrect_offset/","error":{".tag":"incorrect_offset","correct_offset":%d}}`, len(f.got)))
			}
			return true, nil
		}
		switch r.URL.Path {
		case "/2/files/upload":
			f.got = body
			f.finished = arg
			return respond(200, `{"id":"id:SIMPLE"}`), nil
		case "/2/files/upload_session/start":
			f.got = append(f.got[:0], body...)
			return respond(200, `{"session_id":"S1"}`), nil
		case "/2/files/upload_session/append_v2":
			f.appends++
			if ok, resp := offsetOK(); !ok {
				return resp, nil
			}
			f.got = append(f.got, body...)
			if f.appends == f.loseAppend {
				return respond(503, ``), nil
			}
			return respond(200, `null`), nil
		case "/2/files/upload_session/finish":
			if ok, _ := offsetOK(); !ok {
				return respond(409, fmt.Sprintf(`{"error":{".tag":"lookup_failed","lookup_failed":{".tag":"incorrect_offset","correct_offset":%d}}}`, len(f.got))), nil
			}
			f.got = append(f.got, body...)
			if f.full--; f.full >= 0 {
				return respond(409, `{"error":{".tag":"path","path":{".tag":"insufficient_space"}}}`), nil
			}
			f.finished = arg["commit"].(map[string]any)
			return respond(200, `{"id":"id:BIG"}`), nil
		}
		t.Errorf("unexpected request %s", r.URL)
		return respond(404, `{}`), nil
	})})
}

func small(t *testing.T) {
	t.Helper()
	oldChunk, oldBackoff := sessionChunk, provider.ChunkBackoff
	sessionChunk = 500
	provider.ChunkBackoff = func(int) time.Duration { return 0 }
	t.Cleanup(func() { sessionChunk, provider.ChunkBackoff = oldChunk, oldBackoff })
}

func randomBytes(t *testing.T, n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestLargeUploadUsesSessionAndRecoversLostAppend(t *testing.T) {
	small(t)
	for _, size := range []int64{1800, -1} { // known and unknown size
		data := randomBytes(t, 1800)
		f := &fakeUpload{loseAppend: 2}
		id, err := New("k", "s").Upload(f.ctx(t), dbxCreds, "big.bin", size, bytes.NewReader(data))
		if err != nil {
			t.Fatalf("size %d: %v", size, err)
		}
		if id != "id:BIG" || !bytes.Equal(f.got, data) || f.maxChunk > 500 {
			t.Fatalf("size %d: id=%q equal=%v maxChunk=%d calls=%v", size, id, bytes.Equal(f.got, data), f.maxChunk, f.paths)
		}
		if f.finished["mode"] != "add" || f.finished["autorename"] != true || f.finished["path"] != "/big.bin" {
			t.Fatalf("commit = %v", f.finished)
		}
	}
}

func TestUploadInChunksGoesOnAfterLostAnswers(t *testing.T) {
	data := randomBytes(t, chunkUnit+700)
	f := &fakeUpload{}
	id := providertest.SendAllTwice(f.ctx(t), t, New("k", "s"), dbxCreds, "é.bin", data, 5)
	if id != "id:BIG" || !bytes.Equal(f.got, data) || f.maxChunk != chunkUnit || f.finished["path"] != "/é.bin" {
		t.Fatalf("id %q, equal %v, chunks of %d, commit %v", id, bytes.Equal(f.got, data), f.maxChunk, f.finished)
	}
}

// Dropbox has the last chunk, but no space for the file until later.
func TestFinishAgain(t *testing.T) {
	small(t)
	data := randomBytes(t, 700)
	f := &fakeUpload{full: 2}
	p, ctx := New("k", "s"), f.ctx(t)
	state, _, err := p.StartUpload(ctx, dbxCreds, "a", 700, chunkUnit)
	if err != nil {
		t.Fatal(err)
	}
	var id string
	for i := range 3 {
		if _, id, err = p.SendChunk(ctx, dbxCreds, state, 0, 700, data); (err == nil) != (i == 2) {
			t.Fatalf("try %d: %v", i, err)
		}
	}
	if id != "id:BIG" || !bytes.Equal(f.got, data) {
		t.Errorf("id %q, equal %v", id, bytes.Equal(f.got, data))
	}
}

func TestGoneSessions(t *testing.T) {
	for body, want := range map[string]bool{
		`{"error":{".tag":"not_found"}}`:                                          true,
		`{"error":{".tag":"lookup_failed","lookup_failed":{".tag":"not_found"}}}`: true,
		`{"error":{".tag":"path","path":{".tag":"insufficient_space"}}}`:          false,
		`{"error":{".tag":"incorrect_offset","correct_offset":5}}`:                false,
	} {
		if got := errors.Is(gone(&provider.StatusError{Code: 409, Body: body}), provider.ErrUploadGone); got != want {
			t.Errorf("%s: gone %v, want %v", body, got, want)
		}
	}
}

func TestExactMultipleOfChunkFinishesWithEmptyChunk(t *testing.T) {
	small(t)
	data := randomBytes(t, 1000)
	f := &fakeUpload{}
	if _, err := New("k", "s").Upload(f.ctx(t), dbxCreds, "x.bin", -1, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(f.got, data) || f.paths[len(f.paths)-1] != "/2/files/upload_session/finish" {
		t.Fatalf("calls = %v", f.paths)
	}
}

func TestSmallUploadsUseOneRequest(t *testing.T) {
	small(t)
	for _, size := range []int64{5, -1} {
		f := &fakeUpload{}
		id, err := New("k", "s").Upload(f.ctx(t), dbxCreds, "a.txt", size, strings.NewReader("hello"))
		if err != nil || id != "id:SIMPLE" || string(f.got) != "hello" || len(f.paths) != 1 {
			t.Fatalf("size %d: id=%q err=%v calls=%v", size, id, err, f.paths)
		}
	}
}

func TestNonASCIINameIsEscapedInHeader(t *testing.T) {
	small(t)
	f := &fakeUpload{}
	if _, err := New("k", "s").Upload(f.ctx(t), dbxCreds, "résumé 📄.pdf", 3, strings.NewReader("pdf")); err != nil {
		t.Fatal(err)
	}
	if f.finished["path"] != "/résumé 📄.pdf" {
		t.Fatalf("path decoded from the header = %q", f.finished["path"])
	}
}
