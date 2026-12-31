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

// Only the answer that an object doesn't exist counts as one that's missing.
func TestStat(t *testing.T) {
	creds := map[string]string{"client_id": "c", "client_secret": "s", "refresh_token": "rt",
		"access_token": "at", "token_expiry": "2999-01-01T00:00:00Z"}
	for _, c := range []struct {
		name    string
		status  int
		body    string
		want    provider.ObjectInfo
		missing bool
	}{
		{"there", 200, `{"size":"5","md5Checksum":"abc"}`, provider.ObjectInfo{Size: 5, Hash: "md5:abc"}, false},
		{"in the bin", 200, `{"size":"5","md5Checksum":"abc","trashed":true}`, provider.ObjectInfo{}, true},
		{"gone", 404, `{"error":{"code":404}}`, provider.ObjectInfo{}, true},
		{"refused", 403, `{"error":{"code":403}}`, provider.ObjectInfo{}, false},
	} {
		ctx := context.WithValue(context.Background(), oauth2.HTTPClient, &http.Client{Transport: deleteTransport(func(r *http.Request) (*http.Response, error) {
			status, body := c.status, c.body
			if strings.Contains(r.URL.Path, "token") {
				status, body = 200, `{"access_token":"at","token_type":"bearer","expires_in":3600}`
			} else if r.Method != http.MethodGet && !strings.Contains(r.URL.Path, "get_metadata") {
				t.Errorf("%s: %s %s", c.name, r.Method, r.URL.Path)
			}
			return &http.Response{StatusCode: status, Status: http.StatusText(status), Request: r,
				Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
		})})
		got, err := New("id", "secret").Stat(ctx, creds, "123")
		if got != c.want || errors.Is(err, provider.ErrObjectNotFound) != c.missing || (err == nil) != (c.want.Size > 0) {
			t.Errorf("%s: %+v, %v", c.name, got, err)
		}
	}
}
