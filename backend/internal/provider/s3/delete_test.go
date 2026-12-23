package s3

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// An object that's already gone counts as deleted; other failures don't.
func TestDelete(t *testing.T) {
	for _, c := range []struct {
		name   string
		status int
		code   string
		ok     bool
	}{
		{"deleted", 204, "", true},
		{"already gone", 404, "NoSuchKey", true},
		{"wrong bucket", 404, "NoSuchBucket", false},
		{"refused", 403, "AccessDenied", false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(c.status)
			if c.code != "" {
				_, _ = w.Write([]byte("<Error><Code>" + c.code + "</Code></Error>"))
			}
		}))
		err := New().Delete(context.Background(), map[string]string{"access_key_id": "a", "secret_access_key": "s",
			"bucket": "b", "region": "us-east-1", "endpoint": srv.URL}, "k")
		srv.Close()
		if (err == nil) != c.ok {
			t.Errorf("%s: err = %v, want ok %v", c.name, err, c.ok)
		}
	}
}
