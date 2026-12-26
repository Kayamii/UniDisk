package s3

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/unidisk/unidisk/internal/provider"
)

func TestDownloadRange(t *testing.T) {
	content, ignore := []byte("0123456789"), false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ignore {
			r.Header.Del("Range")
		}
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(content))
	}))
	defer srv.Close()
	creds := map[string]string{"access_key_id": "a", "secret_access_key": "s", "bucket": "b", "region": "us-east-1", "endpoint": srv.URL}
	p := New()
	for _, ignore = range []bool{false, true} {
		rc, err := p.DownloadRange(context.Background(), creds, "k", 2, 4, 10)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(rc)
		_ = rc.Close()
		if string(b) != "2345" {
			t.Errorf("range ignored %v: %q, want 2345", ignore, b)
		}
	}
	ignore, content = false, content[:1]
	if _, err := p.DownloadRange(context.Background(), creds, "k", 2, 4, 10); !errors.Is(err, provider.ErrContentChanged) {
		t.Errorf("of an object that is smaller now: %v, want ErrContentChanged", err)
	}
}
