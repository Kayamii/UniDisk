package box

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/unidisk/unidisk/internal/provider"
	"github.com/unidisk/unidisk/internal/provider/providertest"
	"golang.org/x/oauth2"
)

// fakeBoxUpload emulates Box's simple upload and chunked upload sessions.
type fakeBoxUpload struct {
	mu          sync.Mutex
	size        int64
	partSize    int64
	parts       map[int64][]byte // offset → bytes
	failPart    int              // part upload call number answered 500 (not stored)
	partCalls   int
	commitBusy  int // commits answered 202 before success
	failCommit  int // commit call number answered 503
	commits     int
	aborted     bool
	simple      int
	got         []byte
	badEndpoint bool
	reject      bool
	taken       string // the folder has an item of this name
	name        string // sent with the upload
}

func (f *fakeBoxUpload) ctx(t *testing.T) context.Context {
	t.Helper()
	ep := uploadBase + "/files/upload_sessions/S1"
	return context.WithValue(context.Background(), oauth2.HTTPClient, &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		u := r.URL.String()
		switch {
		case r.Method == http.MethodOptions && u == apiBase+"/files/content":
			var req struct {
				Name   string `json:"name"`
				Parent struct {
					ID string `json:"id"`
				} `json:"parent"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.Name == "" || req.Parent.ID != "0" {
				t.Errorf("preflight request = %+v", req)
			}
			if req.Name == f.taken {
				return respond(409, `{"type":"error","status":409,"context_info":{"conflicts":{"type":"file","id":"1"}}}`), nil
			}
			return respond(200, `{"upload_url":"https://upload.box.com/x"}`), nil
		case r.Method == http.MethodPost && u == uploadBase+"/files/content":
			f.simple++
			_ = r.ParseMultipartForm(1 << 20)
			var attrs struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal([]byte(r.FormValue("attributes")), &attrs)
			f.name = attrs.Name
			if fh := r.MultipartForm.File["file"]; len(fh) == 1 {
				fl, _ := fh[0].Open()
				f.got, _ = io.ReadAll(fl)
			}
			return respond(201, `{"entries":[{"id":"SIMPLE"}]}`), nil
		case r.Method == http.MethodPost && u == uploadBase+"/files/upload_sessions":
			var req struct {
				FileSize int64  `json:"file_size"`
				FileName string `json:"file_name"`
				FolderID string `json:"folder_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.FileSize != f.size || req.FolderID != "0" {
				t.Errorf("session request = %+v", req)
			}
			f.name = req.FileName
			upload := ep
			if f.badEndpoint {
				upload = "https://evil.example/part"
			}
			return respond(201, fmt.Sprintf(`{"id":"S1","part_size":%d,"session_endpoints":{"upload_part":%q,"commit":%q,"abort":%q}}`,
				f.partSize, upload, ep+"/commit", ep)), nil
		case r.Method == http.MethodPut && u == ep:
			f.partCalls++
			body, _ := io.ReadAll(r.Body)
			sum := sha1.Sum(body)
			if r.Header.Get("Digest") != "sha="+base64.StdEncoding.EncodeToString(sum[:]) {
				t.Errorf("part digest %q wrong", r.Header.Get("Digest"))
			}
			var a, b, total int64
			if _, err := fmt.Sscanf(r.Header.Get("Content-Range"), "bytes %d-%d/%d", &a, &b, &total); err != nil || b-a+1 != int64(len(body)) || total != f.size {
				t.Errorf("Content-Range %q for %d bytes", r.Header.Get("Content-Range"), len(body))
			}
			if f.reject {
				return respond(400, `{"code":"bad"}`), nil
			}
			if f.partCalls == f.failPart {
				return respond(500, `{}`), nil
			}
			f.parts[a] = body
			return respond(200, fmt.Sprintf(`{"part":{"part_id":"P%d","offset":%d,"size":%d}}`, a, a, len(body))), nil
		case r.Method == http.MethodPost && u == ep+"/commit":
			f.commits++
			if f.commits == f.failCommit {
				return respond(503, `{}`), nil
			}
			if f.commits <= f.commitBusy {
				resp := respond(202, ``)
				resp.Header.Set("Retry-After", "1")
				return resp, nil
			}
			var c struct {
				Parts []struct {
					Offset int64 `json:"offset"`
				} `json:"parts"`
			}
			_ = json.NewDecoder(r.Body).Decode(&c)
			var all []byte
			for _, p := range c.Parts {
				all = append(all, f.parts[p.Offset]...)
			}
			sum := sha1.Sum(all)
			if r.Header.Get("Digest") != "sha="+base64.StdEncoding.EncodeToString(sum[:]) {
				t.Errorf("commit digest wrong")
			}
			f.got = all
			return respond(201, `{"entries":[{"id":"BIG"}]}`), nil
		case r.Method == http.MethodDelete && u == ep:
			f.aborted = true
			return respond(204, ``), nil
		}
		t.Errorf("unexpected request %s %s", r.Method, u)
		return respond(404, `{}`), nil
	})})
}

func smallBox(t *testing.T) {
	t.Helper()
	oldMax, oldBackoff, oldWait := simpleMax, provider.ChunkBackoff, commitWait
	simpleMax = 1000
	provider.ChunkBackoff = func(int) time.Duration { return 0 }
	commitWait = func(time.Duration) time.Duration { return 0 }
	t.Cleanup(func() { simpleMax, provider.ChunkBackoff, commitWait = oldMax, oldBackoff, oldWait })
}

func randomBytes(t *testing.T, n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestLargeUploadUsesSessionRetriesAndWaitsForCommit(t *testing.T) {
	smallBox(t)
	data := randomBytes(t, 2600)
	f := &fakeBoxUpload{size: 2600, partSize: 1000, parts: map[int64][]byte{}, failPart: 2, commitBusy: 2}
	id, err := New("id", "secret").Upload(f.ctx(t), boxCreds, "big.bin", 2600, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if id != "BIG" || !bytes.Equal(f.got, data) || f.simple != 0 || f.aborted {
		t.Fatalf("id=%q equal=%v simple=%d aborted=%v", id, bytes.Equal(f.got, data), f.simple, f.aborted)
	}
	if f.partCalls != 4 || f.commits != 3 {
		t.Fatalf("part calls = %d (3 parts + 1 retry), commits = %d (2 busy + 1)", f.partCalls, f.commits)
	}
}

func TestUploadInChunksGoesOnAfterLostAnswers(t *testing.T) {
	smallBox(t)
	data := randomBytes(t, 2600)
	f := &fakeBoxUpload{size: 2600, partSize: 1000, parts: map[int64][]byte{}}
	id := providertest.SendAllTwice(f.ctx(t), t, New("id", "secret"), boxCreds, "big.bin", data, 5)
	if id != "BIG" || !bytes.Equal(f.got, data) || f.partCalls != 5 {
		t.Fatalf("id %q, equal %v, %d parts sent", id, bytes.Equal(f.got, data), f.partCalls)
	}
}

func TestFailedCommitIsRetried(t *testing.T) {
	smallBox(t)
	data := randomBytes(t, 2100)
	f := &fakeBoxUpload{size: 2100, partSize: 1000, parts: map[int64][]byte{}, failCommit: 1}
	id, err := New("id", "secret").Upload(f.ctx(t), boxCreds, "big.bin", 2100, bytes.NewReader(data))
	if err != nil || id != "BIG" || !bytes.Equal(f.got, data) || f.commits != 2 || f.aborted {
		t.Fatalf("id=%q err=%v commits=%d aborted=%v", id, err, f.commits, f.aborted)
	}
}

func TestSmallAndUnknownSizeUploads(t *testing.T) {
	smallBox(t)
	f := &fakeBoxUpload{parts: map[int64][]byte{}}
	if id, err := New("id", "secret").Upload(f.ctx(t), boxCreds, "a.txt", -1, strings.NewReader("hello")); err != nil || id != "SIMPLE" || string(f.got) != "hello" {
		t.Fatalf("small unknown size: id=%q err=%v got=%q", id, err, f.got)
	}
	// Without a size a session is impossible: the body streams through the
	// single upload, as before this change.
	f = &fakeBoxUpload{parts: map[int64][]byte{}}
	data := randomBytes(t, 1001)
	id, err := New("id", "secret").Upload(f.ctx(t), boxCreds, "b.bin", -1, bytes.NewReader(data))
	if err != nil || id != "SIMPLE" || !bytes.Equal(f.got, data) || f.partCalls != 0 {
		t.Fatalf("large unknown size: id=%q err=%v simple=%d parts=%d", id, err, f.simple, f.partCalls)
	}
}

// Box refuses a second item of the same name in a folder, and all uploads go to
// one folder.
func TestTakenNameIsSentAsAnother(t *testing.T) {
	smallBox(t)
	long := strings.Repeat("é", 251) + ".txt"
	for _, tc := range []struct {
		name, taken, want string
		size              int64
	}{
		{"report.pdf", "", `^report\.pdf$`, 5},
		{"report.pdf", "report.pdf", `^report \([0-9a-f]{8}\)\.pdf$`, 5},
		{"report.pdf", "report.pdf", `^report \([0-9a-f]{8}\)\.pdf$`, 1500}, // in a session
		{".env", ".env", `^\.env \([0-9a-f]{8}\)$`, -1},
		{long, long, `^é{240} \([0-9a-f]{8}\)\.txt$`, 5},
	} {
		f := &fakeBoxUpload{size: tc.size, partSize: 1000, parts: map[int64][]byte{}, taken: tc.taken}
		body := randomBytes(t, int(max(tc.size, 3)))
		if _, err := New("id", "secret").Upload(f.ctx(t), boxCreds, tc.name, tc.size, bytes.NewReader(body)); err != nil {
			t.Fatal(err)
		}
		if !regexp.MustCompile(tc.want).MatchString(f.name) || !bytes.Equal(f.got, body) {
			t.Errorf("%s was sent as %q, want %s", tc.name, f.name, tc.want)
		}
	}
}

func TestFailedSessionIsAbortedAndForeignEndpointRefused(t *testing.T) {
	smallBox(t)
	f := &fakeBoxUpload{size: 2000, partSize: 1000, parts: map[int64][]byte{}, reject: true}
	if _, err := New("id", "secret").Upload(f.ctx(t), boxCreds, "big.bin", 2000, bytes.NewReader(randomBytes(t, 2000))); err == nil || !f.aborted || f.partCalls != 1 {
		t.Fatalf("rejected part: err=%v aborted=%v calls=%d", err, err != nil && f.aborted, f.partCalls)
	}
	f = &fakeBoxUpload{size: 2000, partSize: 1000, parts: map[int64][]byte{}, badEndpoint: true}
	if _, err := New("id", "secret").Upload(f.ctx(t), boxCreds, "big.bin", 2000, bytes.NewReader(randomBytes(t, 2000))); err == nil || f.partCalls != 0 {
		t.Fatalf("foreign endpoint: err=%v part calls=%d", err, f.partCalls)
	}
}
