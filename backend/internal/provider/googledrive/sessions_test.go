package googledrive

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/unidisk/unidisk/internal/provider"
	"github.com/unidisk/unidisk/internal/provider/providertest"
	"golang.org/x/oauth2"
)

// fakeDrive is Drive's resumable upload. It can keep only a part of a request,
// or lose its answer.
type fakeDrive struct {
	size     int
	got      []byte
	puts     int
	keep     map[int]int  // PUT with bytes, by number → how many it keeps
	lose     map[int]bool // PUT with bytes, by number: stored, then 503
	gone     bool
	deleted  bool
	location string
}

func (f *fakeDrive) ctx(t *testing.T) context.Context {
	provider.ChunkBackoff = func(int) time.Duration { return 0 }
	answer := func(r *http.Request, status int, body string, h http.Header) (*http.Response, error) {
		if h == nil {
			h = http.Header{}
		}
		return &http.Response{StatusCode: status, Status: http.StatusText(status), Request: r, Header: h, Body: io.NopCloser(strings.NewReader(body))}, nil
	}
	return context.WithValue(context.Background(), oauth2.HTTPClient, &http.Client{Transport: deleteTransport(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.Path, "token") {
			return answer(r, 200, `{"access_token":"at","token_type":"bearer","expires_in":3600}`, http.Header{"Content-Type": {"application/json"}})
		}
		var body []byte
		if r.Body != nil {
			body, _ = io.ReadAll(r.Body)
		}
		switch {
		case r.Method == http.MethodPost:
			if string(body) != `{"name":"é.bin"}` || r.Header.Get("X-Upload-Content-Length") != fmt.Sprint(f.size) {
				t.Errorf("start: %s, %v", body, r.Header)
			}
			return answer(r, 200, "", http.Header{"Location": {f.location}})
		case r.Method == http.MethodDelete:
			f.deleted = true
			return answer(r, 499, "", nil)
		case f.gone:
			return answer(r, 404, "", nil)
		}
		state := func() (*http.Response, error) {
			if len(f.got) == f.size {
				return answer(r, 200, `{"id":"DRIVE"}`, nil)
			}
			h := http.Header{}
			if len(f.got) > 0 {
				h.Set("Range", fmt.Sprintf("bytes=0-%d", len(f.got)-1))
			}
			return answer(r, 308, "", h)
		}
		cr := r.Header.Get("Content-Range")
		if cr == fmt.Sprintf("bytes */%d", f.size) {
			return state()
		}
		var a, b, total int
		if _, err := fmt.Sscanf(cr, "bytes %d-%d/%d", &a, &b, &total); err != nil || b-a+1 != len(body) || total != f.size {
			t.Errorf("Content-Range %q for %d bytes", cr, len(body))
		}
		if a != len(f.got) {
			return answer(r, 400, "", nil)
		}
		f.puts++
		if n, ok := f.keep[f.puts]; ok {
			body = body[:n]
		}
		f.got = append(f.got, body...)
		if f.lose[f.puts] {
			return answer(r, 503, "", nil)
		}
		return state()
	})})
}

const driveSession = "https://www.googleapis.com/upload/drive/v3/files?uploadType=resumable&upload_id=x"

func TestUploadInChunks(t *testing.T) {
	creds := map[string]string{"client_id": "c", "client_secret": "s", "refresh_token": "rt"}
	old, backoff := chunkUnit, provider.ChunkBackoff
	chunkUnit = 100
	t.Cleanup(func() { chunkUnit, provider.ChunkBackoff = old, backoff })
	data := make([]byte, 950)
	_, _ = rand.Read(data)
	p := New("id", "secret")

	// Every chunk's answer is lost once; one is kept in part, and one that
	// Drive answers with 503 was stored, like the last one.
	f := &fakeDrive{size: 950, location: driveSession, keep: map[int]int{2: 100}, lose: map[int]bool{1: true, 5: true}}
	id := providertest.SendAllTwice(f.ctx(t), t, p, creds, "é.bin", data, 250) // 300 is a multiple of 100
	if id != "DRIVE" || !bytes.Equal(f.got, data) {
		t.Fatalf("id %q, equal %v (%d of %d), %d requests", id, bytes.Equal(f.got, data), len(f.got), len(data), f.puts)
	}

	f = &fakeDrive{size: 950, location: driveSession, gone: true}
	if _, _, err := p.SendChunk(f.ctx(t), creds, driveSession, 0, 950, data[:300]); !errors.Is(err, provider.ErrUploadGone) {
		t.Errorf("a session that's gone: %v", err)
	}
	if err := p.AbortUpload(f.ctx(t), creds, driveSession); err != nil || !f.deleted {
		t.Errorf("abort: %v", err)
	}
	// The address gets the account's token.
	f.location = "https://googleapis.com.evil.example/x"
	if _, _, err := p.StartUpload(f.ctx(t), creds, "é.bin", 950, 300); err == nil {
		t.Error("another host's address was accepted")
	}
}
