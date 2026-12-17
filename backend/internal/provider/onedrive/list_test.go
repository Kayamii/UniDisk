package onedrive

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/unidisk/unidisk/internal/provider"
	"golang.org/x/oauth2"
)

func listCtx(t *testing.T, handle func(r *http.Request) *http.Response) (context.Context, *[]string) {
	t.Helper()
	var urls []string
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet {
			t.Errorf("listing made a %s request to %s", r.Method, r.URL)
		}
		urls = append(urls, r.URL.String())
		return handle(r), nil
	})
	return context.WithValue(context.Background(), oauth2.HTTPClient, &http.Client{Transport: rt}), &urls
}

var odCreds = map[string]string{"refresh_token": "rt", "access_token": "at", "token_expiry": "2999-01-01T00:00:00Z"}

func TestListFolderMapsItemsAndPages(t *testing.T) {
	next := graphBase + "/me/drive/root/children?$skiptoken=abc"
	ctx, urls := listCtx(t, func(r *http.Request) *http.Response {
		if strings.Contains(r.URL.RawQuery, "skiptoken") {
			return jsonResponse(`{"value":[{"id":"F2","name":"last.txt","size":1,"file":{}}]}`)
		}
		return jsonResponse(`{"value":[
			{"id":"D1","name":"Docs","folder":{"childCount":2},"createdDateTime":"2024-01-01T00:00:00Z"},
			{"id":"F1","name":"a.pdf","size":10,"file":{"mimeType":"application/pdf"},"lastModifiedDateTime":"2024-02-03T04:05:06Z"},
			{"id":"N1","name":"Notebook","size":5,"package":{"type":"oneNote"}},
			{"id":"S1","name":"Shared with me","remoteItem":{"id":"X"},"folder":{}}
		],"@odata.nextLink":"` + next + `"}`)
	})
	p := New("id", "secret")

	items, tok, err := p.ListFolder(ctx, odCreds, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix((*urls)[0], graphBase+"/me/drive/root/children?") {
		t.Fatalf("root listing URL = %s", (*urls)[0])
	}
	if tok != next || len(items) != 3 {
		t.Fatalf("page 1 = %d items, next %q (shortcuts to shared items must be skipped)", len(items), tok)
	}
	if d := items[0]; !d.IsDir || d.ID != "D1" || d.CreatedAt.IsZero() {
		t.Fatalf("folder = %+v", d)
	}
	if f := items[1]; f.IsDir || f.Size != 10 || f.MimeType != "application/pdf" || !f.Downloadable || f.ModifiedAt.IsZero() {
		t.Fatalf("file = %+v", f)
	}
	if n := items[2]; n.Downloadable {
		t.Fatal("a OneNote package must not be downloadable")
	}

	items, tok, err = p.ListFolder(ctx, odCreds, "", next)
	if err != nil || tok != "" || len(items) != 1 || (*urls)[1] != next {
		t.Fatalf("page 2 = %+v %q %v (url %s)", items, tok, err, (*urls)[1])
	}

	if _, _, err := p.ListFolder(ctx, odCreds, "D1", ""); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix((*urls)[2], graphBase+"/me/drive/items/D1/children?") {
		t.Fatalf("folder listing URL = %s", (*urls)[2])
	}
}

func TestListFolderRejectsForeignPageToken(t *testing.T) {
	ctx, urls := listCtx(t, func(*http.Request) *http.Response { return jsonResponse(`{"value":[]}`) })
	p := New("id", "secret")
	for _, tok := range []string{"https://evil.example/steal", "http://graph.microsoft.com/v1.0/x", graphBase + ".evil.example/x"} {
		if _, _, err := p.ListFolder(ctx, odCreds, "", tok); err == nil {
			t.Errorf("page token %q accepted", tok)
		}
	}
	if len(*urls) != 0 {
		t.Fatalf("requests were sent for rejected tokens: %v", *urls)
	}
}

func TestListFolderNotFound(t *testing.T) {
	ctx, _ := listCtx(t, func(*http.Request) *http.Response {
		r := jsonResponse(`{"error":{"code":"itemNotFound"}}`)
		r.StatusCode, r.Status = 404, "404 Not Found"
		return r
	})
	if _, _, err := New("id", "secret").ListFolder(ctx, odCreds, "GONE", ""); !errors.Is(err, provider.ErrFolderNotFound) {
		t.Fatalf("err = %v, want ErrFolderNotFound", err)
	}
}
