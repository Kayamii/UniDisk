package pcloud

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// A transport failure must not leak the access token, which pCloud requires
// as a query parameter, into the returned error.
func TestTransportErrorDoesNotLeakToken(t *testing.T) {
	// A server that is closed before use guarantees a connection error.
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	addr := srv.Listener.Addr().String()
	srv.Close()

	const secret = "super-secret-token-value"
	v := url.Values{}
	v.Set("access_token", secret)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet,
		"http://"+addr+"/userinfo?"+v.Encode(), nil)
	if err != nil {
		t.Fatal(err)
	}

	var out struct{}
	err = doJSON(req, &out)
	if err == nil {
		t.Fatal("expected a connection error")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error leaks the access token: %v", err)
	}
	if !strings.Contains(err.Error(), "/userinfo") {
		t.Fatalf("error lost useful context: %v", err)
	}
}

// roundTripFunc adapts a function to http.RoundTripper.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Upload must ask pCloud to rename on a name conflict; its default is to
// overwrite, which could clobber a file UniDisk never created.
func TestUploadNeverOverwritesExistingFile(t *testing.T) {
	var got *url.URL
	orig := http.DefaultClient.Transport
	http.DefaultClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		got = r.URL
		if r.Body != nil {
			_, _ = io.Copy(io.Discard, r.Body)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"result":0,"metadata":[{"fileid":77}]}`)),
		}, nil
	})
	t.Cleanup(func() { http.DefaultClient.Transport = orig })

	id, err := New("", "").Upload(context.Background(),
		map[string]string{"access_token": "tok"}, "report.pdf", 3, strings.NewReader("abc"))
	if err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if id != "77" {
		t.Fatalf("Upload returned id %q, want 77", id)
	}
	if got == nil || got.Path != "/uploadfile" {
		t.Fatalf("unexpected request URL %v", got)
	}
	if got.Query().Get("renameifexists") != "1" {
		t.Fatalf("renameifexists not set: %s", got.RawQuery)
	}
}

func TestRedactURLErrorPassesThroughOtherErrors(t *testing.T) {
	err := redactURLError(context.Canceled)
	if err != context.Canceled {
		t.Fatalf("non-url error was rewritten: %v", err)
	}
}
