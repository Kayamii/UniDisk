package dropbox

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"golang.org/x/oauth2"
)

type deleteTransport func(*http.Request) (*http.Response, error)

func (f deleteTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// An object that's already gone counts as deleted; other failures don't.
func TestDelete(t *testing.T) {
	creds := map[string]string{"client_id": "c", "client_secret": "s", "refresh_token": "rt",
		"access_token": "at", "token_expiry": "2999-01-01T00:00:00Z"}
	for _, c := range []struct {
		name   string
		status int
		body   string
		ok     bool
	}{
		{"deleted", 200, `{}`, true},
		{"already gone", 409, `{"error_summary":"path_lookup/not_found/.."}`, true},
		{"refused", 409, `{"error_summary":"path_write/no_write_permission/."}`, false},
	} {
		ctx := context.WithValue(context.Background(), oauth2.HTTPClient, &http.Client{Transport: deleteTransport(func(r *http.Request) (*http.Response, error) {
			status, body := c.status, c.body
			if strings.Contains(r.URL.Path, "token") {
				status, body = 200, `{"access_token":"at","token_type":"bearer","expires_in":3600}`
			}
			return &http.Response{StatusCode: status, Status: http.StatusText(status), Request: r,
				Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
		})})
		if err := New("id", "secret").Delete(ctx, creds, "123"); (err == nil) != c.ok {
			t.Errorf("%s: err = %v, want ok %v", c.name, err, c.ok)
		}
	}
}
