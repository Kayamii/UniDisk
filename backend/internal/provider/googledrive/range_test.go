package googledrive

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/unidisk/unidisk/internal/provider"
	"golang.org/x/oauth2"
)

// A part of a file is asked for with a Range header, a whole one without.
func TestDownloadRange(t *testing.T) {
	creds := map[string]string{"client_id": "c", "client_secret": "s", "refresh_token": "rt",
		"access_token": "at", "token_expiry": "2999-01-01T00:00:00Z"}
	var asked string
	size := 10
	ctx := context.WithValue(context.Background(), oauth2.HTTPClient, &http.Client{Transport: deleteTransport(func(r *http.Request) (*http.Response, error) {
		answer := func(status int, body string, h http.Header) (*http.Response, error) {
			return &http.Response{StatusCode: status, Status: http.StatusText(status), Request: r, Header: h, Body: io.NopCloser(strings.NewReader(body))}, nil
		}
		if strings.Contains(r.URL.Path, "token") {
			return answer(200, `{"access_token":"at","token_type":"bearer","expires_in":3600}`, http.Header{"Content-Type": {"application/json"}})
		}
		if strings.Contains(r.URL.Path, "getfilelink") {
			return answer(200, `{"result":0,"hosts":["files.example"],"path":"/f"}`, http.Header{"Content-Type": {"application/json"}})
		}
		asked = r.Header.Get("Range")
		switch {
		case asked == "":
			return answer(200, "0123456789", http.Header{})
		case size < 6:
			return answer(416, "", http.Header{"Content-Range": {"bytes */1"}})
		}
		return answer(206, "2345", http.Header{"Content-Range": {"bytes 2-5/10"}})
	})})
	p := New("id", "secret")
	read := func(rc io.ReadCloser, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rc.Close() }()
		b, _ := io.ReadAll(rc)
		return string(b)
	}
	if got := read(p.DownloadRange(ctx, creds, "123", 2, 4, 10)); got != "2345" || asked != "bytes=2-5" {
		t.Errorf("part = %q, asked for %q", got, asked)
	}
	if got := read(p.Download(ctx, creds, "123")); got != "0123456789" || asked != "" {
		t.Errorf("whole = %q, asked for %q", got, asked)
	}
	size = 1
	if _, err := p.DownloadRange(ctx, creds, "123", 2, 4, 10); !errors.Is(err, provider.ErrContentChanged) {
		t.Errorf("of a file that is smaller now: %v, want ErrContentChanged", err)
	}
}
