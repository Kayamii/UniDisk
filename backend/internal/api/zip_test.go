package api

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/unidisk/unidisk/internal/store"
)

// unzip reads an archive: each path with its content.
func unzip(t *testing.T, b []byte) map[string]string {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(r) // checks the CRC, too
		if err != nil {
			t.Fatalf("%s: %v", f.Name, err)
		}
		if _, twice := out[f.Name]; twice {
			t.Errorf("%s is there twice", f.Name)
		}
		out[f.Name] = string(content)
	}
	return out
}

type zipAddress struct {
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
	Files     int       `json:"files"`
	SizeBytes int64     `json:"size_bytes"`
}

func TestZip(t *testing.T) {
	e := newMatrixEnv(t)
	shared := e.item["shared"]
	sub := e.folder("owner", &shared, "Sub")
	e.upload("owner", &sub, "deep ü.txt")
	path := "/api/files/" + itoa(shared) + "/zip"
	want := map[string]string{"Shared/": "", "Shared/inside.txt": "content of inside.txt", "Shared/Sub/": "", "Shared/Sub/deep ü.txt": "content of deep ü.txt"}

	// Who can open the folder can download all of it, and nobody else.
	for actor, code := range map[string]int{
		"owner": 200, "viewUser": 200, "editUser": 200, "teamUser": 200, "viewerEdit": 200, "admin": 200,
		"stranger": 404, "adminKey": 404, // a key without files.all sees what its user was given
	} {
		direct := e.as(actor, http.MethodGet, path, nil, nil)
		if direct.Code != code {
			t.Errorf("%s: %d, want %d", actor, direct.Code, code)
		}
		ask := e.as(actor, http.MethodPost, path, nil, nil)
		switch {
		case actor == "adminKey":
			if ask.Code != 403 {
				t.Errorf("an API key asks for an address: %d, want 403", ask.Code)
			}
		case code != 200:
			if ask.Code != code {
				t.Errorf("%s asks for an address: %d, want %d", actor, ask.Code, code)
			}
		default:
			a := decode[zipAddress](t, ask)
			if a.Files != 2 || a.SizeBytes != int64(len("content of inside.txt")+len("content of deep ü.txt")) || time.Until(a.ExpiresAt) > time.Hour {
				t.Errorf("%s: %+v", actor, a)
			}
			plain := httptest.NewRecorder() // as a browser does, without signing in
			e.handler.ServeHTTP(plain, httptest.NewRequest(http.MethodGet, a.URL, nil))
			for _, rec := range []*httptest.ResponseRecorder{direct, plain} {
				got := unzip(t, rec.Body.Bytes())
				if len(got) != len(want) {
					t.Errorf("%s: %q", actor, got)
				}
				for k, v := range want {
					if have, ok := got[k]; !ok || have != v {
						t.Errorf("%s: %s = %q, want %q", actor, k, have, v)
					}
				}
				if h := rec.Header(); h.Get("Content-Type") != "application/zip" || !strings.Contains(h.Get("Content-Disposition"), "Shared.zip") || h.Get("Content-Length") != "" {
					t.Errorf("headers %v", h)
				}
			}
		}
	}
	if c := e.code("owner", http.MethodPost, "/api/files/"+itoa(e.item["inside"])+"/zip"); c != 400 {
		t.Errorf("a file: %d, want 400", c)
	}

	// The address is for this folder, and ends with the access. Others don't work.
	a := decode[zipAddress](t, e.as("viewUser", http.MethodPost, path, nil, nil))
	token := strings.TrimPrefix(a.URL, "/api/zip/")
	get := func(target string) int {
		rec := httptest.NewRecorder()
		e.handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		return rec.Code
	}
	stream, _, _ := e.tokens.IssueStream(e.ids["viewUser"], shared)
	for _, bad := range []string{e.tok["viewUser"], stream, token + "x", "x"} {
		if c := get("/api/zip/" + bad); c != 404 {
			t.Errorf("another token: %d, want 404", c)
		}
	}
	if c := get("/api/stream/" + token); c != 404 {
		t.Errorf("playing with it: %d", c)
	}
	e.tok["zip"] = token
	if c := e.code("zip", http.MethodGet, "/api/files"); c != 401 {
		t.Errorf("signing in with it: %d", c)
	}
	if err := e.store.Unshare(context.Background(), shared, store.PrincipalUser, e.ids["viewUser"]); err != nil {
		t.Fatal(err)
	}
	if c := get(a.URL); c != 404 {
		t.Errorf("after the share ended: %d, want 404", c)
	}

	// Limits.
	set := func(body string, want int) {
		t.Helper()
		if rec := e.do(http.MethodPut, "/api/settings", []byte(body), nil); rec.Code != want {
			t.Fatalf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	for _, bad := range []string{`{"zip_max_files":0}`, `{"zip_max_files":100001}`, `{"zip_max_gb":0}`, `{"zip_max_gb":1001}`} {
		set(bad, 400)
	}
	set(`{"zip_max_files":2}`, 200)
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		if rec := e.as("owner", method, path, nil, nil); rec.Code != 413 || !strings.Contains(rec.Body.String(), "more than 2 files") {
			t.Errorf("%s with too many: %d %s", method, rec.Code, rec.Body)
		}
	}
	set(`{"zip_max_files":3,"zip_max_gb":1}`, 200)
	if c := e.code("owner", http.MethodGet, path); c != 200 {
		t.Errorf("as many as allowed: %d", c)
	}
	if _, err := e.store.CreateFile(context.Background(), &store.File{UserID: e.ids["owner"], ParentID: &sub, Name: "big", SizeBytes: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	set(`{"zip_max_files":100}`, 200)
	if rec := e.as("owner", http.MethodGet, path, nil, nil); rec.Code != 413 || !strings.Contains(rec.Body.String(), "more than 1 GB") {
		t.Errorf("too large: %d %s", rec.Code, rec.Body)
	}
}

// An archive on its way is listed under Transfers.
func TestZipIsListed(t *testing.T) {
	e := newMatrixEnv(t)
	req := httptest.NewRequest(http.MethodGet, "/api/files/"+itoa(e.item["shared"])+"/zip", nil)
	req.Header.Set("Authorization", "Bearer "+e.tok["owner"])
	var names []string
	w := &stopWriter{ResponseRecorder: httptest.NewRecorder(), during: func() {
		for _, d := range e.transfers("owner").Downloads {
			names = append(names, d.Name)
		}
	}}
	e.handler.ServeHTTP(w, req)
	if !slices.Equal(names, []string{"Shared.zip"}) || len(e.transfers("owner").Downloads) != 0 {
		t.Errorf("listed %v", names)
	}
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

// An archive that can't be finished doesn't look complete, and each user has a
// few at a time only. The address is only good for who asked for it.
func TestZipConnections(t *testing.T) {
	e := newMatrixEnv(t)
	ts := httptest.NewServer(e.handler)
	defer ts.Close()
	path := "/api/files/" + itoa(e.item["shared"]) + "/zip"
	get := func(target string) (int, error) {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+target, nil)
		req.Header.Set("Authorization", "Bearer "+e.tok["owner"])
		res, err := ts.Client().Do(req)
		if err != nil {
			return 0, err
		}
		defer func() { _ = res.Body.Close() }()
		_, err = io.Copy(io.Discard, res.Body)
		return res.StatusCode, err
	}
	if code, err := get(path); code != 200 || err != nil {
		t.Fatalf("%d %v", code, err)
	}
	started, goOn := make(chan bool, zipsAtOnce), make(chan bool)
	e.prov.ReadHook = func(_ string, body io.Reader) io.Reader {
		return io.MultiReader(readerFunc(func([]byte) (int, error) {
			started <- true
			<-goOn
			return 0, io.EOF
		}), body)
	}
	done := make(chan error, zipsAtOnce)
	for range zipsAtOnce {
		go func() { _, err := get(path); done <- err }()
		<-started
	}
	if code, _ := get(path); code != http.StatusTooManyRequests {
		t.Errorf("one more: %d, want 429", code)
	}
	if c := e.code("owner", http.MethodPost, path); c != http.StatusTooManyRequests {
		t.Errorf("an address for one more: %d, want 429", c)
	}
	close(goOn)
	for range zipsAtOnce {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	e.prov.ReadHook = nil

	// The client's request is over halfway: the handler has to end it abruptly.
	ctx, cancel := context.WithCancel(context.Background())
	e.prov.ReadHook = func(_ string, body io.Reader) io.Reader { cancel(); return body }
	req := httptest.NewRequest(http.MethodGet, path, nil).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+e.tok["owner"])
	func() {
		defer func() {
			if v := recover(); v != http.ErrAbortHandler { //nolint:errorlint // what net/http looks for
				t.Errorf("ended with %v, want ErrAbortHandler", v)
			}
		}()
		e.handler.ServeHTTP(httptest.NewRecorder(), req)
	}()
	e.prov.ReadHook = nil
	if n := e.srv.transfers.zipping(zipper(e.ids["owner"])); n != 0 || len(e.transfers("owner").Downloads) != 0 {
		t.Errorf("%d still count", n)
	}

	// The token's user: gone, or without the privilege.
	ask := func() string {
		return decode[zipAddress](t, e.as("editUser", http.MethodPost, path, nil, nil)).URL
	}
	plain := func(target string) int {
		rec := httptest.NewRecorder()
		e.handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		return rec.Code
	}
	a := ask()
	if c := plain(a); c != 200 {
		t.Fatal(c)
	}
	if _, err := e.store.DB().Exec(`UPDATE users SET must_change_password = 1 WHERE id = ?`, e.ids["editUser"]); err != nil {
		t.Fatal(err)
	}
	if c := plain(a); c != 404 {
		t.Errorf("has to change the password: %d, want 404", c)
	}
	role, err := e.store.CreateRole(context.Background(), "Looks only", []store.Privilege{store.PrivFilesView})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.DB().Exec(`UPDATE users SET must_change_password = 0, role_id = ? WHERE id = ?`, role.ID, e.ids["editUser"]); err != nil {
		t.Fatal(err)
	}
	if c := plain(a); c != 404 {
		t.Errorf("may not download any more: %d, want 404", c)
	}
	if _, err := e.store.DB().Exec(`DELETE FROM users WHERE id = ?`, e.ids["editUser"]); err != nil {
		t.Fatal(err)
	}
	if c := plain(a); c != 404 {
		t.Errorf("deleted: %d, want 404", c)
	}
}
