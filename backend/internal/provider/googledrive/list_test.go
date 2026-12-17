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

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func respond(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Status: http.StatusText(status),
		Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}
}

func driveCtx(t *testing.T, files func(r *http.Request) *http.Response) (context.Context, *[]*http.Request) {
	var got []*http.Request
	return context.WithValue(context.Background(), oauth2.HTTPClient, &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.Host, "oauth2.googleapis.com") {
			return respond(200, `{"access_token":"at","token_type":"Bearer","expires_in":3600}`), nil
		}
		if r.Method != http.MethodGet {
			t.Errorf("listing made a %s request to %s", r.Method, r.URL)
		}
		got = append(got, r)
		return files(r), nil
	})}), &got
}

var driveCreds = map[string]string{"client_id": "c", "client_secret": "s", "refresh_token": "rt"}

func TestListFolderMapsDriveFiles(t *testing.T) {
	ctx, got := driveCtx(t, func(*http.Request) *http.Response {
		return respond(200, `{"nextPageToken":"P2","files":[
			{"id":"fold1","name":"Docs","mimeType":"application/vnd.google-apps.folder"},
			{"id":"bin1","name":"a.pdf","mimeType":"application/pdf","size":"12","modifiedTime":"2024-05-06T07:08:09.000Z"},
			{"id":"doc1","name":"Notes","mimeType":"application/vnd.google-apps.document"}
		]}`)
	})
	p := New("", "")
	items, next, err := p.ListFolder(ctx, driveCreds, "", "")
	if err != nil {
		t.Fatal(err)
	}
	q := (*got)[0].URL.Query()
	if q.Get("q") != "'root' in parents and trashed = false" || q.Get("pageSize") != "1000" {
		t.Fatalf("query = %v", q)
	}
	if next != "P2" || len(items) != 3 {
		t.Fatalf("items = %+v next %q", items, next)
	}
	if d := items[0]; !d.IsDir || d.MimeType != "" || d.Downloadable {
		t.Fatalf("folder = %+v", d)
	}
	if f := items[1]; f.Size != 12 || !f.Downloadable || f.ModifiedAt.IsZero() {
		t.Fatalf("file = %+v", f)
	}
	if d := items[2]; d.Downloadable || d.IsDir {
		t.Fatalf("a native Google Doc must not be downloadable: %+v", d)
	}

	if _, _, err := p.ListFolder(ctx, driveCreds, "fold1", "P2"); err != nil {
		t.Fatal(err)
	}
	q = (*got)[1].URL.Query()
	if q.Get("q") != "'fold1' in parents and trashed = false" || q.Get("pageToken") != "P2" {
		t.Fatalf("second query = %v", q)
	}
}

func TestListFolderRejectsQueryInjection(t *testing.T) {
	ctx, got := driveCtx(t, func(*http.Request) *http.Response { return respond(200, `{"files":[]}`) })
	for _, id := range []string{"x' or '1'='1", "a b", "id\\'"} {
		if _, _, err := New("", "").ListFolder(ctx, driveCreds, id, ""); err == nil {
			t.Errorf("folder id %q accepted", id)
		}
	}
	if len(*got) != 0 {
		t.Fatalf("requests sent for invalid ids: %d", len(*got))
	}
}

func TestListFolderNotFound(t *testing.T) {
	ctx, _ := driveCtx(t, func(*http.Request) *http.Response {
		return respond(404, `{"error":{"code":404,"message":"File not found"}}`)
	})
	if _, _, err := New("", "").ListFolder(ctx, driveCreds, "gone", ""); !errors.Is(err, provider.ErrFolderNotFound) {
		t.Fatalf("err = %v, want ErrFolderNotFound", err)
	}
}
