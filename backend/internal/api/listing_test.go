package api

import (
	"net/http"
	"strings"
	"testing"
)

func TestListFilesOrderAndType(t *testing.T) {
	e := newMatrixEnv(t)
	dir := e.folder("owner", nil, "Dir")
	e.folder("owner", &dir, "zz")
	for _, name := range []string{"long-name-here.txt", "b.png", "c.txt"} { // the content holds the name
		e.upload("owner", &dir, name)
	}
	list := func(actor, params string) (int, string) {
		rec := e.as(actor, http.MethodGet, "/api/files?"+params, nil, nil)
		if rec.Code != http.StatusOK {
			return rec.Code, rec.Body.String()
		}
		var names []string
		for _, f := range decode[[]fileJSON](t, rec) {
			names = append(names, f.Name)
		}
		return rec.Code, strings.Join(names, " ")
	}
	in := "parent=" + itoa(dir)
	for params, want := range map[string]string{
		in:                            "zz b.png c.txt long-name-here.txt",
		in + "&order=desc":            "zz long-name-here.txt c.txt b.png",
		in + "&sort=size":             "zz long-name-here.txt b.png c.txt",
		in + "&sort=size&order=asc":   "zz b.png c.txt long-name-here.txt",
		in + "&sort=type":             "zz c.txt long-name-here.txt b.png",
		in + "&type=image":            "b.png",
		in + "&type=file&limit=2":     "b.png c.txt",
		"type=folder&sort=modified":   "Dir Shared",
		"type=document&sort=name":     "private.txt public.txt",
		"type=folder&order=desc&x=ok": "Shared Dir",
	} {
		if code, got := list("owner", params); code != http.StatusOK || got != want {
			t.Errorf("%s: %d %s, want %s", params, code, got, want)
		}
	}
	for _, params := range []string{"type=x", "sort=x", "order=x", "sort=name%3Bdrop", "sort=type&type=nope"} {
		if code, _ := list("owner", in+"&"+params); code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", params, code)
		}
	}
	if code, _ := list("stranger", in+"&sort=size"); code != http.StatusNotFound {
		t.Errorf("a stranger lists it sorted: %d", code)
	}
}
