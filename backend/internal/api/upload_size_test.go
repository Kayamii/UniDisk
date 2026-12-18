package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// An upload without a Content-Length (chunked request) used to be recorded
// as 0 bytes; the size is now what actually streamed to the provider.
func TestUploadWithoutContentLengthRecordsRealSize(t *testing.T) {
	e := newDiscoveryEnv(t)
	body := strings.Repeat("x", 12345)
	req := httptest.NewRequest(http.MethodPost, "/api/files/upload", io.NopCloser(strings.NewReader(body)))
	req.ContentLength = -1 // as with Transfer-Encoding: chunked
	req.Header.Set("Authorization", "Bearer "+e.token)
	req.Header.Set("X-Filename", "streamed.txt")
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload: %d %s", rec.Code, rec.Body)
	}
	if f := decode[fileJSON](t, rec); f.SizeBytes != int64(len(body)) {
		t.Fatalf("recorded size = %d, want %d", f.SizeBytes, len(body))
	}
	if f := find(t, e.list(nil), "streamed.txt"); f.SizeBytes != int64(len(body)) {
		t.Fatalf("listed size = %d, want %d", f.SizeBytes, len(body))
	}
}
