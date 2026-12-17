package dropbox

import (
	"context"
	"encoding/json"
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

type call struct {
	path string
	arg  map[string]any
}

func dropboxCtx(handle func(c call) *http.Response) (context.Context, *[]call) {
	var calls []call
	return context.WithValue(context.Background(), oauth2.HTTPClient, &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.Path, "/oauth2/token") {
			return respond(200, `{"access_token":"at","token_type":"bearer","expires_in":3600}`), nil
		}
		c := call{path: r.URL.Path}
		if r.Body != nil {
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &c.arg)
		}
		calls = append(calls, c)
		return handle(c), nil
	})}), &calls
}

var dbxCreds = map[string]string{"app_key": "k", "app_secret": "s", "refresh_token": "rt"}

func TestListFolderMapsDropboxEntries(t *testing.T) {
	ctx, calls := dropboxCtx(func(c call) *http.Response {
		if strings.HasSuffix(c.path, "/continue") {
			return respond(200, `{"entries":[],"cursor":"C2","has_more":false}`)
		}
		return respond(200, `{"entries":[
			{".tag":"folder","id":"id:F","name":"Docs"},
			{".tag":"file","id":"id:A","name":"a.png","size":3,"client_modified":"2024-01-02T03:04:05Z"},
			{".tag":"file","id":"id:P","name":"paper.paper","size":1,"is_downloadable":false},
			{".tag":"deleted","name":"gone.txt"}
		],"cursor":"C1","has_more":true}`)
	})
	p := New("", "")
	items, next, err := p.ListFolder(ctx, dbxCreds, "", "")
	if err != nil {
		t.Fatal(err)
	}
	first := (*calls)[0]
	if first.path != "/2/files/list_folder" || first.arg["path"] != "" || first.arg["recursive"] != false {
		t.Fatalf("first call = %+v", first)
	}
	if next != "C1" || len(items) != 3 {
		t.Fatalf("items = %+v next %q (deleted entries must be skipped)", items, next)
	}
	if f := items[1]; f.ID != "id:A" || f.MimeType != "image/png" || !f.Downloadable || f.ModifiedAt.IsZero() {
		t.Fatalf("file = %+v", f)
	}
	if items[2].Downloadable {
		t.Fatal("is_downloadable=false must be honoured")
	}

	if _, next, err = p.ListFolder(ctx, dbxCreds, "id:F", "C1"); err != nil || next != "" {
		t.Fatalf("continue: next %q, %v", next, err)
	}
	if c := (*calls)[1]; c.path != "/2/files/list_folder/continue" || c.arg["cursor"] != "C1" {
		t.Fatalf("continue call = %+v", c)
	}
	if _, _, err := p.ListFolder(ctx, dbxCreds, "/Some/Path", ""); err == nil {
		t.Fatal("a path (not an id) was accepted as a folder id")
	}
}

func TestListFolderNotFound(t *testing.T) {
	ctx, _ := dropboxCtx(func(call) *http.Response {
		return respond(409, `{"error_summary":"path/not_found/..","error":{".tag":"path","path":{".tag":"not_found"}}}`)
	})
	if _, _, err := New("", "").ListFolder(ctx, dbxCreds, "id:gone", ""); !errors.Is(err, provider.ErrFolderNotFound) {
		t.Fatalf("err = %v, want ErrFolderNotFound", err)
	}
}
