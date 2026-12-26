package onedrive

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/unidisk/unidisk/internal/provider"
	"github.com/unidisk/unidisk/internal/provider/providertest"
	"golang.org/x/oauth2"
)

const uploadURL = "https://upload.example/session/1"

// fakeSession is a Graph upload session: it stores PUT ranges in order and
// can lose the response of one PUT after storing it.
type fakeSession struct {
	mu        sync.Mutex
	got       []byte
	size      int64
	puts      int
	maxChunk  int
	loseAfter int  // PUT number whose response is "lost" (stored, then 503)
	reject    bool // every PUT fails with 400
	aborted   bool
	simple    int // simple-upload PUTs to the content endpoint
	authOnURL bool
	ranges    []string
}

func (f *fakeSession) ctx(t *testing.T) context.Context {
	t.Helper()
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		u := r.URL.String()
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, ":/createUploadSession"):
			return jsonResponse(`{"uploadUrl":"` + uploadURL + `"}`), nil
		case r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, ":/content"):
			f.simple++
			b, _ := io.ReadAll(r.Body)
			f.got = b
			return jsonResponse(`{"id":"SIMPLE"}`), nil
		case strings.HasPrefix(u, uploadURL):
			if r.Header.Get("Authorization") != "" {
				f.authOnURL = true
			}
			return f.session(t, r), nil
		}
		t.Errorf("unexpected request %s %s", r.Method, u)
		return jsonResponse(`{}`), nil
	})
	return context.WithValue(context.Background(), oauth2.HTTPClient, &http.Client{Transport: rt})
}

func (f *fakeSession) session(t *testing.T, r *http.Request) *http.Response {
	switch r.Method {
	case http.MethodDelete:
		f.aborted = true
		return &http.Response{StatusCode: 204, Status: "204 No Content", Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}
	case http.MethodGet:
		return jsonResponse(fmt.Sprintf(`{"nextExpectedRanges":["%d-"]}`, len(f.got)))
	}
	f.puts++
	if f.reject {
		return &http.Response{StatusCode: 400, Status: "400 Bad Request", Body: io.NopCloser(strings.NewReader(`{"error":"bad"}`)), Header: http.Header{}}
	}
	cr := r.Header.Get("Content-Range")
	f.ranges = append(f.ranges, cr)
	var a, b, total int64
	if _, err := fmt.Sscanf(cr, "bytes %d-%d/%d", &a, &b, &total); err != nil {
		t.Errorf("bad Content-Range %q", cr)
	}
	body, _ := io.ReadAll(r.Body)
	if a < int64(len(f.got)) {
		return &http.Response{StatusCode: 416, Status: "416 Requested Range Not Satisfiable", Body: io.NopCloser(strings.NewReader(`{}`)), Header: http.Header{}}
	}
	if int64(len(body)) != b-a+1 || a != int64(len(f.got)) || total != f.size {
		t.Errorf("range %q with %d bytes, have %d of %d", cr, len(body), len(f.got), f.size)
	}
	if len(body) > f.maxChunk {
		f.maxChunk = len(body)
	}
	f.got = append(f.got, body...)
	if f.puts == f.loseAfter {
		return &http.Response{StatusCode: 503, Status: "503 Service Unavailable", Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}
	}
	if int64(len(f.got)) == f.size {
		return &http.Response{StatusCode: 201, Status: "201 Created", Body: io.NopCloser(strings.NewReader(`{"id":"BIG"}`)), Header: http.Header{}}
	}
	return &http.Response{StatusCode: 202, Status: "202 Accepted", Body: io.NopCloser(strings.NewReader(`{}`)), Header: http.Header{}}
}

func smallSizes(t *testing.T) {
	t.Helper()
	oldMax, oldChunk, oldUnit, oldBackoff := simpleMax, sessionChunk, chunkUnit, provider.ChunkBackoff
	simpleMax, sessionChunk, chunkUnit = 1000, 640, 320
	provider.ChunkBackoff = func(int) time.Duration { return 0 }
	t.Cleanup(func() {
		simpleMax, sessionChunk, chunkUnit, provider.ChunkBackoff = oldMax, oldChunk, oldUnit, oldBackoff
	})
}

func randomBytes(t *testing.T, n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestLargeUploadUsesSessionAndResumesAfterLostResponse(t *testing.T) {
	smallSizes(t)
	data := randomBytes(t, 3500)
	f := &fakeSession{size: int64(len(data)), loseAfter: 2}
	id, err := New("id", "secret").Upload(f.ctx(t), odCreds, "big.bin", int64(len(data)), bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if id != "BIG" || !bytes.Equal(f.got, data) {
		t.Fatalf("id %q, stored %d bytes equal=%v", id, len(f.got), bytes.Equal(f.got, data))
	}
	if f.simple != 0 || f.maxChunk > 640 || f.aborted {
		t.Fatalf("simple=%d maxChunk=%d aborted=%v", f.simple, f.maxChunk, f.aborted)
	}
	if f.authOnURL {
		t.Fatal("the bearer token was sent to the pre-authenticated upload URL")
	}
	// 6 ranges for 3500 bytes in 640-byte chunks; the lost one is not resent.
	if f.puts != 6 {
		t.Fatalf("PUTs = %d (%v), want 6", f.puts, f.ranges)
	}
}

func TestUploadInChunksGoesOnAfterLostAnswers(t *testing.T) {
	smallSizes(t)
	data := randomBytes(t, 2000)
	f := &fakeSession{size: 2000}
	id := providertest.SendAllTwice(f.ctx(t), t, New("id", "secret"), odCreds, "big.bin", data, 500) // 640 is what Graph takes
	if id != "BIG" || !bytes.Equal(f.got, data) || f.maxChunk != 640 || f.authOnURL {
		t.Fatalf("id %q, equal %v, chunks of %d", id, bytes.Equal(f.got, data), f.maxChunk)
	}
	if err := New("id", "secret").AbortUpload(f.ctx(t), odCreds, uploadURL); err != nil || !f.aborted {
		t.Fatalf("abort: %v", err)
	}
}

func TestSmallUploadUsesOneRequest(t *testing.T) {
	smallSizes(t)
	f := &fakeSession{}
	id, err := New("id", "secret").Upload(f.ctx(t), odCreds, "a.txt", 5, strings.NewReader("hello"))
	if err != nil || id != "SIMPLE" || f.simple != 1 || string(f.got) != "hello" {
		t.Fatalf("id=%q err=%v simple=%d got=%q", id, err, f.simple, f.got)
	}
}

func TestUnknownSize(t *testing.T) {
	smallSizes(t)
	f := &fakeSession{}
	id, err := New("id", "secret").Upload(f.ctx(t), odCreds, "a.txt", -1, strings.NewReader("small"))
	if err != nil || id != "SIMPLE" || string(f.got) != "small" {
		t.Fatalf("small unknown-size upload: id=%q err=%v got=%q", id, err, f.got)
	}
	// Without a size a session is impossible: the body streams through the
	// single request, as before this change.
	f = &fakeSession{}
	data := randomBytes(t, 1001)
	id, err = New("id", "secret").Upload(f.ctx(t), odCreds, "b.bin", -1, bytes.NewReader(data))
	if err != nil || id != "SIMPLE" || !bytes.Equal(f.got, data) || f.puts != 0 {
		t.Fatalf("large unknown-size upload: id=%q err=%v puts=%d", id, err, f.puts)
	}
}

func TestFailedSessionIsAborted(t *testing.T) {
	smallSizes(t)
	f := &fakeSession{size: 2000, reject: true}
	_, err := New("id", "secret").Upload(f.ctx(t), odCreds, "big.bin", 2000, bytes.NewReader(randomBytes(t, 2000)))
	if err == nil || !f.aborted || f.puts != 1 {
		t.Fatalf("err=%v aborted=%v puts=%d (a 400 must not be retried)", err, f.aborted, f.puts)
	}
}

func TestShortBodyFailsAndAborts(t *testing.T) {
	smallSizes(t)
	f := &fakeSession{size: 2000}
	_, err := New("id", "secret").Upload(f.ctx(t), odCreds, "big.bin", 2000, bytes.NewReader(randomBytes(t, 1500)))
	if err == nil || !f.aborted {
		t.Fatalf("err=%v aborted=%v", err, f.aborted)
	}
}

func TestRejectsNonHTTPSUploadURL(t *testing.T) {
	smallSizes(t)
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodPost {
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
		return jsonResponse(`{"uploadUrl":"http://evil.example/x"}`), nil
	})
	ctx := context.WithValue(context.Background(), oauth2.HTTPClient, &http.Client{Transport: rt})
	if _, err := New("id", "secret").Upload(ctx, odCreds, "big.bin", 2000, bytes.NewReader(randomBytes(t, 2000))); err == nil {
		t.Fatal("accepted a non-HTTPS upload URL")
	}
}

// zeroReader yields n zero bytes without holding them.
type zeroReader struct{ n int64 }

func (z *zeroReader) Read(p []byte) (int, error) {
	if z.n <= 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > z.n {
		p = p[:z.n]
	}
	clear(p)
	z.n -= int64(len(p))
	return len(p), nil
}

// A large upload holds one chunk, not the file: stream 64 MiB in 1 MiB
// chunks to a server that discards them and check total allocations.
func TestSessionUploadMemoryIsBoundedByChunk(t *testing.T) {
	oldMax, oldChunk := simpleMax, sessionChunk
	simpleMax, sessionChunk = 1<<20, 1<<20
	t.Cleanup(func() { simpleMax, sessionChunk = oldMax, oldChunk })
	const size = 64 << 20
	var received int64
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPost {
			return jsonResponse(`{"uploadUrl":"` + uploadURL + `"}`), nil
		}
		n, _ := io.Copy(io.Discard, r.Body)
		received += n
		if received == size {
			return &http.Response{StatusCode: 201, Status: "201 Created", Body: io.NopCloser(strings.NewReader(`{"id":"BIG"}`)), Header: http.Header{}}, nil
		}
		return &http.Response{StatusCode: 202, Status: "202 Accepted", Body: io.NopCloser(strings.NewReader(`{}`)), Header: http.Header{}}, nil
	})
	ctx := context.WithValue(context.Background(), oauth2.HTTPClient, &http.Client{Transport: rt})

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	id, err := New("id", "secret").Upload(ctx, odCreds, "huge.bin", size, &zeroReader{n: size})
	runtime.ReadMemStats(&after)
	if err != nil || id != "BIG" || received != size {
		t.Fatalf("id=%q err=%v received=%d", id, err, received)
	}
	if alloc := after.TotalAlloc - before.TotalAlloc; alloc > 8<<20 {
		t.Fatalf("allocated %d MiB for a 64 MiB upload with 1 MiB chunks", alloc>>20)
	}
}
