package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/unidisk/unidisk/internal/store"
)

type requestJSON struct {
	ID         int64    `json:"id"`
	FolderID   *int64   `json:"folder_id"`
	FolderName string   `json:"folder_name"`
	Title      string   `json:"title"`
	URL        string   `json:"url"`
	Status     string   `json:"status"`
	Received   int64    `json:"received"`
	Waiting    int64    `json:"waiting"`
	Mine       bool     `json:"mine"`
	CreatedBy  string   `json:"created_by"`
	AllowedExt []string `json:"allowed_ext"`
	Review     bool     `json:"require_review"`
	MaxFiles   int64    `json:"max_files"`
}

// request makes an upload request for the Shared folder, and returns it with
// the path it's at.
func (e *matrixEnv) request(actor string, options map[string]any) (requestJSON, string) {
	e.t.Helper()
	body := map[string]any{"folder_id": e.item["shared"], "title": "Your documents"}
	for k, v := range options {
		body[k] = v
	}
	b, _ := json.Marshal(body)
	rec := e.as(actor, http.MethodPost, "/api/upload-requests", b, nil)
	if rec.Code != http.StatusCreated {
		e.t.Fatalf("%s makes a request: %d %s", actor, rec.Code, rec.Body)
	}
	q := decode[requestJSON](e.t, rec)
	return q, q.URL[strings.Index(q.URL, "/u/"):]
}

func (e *matrixEnv) requests(actor string) []requestJSON {
	e.t.Helper()
	return decode[[]requestJSON](e.t, e.as(actor, http.MethodGet, "/api/upload-requests", nil, nil))
}

func (e *matrixEnv) received(actor string, q requestJSON) []store.ReceivedFile {
	e.t.Helper()
	rec := e.as(actor, http.MethodGet, "/api/upload-requests/"+itoa(q.ID)+"/files", nil, nil)
	if rec.Code != 200 {
		e.t.Fatalf("%s lists the files: %d %s", actor, rec.Code, rec.Body)
	}
	return decode[[]store.ReceivedFile](e.t, rec)
}

func (e *matrixEnv) review(actor string, q requestJSON, body string) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.as(actor, http.MethodPost, "/api/upload-requests/"+itoa(q.ID)+"/review", []byte(body), nil)
}

// begin starts to send a file, as the page's script does.
func (v *visitor) begin(at, name string, size int, more ...string) *httptest.ResponseRecorder {
	b, _ := json.Marshal(map[string]any{"name": name, "size": size, "sender_name": strings.Join(more, "")})
	return v.do("POST", at+"/uploads", string(b), "Content-Type", "application/json", "Accept", "*/*")
}

func (v *visitor) part(at, id string, from int, body string, size int) *httptest.ResponseRecorder {
	return v.do("PUT", at+"/uploads/"+id, body, "Content-Range", fmt.Sprintf("bytes %d-%d/%d", from, from+len(body)-1, size), "Accept", "*/*")
}

// send sends a whole file.
func (v *visitor) send(at, name, content string) {
	v.e.t.Helper()
	rec := v.begin(at, name, len(content))
	if rec.Code != http.StatusCreated {
		v.e.t.Fatalf("begin %s: %d %s", name, rec.Code, rec.Body)
	}
	u := decode[sentView](v.e.t, rec)
	if rec := v.part(at, u.ID, 0, content, len(content)); rec.Code != 200 || decode[sentView](v.e.t, rec).Status != "completed" {
		v.e.t.Fatalf("send %s: %d %s", name, rec.Code, rec.Body)
	}
}

func (e *matrixEnv) inFolder(actor string, folder int64) string {
	e.t.Helper()
	var out []string
	for _, f := range decode[[]fileJSON](e.t, e.as(actor, http.MethodGet, "/api/files?sort=name&parent="+itoa(folder), nil, nil)) {
		out = append(out, f.Name)
	}
	return strings.Join(out, " ")
}

func TestUploadRequest(t *testing.T) {
	e := newMatrixEnv(t)
	e.prov.ChunkSize = 4
	q, at := e.request("owner", map[string]any{"message": "Please send <b>all</b> of them", "max_files": 5})
	if !q.Review || q.Status != "working" || q.FolderName != "Shared" || q.AllowedExt == nil {
		t.Errorf("made: %+v", q)
	}
	v := e.visitor("198.51.100.1")
	page := v.get(at)
	csp := page.Header().Get("Content-Security-Policy")
	if page.Code != 200 || !strings.Contains(page.Body.String(), "Your documents") || !strings.Contains(page.Body.String(), "&lt;b&gt;all") ||
		!strings.Contains(csp, "script-src 'sha256-") || !strings.Contains(csp, "connect-src 'self'") || !strings.Contains(csp, "default-src 'none'") {
		t.Errorf("page: %d %s", page.Code, csp)
	}
	if !strings.Contains(page.Body.String(), "<script>"+uploadJS+"</script>") {
		t.Error("the script isn't as its hash in the policy says")
	}
	if strings.Contains(page.Body.String(), "Shared") {
		t.Error("the page tells the folder's name")
	}

	rec := v.begin(at, "scan.pdf", 10, "Ana")
	u := decode[sentView](t, rec)
	if rec.Code != 201 || u.ChunkSize != 4 || u.Offset != 0 {
		t.Fatalf("begin: %d %s", rec.Code, rec.Body)
	}
	for _, secret := range []string{"parent", "folder", "file", "account", "created"} {
		if strings.Contains(rec.Body.String(), `"`+secret) {
			t.Errorf("visitors get %s: %s", secret, rec.Body)
		}
	}
	// A chunk that isn't stored tells nothing about why.
	e.prov.SendHook = func(int64) error { return errors.New("secret detail") }
	rec = v.part(at, u.ID, 0, "0123", 10)
	if got := decode[sentView](t, rec); rec.Code != 502 || got.Offset != 0 || got.Status != "active" || strings.Contains(rec.Body.String(), "provider") || got.Error == "" {
		t.Errorf("a failing provider: %d %s", rec.Code, rec.Body)
	}
	e.prov.SendHook = nil
	if rec := v.part(at, u.ID, 0, "0123", 10); rec.Code != 200 {
		t.Fatalf("first chunk: %d %s", rec.Code, rec.Body)
	}
	// It goes on elsewhere, as after a changed connection.
	v = e.visitor("203.0.113.9")
	if got := decode[sentView](t, v.get(at+"/uploads/"+u.ID, "Accept", "*/*")); got.Offset != 4 {
		t.Fatalf("where it is: %+v", got)
	}
	v.part(at, u.ID, 4, "4567", 10)
	if got := decode[sentView](t, v.part(at, u.ID, 8, "89", 10)); got.Status != "completed" {
		t.Fatalf("last chunk: %+v", got)
	}

	// It waits: nobody finds it among the files.
	if got := e.inFolder("owner", e.item["shared"]); got != "inside.txt" {
		t.Errorf("in the folder before the review: %s", got)
	}
	for _, target := range []string{"/api/files/search?q=scan", "/api/files/recent", "/api/transfers", "/api/trash"} {
		for _, actor := range []string{"owner", "admin"} {
			if b := e.as(actor, "GET", target, nil, nil).Body.String(); strings.Contains(b, "scan.pdf") {
				t.Errorf("%s: %s has a file that waits for review", actor, target)
			}
		}
	}
	files := e.received("owner", q)
	if len(files) != 1 || !files[0].Waiting || files[0].Sender.Name != "Ana" || files[0].SizeBytes != 10 || len(files[0].SHA256) != 64 {
		t.Fatalf("waiting: %+v", files)
	}
	waiting := func(actor string) string {
		return e.as(actor, "GET", "/api/upload-requests/waiting", nil, nil).Body.String()
	}
	if !strings.Contains(waiting("owner"), `"waiting":1`) || !strings.Contains(waiting("editUser"), `"waiting":0`) {
		t.Errorf("counts: %s %s", waiting("owner"), waiting("editUser"))
	}
	target := "/api/upload-requests/" + itoa(q.ID) + "/files/" + itoa(files[0].ID) + "/download"
	d := e.as("owner", "GET", target+"?inline=1", nil, nil)
	if d.Code != 200 || d.Body.String() != "0123456789" || !strings.HasPrefix(d.Header().Get("Content-Disposition"), "attachment") {
		t.Errorf("download: %d %q %v", d.Code, d.Body, d.Header())
	}

	v.send(at, "inside.txt", "new")
	v.send(at, "junk.exe", "xxxx")
	files = e.received("owner", q)
	id := map[string]int64{}
	for _, f := range files {
		id[f.Name] = f.ID
	}
	before := len(e.prov.Deletes())
	rec = e.review("owner", q, fmt.Sprintf(`{"accept":[%d,%d,%d],"reject":[%d]}`, id["scan.pdf"], id["inside.txt"], id["scan.pdf"], id["junk.exe"]))
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != `{"added":2,"rejected":1,"failed":0,"top_level":false}` {
		t.Errorf("review: %d %s", rec.Code, rec.Body)
	}
	if got := e.inFolder("editUser", e.item["shared"]); got != "inside (2).txt inside.txt scan.pdf" && got != "inside.txt inside (2).txt scan.pdf" {
		t.Errorf("in the folder: %s", got)
	}
	if n := len(e.prov.Deletes()) - before; n != 1 {
		t.Errorf("%d objects deleted, want the rejected one", n)
	}
	if d := e.as("owner", "GET", target, nil, nil); d.Code != 404 {
		t.Errorf("reviewed files are still at the review: %d", d.Code)
	}
	if got := e.requests("owner")[0]; got.Received != 3 || got.Waiting != 0 {
		t.Errorf("after the review: %+v", got)
	}
}

func TestUploadRequestWithoutReview(t *testing.T) {
	e := newMatrixEnv(t)
	q, at := e.request("editUser", map[string]any{"require_review": false})
	v := e.visitor("198.51.100.1")
	v.send(at, "inside.txt", "from outside")
	if got := e.inFolder("owner", e.item["shared"]); !strings.Contains(got, "inside (2).txt") || !strings.Contains(got, "inside.txt") {
		t.Errorf("in the folder: %s", got)
	}
	if files := e.received("editUser", q); len(files) != 1 || files[0].Waiting {
		t.Errorf("history: %+v", files)
	}
}

func TestUploadRequestLimits(t *testing.T) {
	e := newMatrixEnv(t)
	q, at := e.request("owner", map[string]any{"max_files": 2, "max_file_bytes": 10, "allowed_ext": []string{".PDF", "txt", "pdf"}})
	if strings.Join(q.AllowedExt, " ") != "pdf txt" {
		t.Errorf("extensions %v", q.AllowedExt)
	}
	v := e.visitor("198.51.100.1")
	for _, tc := range []struct {
		name string
		size int
		code int
	}{
		{"a.pdf", 11, 413},
		{"a.pdf", 0, 400},
		{"a.pdf", -1, 400},
		{"a.exe", 5, 415},
		{"pdf", 5, 415},
		{"a.pdf.exe", 5, 415},
		{"../a.pdf", 5, 400},
		{"a\n.pdf", 5, 400},
		{"exe.\u202efdp.pdf", 5, 400},
		{"", 5, 400},
	} {
		if rec := v.begin(at, tc.name, tc.size); rec.Code != tc.code {
			t.Errorf("%q with %d bytes: %d %s, want %d", tc.name, tc.size, rec.Code, rec.Body, tc.code)
		}
	}
	if n := e.prov.Sessions(); n != 0 {
		t.Errorf("the provider heard of %d refused files", n)
	}
	// Unfinished ones take their places, and give them back.
	first := decode[sentView](t, v.begin(at, "A.PDF", 4))
	second := decode[sentView](t, v.begin(at, "b.txt", 4))
	if rec := v.begin(at, "c.txt", 4); rec.Code != 410 {
		t.Errorf("a third: %d %s", rec.Code, rec.Body)
	}
	if rec := v.do("DELETE", at+"/uploads/"+second.ID, ""); rec.Code != 204 {
		t.Errorf("cancel: %d %s", rec.Code, rec.Body)
	}
	v.part(at, first.ID, 0, "aaaa", 4)
	v.send(at, "c.txt", "cccc")
	if rec := v.get(at); rec.Code != 410 {
		t.Errorf("the page once it's full: %d", rec.Code)
	}
	if got := e.requests("owner")[0]; got.Status != "full" {
		t.Errorf("status %s", got.Status)
	}
	// More are allowed again.
	if rec := e.as("owner", "PUT", "/api/upload-requests/"+itoa(q.ID), []byte(`{"max_files":3,"allowed_ext":[]}`), nil); rec.Code != 200 {
		t.Fatalf("change: %d %s", rec.Code, rec.Body)
	}
	v.send(at, "d.anything", "dddd")
}

// One visitor can't take all places without sending anything.
func TestUnfinishedSending(t *testing.T) {
	e := newMatrixEnv(t)
	_, at := e.request("owner", nil)
	v := e.visitor("198.51.100.1")
	for i := range 10 {
		if rec := v.begin(at, fmt.Sprintf("%d.txt", i), 5); rec.Code != 201 {
			t.Fatalf("%d: %d %s", i, rec.Code, rec.Body)
		}
	}
	if rec := v.begin(at, "one-more.txt", 5); rec.Code != 409 {
		t.Errorf("one more: %d %s", rec.Code, rec.Body)
	}
	if rec := e.visitor("198.51.100.2").begin(at, "other.txt", 5); rec.Code != 201 {
		t.Errorf("someone else: %d %s", rec.Code, rec.Body)
	}
	e.srv.limiter.admit(map[string]int{"send:198.51.100.3": 1})
	e.srv.limiter.keys["send:198.51.100.3"].n = maxStartsPerClient
	if rec := e.visitor("198.51.100.3").begin(at, "x.txt", 5); rec.Code != 429 || rec.Header().Get("Retry-After") == "" {
		t.Errorf("after too many: %d %s", rec.Code, rec.Body)
	}
}

// Many at a time can't get past the limit for one visitor, and what was begun at
// the provider for the others is given back.
func TestSendingAtOnce(t *testing.T) {
	e := newMatrixEnv(t)
	_, at := e.request("owner", nil)
	codes := make([]int, 30)
	var wg sync.WaitGroup
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i] = e.visitor("198.51.100.1").begin(at, fmt.Sprintf("%d.txt", i), 5).Code
		}()
	}
	wg.Wait()
	n := map[int]int{}
	for _, c := range codes {
		n[c]++
	}
	if n[201] != store.MaxUnfinishedPerVisitor || n[409] != len(codes)-store.MaxUnfinishedPerVisitor || e.prov.Sessions() != n[201] {
		t.Errorf("answers: %v, %d uploads at the provider", n, e.prov.Sessions())
	}
}

// Whose answer got lost begins again with the same key, which doesn't take a
// second place.
func TestBeginningAgain(t *testing.T) {
	e := newMatrixEnv(t)
	_, at := e.request("owner", map[string]any{"max_files": 1})
	begin := func(ip, key string) *httptest.ResponseRecorder {
		return e.visitor(ip).do("POST", at+"/uploads", `{"name":"a.txt","size":4,"key":"`+key+`"}`, "Content-Type", "application/json", "Accept", "*/*")
	}
	u := decode[sentView](t, begin("198.51.100.1", "one"))
	if r := begin("198.51.100.2", "one"); r.Code != 201 || decode[sentView](t, r).ID != u.ID || e.prov.Sessions() != 1 {
		t.Errorf("again, from another address: %d %s", r.Code, r.Body)
	}
	if r := begin("198.51.100.1", "two"); r.Code != 410 {
		t.Errorf("another file: %d %s", r.Code, r.Body)
	}
	if r := begin("198.51.100.1", strings.Repeat("x", 65)); r.Code != 400 {
		t.Errorf("a long key: %d", r.Code)
	}
	e.visitor("198.51.100.1").do("DELETE", at+"/uploads/"+u.ID, "", "Accept", "*/*")
	if r := begin("198.51.100.1", "one"); r.Code != 201 || decode[sentView](t, r).ID == u.ID {
		t.Errorf("after cancelling: %d %s", r.Code, r.Body)
	}
}

// Closing a request while the last part of a file is being stored.
func TestCloseWhileSending(t *testing.T) {
	e := newMatrixEnv(t)
	q, at := e.request("owner", nil)
	v := e.visitor("198.51.100.1")
	before := len(e.prov.Uploads())
	u := decode[sentView](t, v.begin(at, "a.txt", 4))
	e.prov.SendHook = func(int64) error {
		if r := e.as("owner", "DELETE", "/api/upload-requests/"+itoa(q.ID), nil, nil); r.Code != 204 {
			t.Errorf("close: %d", r.Code)
		}
		return nil
	}
	if r := v.part(at, u.ID, 0, "aaaa", 4); r.Code == 200 {
		t.Errorf("stored after all: %s", r.Body)
	}
	stored := e.prov.Uploads()[before:]
	if got := e.received("owner", q); len(got) != 0 || len(stored) != 1 || !slices.Equal(stored, e.prov.Deletes()) {
		t.Errorf("received %+v, stored %v, deleted %v", got, stored, e.prov.Deletes())
	}
}

// Disconnecting an account says how many files it loses, and they count as
// storage until then.
func TestWaitingOnAnAccount(t *testing.T) {
	e := newMatrixEnv(t)
	q, at := e.request("owner", nil)
	v := e.visitor("198.51.100.1")
	v.send(at, "a.txt", "aaaa")
	v.send(at, "b.txt", "bbbb")
	e.review("owner", q, fmt.Sprintf(`{"accept":[%d]}`, e.received("owner", q)[0].ID))
	accounts := decode[[]struct {
		ID           int64 `json:"id"`
		WaitingFiles int64 `json:"waiting_files"`
	}](t, e.as("admin", "GET", "/api/accounts", nil, nil))
	if len(accounts) != 1 || accounts[0].WaitingFiles != 1 {
		t.Fatalf("accounts: %+v", accounts)
	}
	ctx := context.Background()
	usage, err := e.store.UserUsage(ctx, store.Caller{UserID: e.ids["owner"]})
	if err != nil || usage.Waiting != (store.Totals{Files: 1, Bytes: 4}) {
		t.Errorf("usage: %+v %v", usage, err)
	}
	if c, err := e.store.PoolContent(ctx); err != nil || c.Waiting != usage.Waiting {
		t.Errorf("content: %+v %v", c, err)
	}
	if r := e.as("admin", "DELETE", "/api/accounts/"+itoa(accounts[0].ID), nil, nil); r.Code != 204 {
		t.Fatalf("disconnect: %d %s", r.Code, r.Body)
	}
	if got := e.received("owner", q); len(got) != 1 || got[0].Waiting {
		t.Errorf("the history: %+v", got)
	}
	if got := e.requests("owner"); len(got) != 1 || got[0].Waiting != 0 {
		t.Errorf("the request: %+v", got)
	}
}

func TestUploadRequestPassword(t *testing.T) {
	e := newMatrixEnv(t)
	q, at := e.request("owner", map[string]any{"password": "open sesame"})
	v := e.visitor("198.51.100.1")
	if r := v.get(at); r.Code != 401 || !strings.Contains(r.Body.String(), `type="password"`) || strings.Contains(r.Body.String(), "Your documents") {
		t.Errorf("without the password: %d", r.Code)
	}
	if r := v.begin(at, "a.txt", 4); r.Code != 401 {
		t.Errorf("sending without it: %d", r.Code)
	}
	if r := v.do("POST", at, "password=wrong"); r.Code != 401 || v.cookie != nil {
		t.Errorf("wrong: %d", r.Code)
	}
	if r := v.do("POST", at, "password=open+sesame"); r.Code != 303 || r.Header().Get("Location") != at || v.cookie == nil {
		t.Fatalf("right: %d %v", r.Code, r.Header())
	}
	v.send(at, "a.txt", "aaaa")
	u := decode[sentView](t, v.begin(at, "b.txt", 4))
	if r := e.visitor("198.51.100.2").part(at, u.ID, 0, "bbbb", 4); r.Code != 401 {
		t.Errorf("another visitor goes on without it: %d", r.Code)
	}
	e.as("owner", "PUT", "/api/upload-requests/"+itoa(q.ID), []byte(`{"password":"another one"}`), nil)
	if r := v.part(at, u.ID, 0, "bbbb", 4); r.Code != 401 {
		t.Errorf("after it changed: %d", r.Code)
	}
}

// A request works as long as its maker could upload to the folder themselves.
func TestUploadRequestsThatEnd(t *testing.T) {
	for name, end := range map[string]func(e *matrixEnv, q requestJSON){
		"closed": func(e *matrixEnv, q requestJSON) {
			if r := e.as("editUser", "DELETE", "/api/upload-requests/"+itoa(q.ID), nil, nil); r.Code != 204 {
				e.t.Errorf("close: %d", r.Code)
			}
		},
		"expired": func(e *matrixEnv, q requestJSON) {
			full, _ := e.store.UploadRequestByID(context.Background(), q.ID)
			at := time.Now().Add(-time.Minute)
			full.ExpiresAt = &at
			_ = e.store.ChangeUploadRequest(context.Background(), full)
		},
		"no longer shared": func(e *matrixEnv, q requestJSON) {
			e.as("owner", "PUT", "/api/files/"+itoa(e.item["shared"])+"/access", []byte(`{"entries":[]}`), nil)
			if level, _ := e.store.Access(context.Background(), store.Caller{UserID: e.ids["editUser"]}, e.item["shared"]); level != store.AccessNone {
				e.t.Fatalf("still shared: %v", level)
			}
		},
		"may not upload": func(e *matrixEnv, _ requestJSON) {
			viewer, _ := e.store.RoleByName(context.Background(), "Viewer")
			_ = e.store.SetUserRole(context.Background(), e.ids["editUser"], viewer.ID)
		},
		"folder deleted": func(e *matrixEnv, _ requestJSON) {
			e.as("owner", "DELETE", "/api/files/"+itoa(e.item["shared"]), nil, nil)
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newMatrixEnv(t)
			e.prov.ChunkSize = 4
			q, at := e.request("editUser", nil)
			v := e.visitor("198.51.100.1")
			u := decode[sentView](t, v.begin(at, "a.txt", 8))
			v.part(at, u.ID, 0, "aaaa", 8)
			end(e, q)
			for what, r := range map[string]*httptest.ResponseRecorder{
				"page": v.get(at), "a chunk": v.part(at, u.ID, 4, "bbbb", 8), "a file": v.begin(at, "b.txt", 4),
			} {
				if r.Code != 404 {
					t.Errorf("%s: %d %s", what, r.Code, r.Body)
				}
			}
			switch name {
			case "closed": // what it took up at the provider is freed
				e.srv.pool.WaitForUploads(context.Background())
				if n := e.prov.Sessions(); n != 0 {
					t.Errorf("%d uploads left", n)
				}
			case "expired": // the hourly cleanup does that
				if left, err := e.store.ExpiredUploads(context.Background(), time.Now()); err != nil || len(left) != 1 {
					t.Errorf("to clean up: %v %v", left, err)
				}
			}
			if name == "no longer shared" {
				if got := e.requests("editUser"); len(got) != 1 || got[0].Status != "unavailable" || got[0].FolderName != "" {
					t.Errorf("its maker sees %+v", got)
				}
			}
		})
	}
}

func TestManagingUploadRequests(t *testing.T) {
	e := newMatrixEnv(t)
	body := fmt.Sprintf(`{"folder_id":%d,"title":"x"}`, e.item["shared"])
	for actor, want := range map[string]int{"owner": 201, "editUser": 201, "admin": 201, "viewUser": 403, "stranger": 400, "viewerEdit": 403, "adminKey": 403} {
		if r := e.as(actor, "POST", "/api/upload-requests", []byte(body), nil); r.Code != want {
			t.Errorf("%s makes one: %d %s, want %d", actor, r.Code, r.Body, want)
		}
	}
	for _, bad := range []string{
		`{"title":"x"}`,
		fmt.Sprintf(`{"folder_id":%d,"title":"x"}`, e.item["inside"]),
		fmt.Sprintf(`{"folder_id":%d,"title":" "}`, e.item["shared"]),
		fmt.Sprintf(`{"folder_id":%d,"title":"x","max_files":0}`, e.item["shared"]),
		fmt.Sprintf(`{"folder_id":%d,"title":"x","max_file_bytes":-1}`, e.item["shared"]),
		fmt.Sprintf(`{"folder_id":%d,"title":"x","allowed_ext":["p df"]}`, e.item["shared"]),
		fmt.Sprintf(`{"folder_id":%d,"title":"x","password":"abc"}`, e.item["shared"]),
		fmt.Sprintf(`{"folder_id":%d,"title":"x","expires_in_hours":-1}`, e.item["shared"]),
	} {
		if r := e.as("owner", "POST", "/api/upload-requests", []byte(bad), nil); r.Code != 400 {
			t.Errorf("%s: %d", bad, r.Code)
		}
	}
	// The folder's owner and admins see all of them, others their own.
	for actor, want := range map[string]int{"owner": 3, "admin": 3, "editUser": 1, "viewUser": 0, "stranger": 0} {
		if got := e.requests(actor); len(got) != want {
			t.Errorf("%s sees %d, want %d", actor, len(got), want)
		}
	}
	var q requestJSON
	for _, r := range e.requests("owner") {
		if r.CreatedBy == "editUser@test.local" && !r.Mine {
			q = r
		}
	}
	if q.ID == 0 {
		t.Fatalf("whose they are isn't told: %+v", e.requests("owner"))
	}
	at := q.URL[strings.Index(q.URL, "/u/"):]
	e.visitor("198.51.100.1").send(at, "a.txt", "aaaa")
	file := e.received("owner", q)[0].ID
	path := "/api/upload-requests/" + itoa(q.ID)
	for _, actor := range []string{"stranger", "viewUser", "teamUser"} {
		for _, try := range [][2]string{{"PUT", path}, {"DELETE", path}, {"GET", path + "/files"}, {"GET", path + "/files/" + itoa(file) + "/download"}, {"POST", path + "/review"}} {
			if r := e.as(actor, try[0], try[1], []byte(fmt.Sprintf(`{"accept":[%d]}`, file)), nil); r.Code != 404 && r.Code != 400 {
				t.Errorf("%s: %s %s: %d", actor, try[0], try[1], r.Code)
			}
		}
	}
	// A file of one request isn't reached through another.
	other, _ := e.request("editUser", nil)
	if r := e.review("editUser", other, fmt.Sprintf(`{"reject":[%d],"accept":[%d]}`, file, file)); !strings.Contains(r.Body.String(), `"added":0,"rejected":0`) {
		t.Errorf("through another request: %d %s", r.Code, r.Body)
	}
	// The owner accepts what came for someone else's request.
	if r := e.review("owner", q, fmt.Sprintf(`{"accept":[%d]}`, file)); r.Code != 200 || !strings.Contains(e.inFolder("viewUser", e.item["shared"]), "a.txt") {
		t.Errorf("the folder's owner accepts: %d %s", r.Code, r.Body)
	}
}

// What waits is still there when the folder isn't.
func TestReviewWithoutTheFolder(t *testing.T) {
	e := newMatrixEnv(t)
	q, at := e.request("owner", nil)
	e.visitor("198.51.100.1").send(at, "a.txt", "aaaa")
	accept := fmt.Sprintf(`{"accept":[%d]}`, e.received("owner", q)[0].ID)
	e.as("owner", "DELETE", "/api/files/"+itoa(e.item["shared"]), nil, nil)
	if r := e.review("owner", q, accept); r.Code != 409 || !strings.Contains(r.Body.String(), "recycle bin") {
		t.Errorf("in the bin: %d %s", r.Code, r.Body)
	}
	e.as("owner", "DELETE", "/api/trash", nil, nil)
	if got := e.requests("owner"); len(got) != 1 || got[0].FolderID != nil || got[0].Status != "unavailable" || got[0].Waiting != 1 {
		t.Fatalf("without a folder: %+v", got)
	}
	if r := e.review("owner", q, accept); r.Code != 200 || !strings.Contains(r.Body.String(), `"top_level":true`) {
		t.Errorf("accept: %d %s", r.Code, r.Body)
	}
	if b := e.as("owner", "GET", "/api/files", nil, nil).Body.String(); !strings.Contains(b, "a.txt") {
		t.Errorf("at the top level: %s", b)
	}
}

// A provider that doesn't delete a rejected file leaves it waiting.
func TestRejectFails(t *testing.T) {
	e := newMatrixEnv(t)
	q, at := e.request("owner", nil)
	e.visitor("198.51.100.1").send(at, "a.txt", "aaaa")
	reject := fmt.Sprintf(`{"reject":[%d]}`, e.received("owner", q)[0].ID)
	e.prov.DeleteHook = func(string) error { return errors.New("down") }
	if r := e.review("owner", q, reject); !strings.Contains(r.Body.String(), `"rejected":0,"failed":1`) || len(e.received("owner", q)) != 1 {
		t.Errorf("a failing provider: %d %s", r.Code, r.Body)
	}
	e.prov.DeleteHook = nil
	if r := e.review("owner", q, reject); !strings.Contains(r.Body.String(), `"rejected":1`) || len(e.received("owner", q)) != 0 {
		t.Errorf("again: %d %s", r.Code, r.Body)
	}
}

// The uploads of visitors aren't reached as the maker's, nor through another
// request.
func TestSendingIsApart(t *testing.T) {
	e := newMatrixEnv(t)
	_, at := e.request("owner", nil)
	_, other := e.request("owner", nil)
	v := e.visitor("198.51.100.1")
	u := decode[sentView](t, v.begin(at, "a.txt", 4))
	own, _ := e.start("owner", map[string]any{"name": "own.txt", "size": 4})
	for what, code := range map[string]int{
		"another request":     v.get(other + "/uploads/" + u.ID).Code,
		"the maker's upload":  v.get(at + "/uploads/" + own.ID).Code,
		"the API":             e.code("owner", "GET", "/api/uploads/"+u.ID),
		"cancelling by API":   e.code("owner", "DELETE", "/api/uploads/"+u.ID),
		"cancelling as other": v.do("DELETE", other+"/uploads/"+u.ID, "").Code,
	} {
		if code != 404 {
			t.Errorf("%s: %d", what, code)
		}
	}
	if rec := v.part(at, u.ID, 0, "aaaa", 4); rec.Code != 200 {
		t.Errorf("it goes on: %d %s", rec.Code, rec.Body)
	}
}

// A scan doesn't index what waits for review.
func TestScanLeavesOutWhatWaits(t *testing.T) {
	e := newMatrixEnv(t)
	_, at := e.request("owner", nil)
	e.visitor("198.51.100.1").send(at, "waiting.txt", "aaaa")
	accounts, err := e.store.ListAccounts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if r := e.as("admin", "POST", "/api/accounts/"+itoa(accounts[0].ID)+"/scan", nil, nil); r.Code != http.StatusAccepted {
		t.Fatalf("scan: %d %s", r.Code, r.Body)
	}
	e.scanner.Wait()
	if !strings.Contains(strings.Join(e.prov.Tree(), " "), "waiting.txt") {
		t.Fatalf("the provider doesn't list it: %v", e.prov.Tree())
	}
	if b := e.as("admin", "GET", "/api/files/search?q=waiting", nil, nil).Body.String(); strings.Contains(b, "waiting.txt") {
		t.Errorf("indexed: %s", b)
	}
}
