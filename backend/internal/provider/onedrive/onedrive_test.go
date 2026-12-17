package onedrive

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"golang.org/x/oauth2"
)

// roundTripFunc adapts a function to http.RoundTripper.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func jsonResponse(body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

// Upload must ask Graph to rename on a name conflict. Graph's default for a
// path-based PUT is to replace, which would overwrite a pre-existing file.
func TestUploadNeverReplacesExistingFile(t *testing.T) {
	var (
		mu     sync.Mutex
		upload *http.Request
	)
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.Host, "login.microsoftonline.com") {
			return jsonResponse(`{"access_token":"at","token_type":"Bearer","expires_in":3600}`), nil
		}
		mu.Lock()
		upload = r
		mu.Unlock()
		if r.Body != nil {
			_, _ = io.Copy(io.Discard, r.Body)
		}
		return jsonResponse(`{"id":"ITEM123"}`), nil
	})
	ctx := context.WithValue(context.Background(), oauth2.HTTPClient, &http.Client{Transport: rt})

	p := New("client", "secret")
	id, err := p.Upload(ctx, map[string]string{"refresh_token": "rt"}, "report.pdf", 3, strings.NewReader("abc"))
	if err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if id != "ITEM123" {
		t.Fatalf("Upload returned id %q, want ITEM123", id)
	}

	mu.Lock()
	defer mu.Unlock()
	if upload == nil {
		t.Fatal("no upload request was sent")
	}
	if upload.Method != http.MethodPut {
		t.Fatalf("method = %s, want PUT", upload.Method)
	}
	if got := upload.URL.Query().Get("@microsoft.graph.conflictBehavior"); got != "rename" {
		t.Fatalf("conflictBehavior = %q, want rename (URL %s)", got, upload.URL)
	}
}
