package box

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

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func respondJSON(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Status: http.StatusText(status),
		Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}
}

var boxCreds = map[string]string{"refresh_token": "rt", "access_token": "at", "token_expiry": "2999-01-01T00:00:00Z"}

func TestListFolderMapsBoxItems(t *testing.T) {
	var got []*http.Request
	ctx := context.WithValue(context.Background(), oauth2.HTTPClient, &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
		got = append(got, r)
		if r.Method != http.MethodGet {
			t.Errorf("listing made a %s request", r.Method)
		}
		return respondJSON(200, `{"entries":[
			{"type":"folder","id":"11","name":"Docs","created_at":"2024-01-01T00:00:00Z"},
			{"type":"file","id":"22","name":"a.pdf","size":7,"content_modified_at":"2024-02-01T00:00:00Z"},
			{"type":"web_link","id":"33","name":"bookmark"},
			{"type":"file","id":"../44","name":"weird"}
		],"next_marker":"MARK2"}`), nil
	})})
	p := New("id", "secret")

	items, next, err := p.ListFolder(ctx, boxCreds, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(got[0].URL.Path, "/folders/0/items") || got[0].URL.Query().Get("usemarker") != "true" {
		t.Fatalf("root request = %s", got[0].URL)
	}
	if next != "MARK2" || len(items) != 2 {
		t.Fatalf("items = %+v next %q (web_link and non-numeric ids must be skipped)", items, next)
	}
	if items[0].ID != "d11" || !items[0].IsDir {
		t.Fatalf("folder = %+v (folders are keyed d<id>)", items[0])
	}
	if f := items[1]; f.ID != "22" || f.Size != 7 || !f.Downloadable || f.MimeType != "application/pdf" || f.ModifiedAt.IsZero() {
		t.Fatalf("file = %+v", f)
	}

	if _, _, err := p.ListFolder(ctx, boxCreds, "d11", "MARK2"); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(got[1].URL.Path, "/folders/11/items") || got[1].URL.Query().Get("marker") != "MARK2" {
		t.Fatalf("second request = %s", got[1].URL)
	}
}

func TestListFolderValidatesIDsAndNotFound(t *testing.T) {
	calls := 0
	ctx := context.WithValue(context.Background(), oauth2.HTTPClient, &http.Client{Transport: rtFunc(func(*http.Request) (*http.Response, error) {
		calls++
		return respondJSON(404, `{"code":"not_found"}`), nil
	})})
	p := New("id", "secret")
	for _, id := range []string{"11", "d", "d1/../2", "dabc"} {
		if _, _, err := p.ListFolder(ctx, boxCreds, id, ""); err == nil || errors.Is(err, provider.ErrFolderNotFound) {
			t.Errorf("folder id %q: err = %v, want a validation error", id, err)
		}
	}
	if calls != 0 {
		t.Fatalf("%d requests sent for invalid ids", calls)
	}
	if _, _, err := p.ListFolder(ctx, boxCreds, "d99", ""); !errors.Is(err, provider.ErrFolderNotFound) {
		t.Fatalf("404 = %v, want ErrFolderNotFound", err)
	}
}
