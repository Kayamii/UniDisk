package pcloud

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

func TestListFolderMapsPCloudContents(t *testing.T) {
	var got []*http.Request
	body := `{"result":0,"metadata":{"contents":[
		{"isfolder":true,"folderid":5,"name":"Docs","created":"Thu, 21 Mar 2013 18:31:27 +0000"},
		{"isfolder":false,"fileid":77,"name":"a.mp3","size":9,"contenttype":"audio/mpeg","modified":"Fri, 22 Mar 2013 10:00:00 +0000"}
	]}}`
	ctx := context.WithValue(context.Background(), oauth2.HTTPClient, &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
		got = append(got, r)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
	})})
	p := New("id", "secret")
	creds := map[string]string{"access_token": "tok", "hostname": "eapi.pcloud.com"}

	items, next, err := p.ListFolder(ctx, creds, "", "")
	if err != nil {
		t.Fatal(err)
	}
	u := got[0].URL
	if u.Host != "eapi.pcloud.com" || u.Path != "/listfolder" || u.Query().Get("folderid") != "0" {
		t.Fatalf("request = %s", u.Redacted())
	}
	if next != "" || len(items) != 2 {
		t.Fatalf("items = %+v next %q", items, next)
	}
	if d := items[0]; d.ID != "d5" || !d.IsDir || d.CreatedAt.IsZero() {
		t.Fatalf("folder = %+v", d)
	}
	if f := items[1]; f.ID != "77" || f.Size != 9 || f.MimeType != "audio/mpeg" || !f.Downloadable || f.ModifiedAt.IsZero() {
		t.Fatalf("file = %+v", f)
	}

	if _, _, err := p.ListFolder(ctx, creds, "d5", ""); err != nil {
		t.Fatal(err)
	}
	if got[1].URL.Query().Get("folderid") != "5" {
		t.Fatalf("subfolder request = %s", got[1].URL.Redacted())
	}
	if _, _, err := p.ListFolder(ctx, creds, "5", ""); err == nil {
		t.Fatal("a folder id without the d prefix was accepted")
	}
}

func TestListFolderNotFound(t *testing.T) {
	ctx := context.WithValue(context.Background(), oauth2.HTTPClient, &http.Client{Transport: rtFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{},
			Body: io.NopCloser(strings.NewReader(`{"result":2005,"error":"Directory does not exist."}`))}, nil
	})})
	_, _, err := New("id", "secret").ListFolder(ctx, map[string]string{"access_token": "tok"}, "d404", "")
	if !errors.Is(err, provider.ErrFolderNotFound) {
		t.Fatalf("err = %v, want ErrFolderNotFound", err)
	}
}
