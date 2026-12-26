package api

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/unidisk/unidisk/internal/store"
)

// visitor uses a public link without an account, as a browser does.
type visitor struct {
	e      *matrixEnv
	addr   string
	cookie *http.Cookie            // for a password
	resume map[string]*http.Cookie // for downloads that began
}

func (v *visitor) do(method, target, form string, header ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(form))
	req.RemoteAddr = v.addr + ":4000"
	req.Header.Set("Accept", "text/html,*/*")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Linux; Android 15) Mobile")
	if form != "" {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	// Browsers send a cookie only below its path.
	for _, c := range append(slices.Collect(maps.Values(v.resume)), v.cookie) {
		if c != nil && (req.URL.Path == c.Path || strings.HasPrefix(req.URL.Path, c.Path+"/")) {
			req.AddCookie(c)
		}
	}
	rec := httptest.NewRecorder()
	v.e.handler.ServeHTTP(rec, req)
	for _, c := range rec.Result().Cookies() {
		if c.Name == linkCookie {
			v.cookie = c
		} else {
			v.resume[c.Name] = c
		}
	}
	return rec
}

func (v *visitor) get(target string, header ...string) *httptest.ResponseRecorder {
	return v.do(http.MethodGet, target, "", header...)
}

func (e *matrixEnv) visitor(addr string) *visitor {
	return &visitor{e: e, addr: addr, resume: map[string]*http.Cookie{}}
}

// link makes a public link, and returns it with the path it's at.
func (e *matrixEnv) link(actor string, item int64, options map[string]any) (presignedResponse, string) {
	e.t.Helper()
	body := map[string]any{"file_id": item}
	for k, v := range options {
		body[k] = v
	}
	b, _ := json.Marshal(body)
	rec := e.as(actor, http.MethodPost, "/api/presigned", b, nil)
	if rec.Code != http.StatusCreated {
		e.t.Fatalf("%s makes a link: %d %s", actor, rec.Code, rec.Body)
	}
	l := decode[presignedResponse](e.t, rec)
	return l, "/s/" + l.Token
}

func (e *matrixEnv) change(actor string, link int64, options string) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.as(actor, http.MethodPut, "/api/presigned/"+itoa(link), []byte(options), nil)
}

// A link without options is what it was before v1.8.0: the download itself.
func TestPlainLinkIsTheDownload(t *testing.T) {
	e := newMatrixEnv(t)
	_, at := e.link("owner", e.item["inside"], nil)
	r := e.visitor("198.51.100.1").get(at)
	if r.Code != 200 || r.Body.String() != "content of inside.txt" || !strings.HasPrefix(r.Header().Get("Content-Disposition"), "attachment") {
		t.Errorf("%d %q %v", r.Code, r.Body, r.Header())
	}
	r = e.visitor("198.51.100.1").get("/s/nothing", "Accept", "*/*")
	if r.Code != 404 || !strings.HasPrefix(r.Header().Get("Content-Type"), "application/json") {
		t.Errorf("a program with a wrong link: %d %v", r.Code, r.Header())
	}
}

func TestLinkPassword(t *testing.T) {
	e := newMatrixEnv(t)
	l, at := e.link("owner", e.item["inside"], map[string]any{"password": "open sesame"})
	other, otherAt := e.link("owner", e.item["public"], map[string]any{"password": "open sesame"})
	if !l.HasPassword || strings.Contains(e.as("owner", "GET", "/api/presigned", nil, nil).Body.String(), "$2a$") {
		t.Errorf("has_password = %v, or the list has the hash", l.HasPassword)
	}
	secret := []string{"inside", "content of", "21 B"}
	v := e.visitor("198.51.100.1")
	for _, target := range []string{at, at + "?download=1", at + "/f/" + itoa(e.item["inside"]), at + "/zip"} {
		r := v.get(target)
		if r.Code != 401 || !strings.Contains(r.Body.String(), `type="password"`) {
			t.Errorf("%s without the password: %d", target, r.Code)
		}
		for _, s := range secret {
			if strings.Contains(r.Body.String(), s) {
				t.Errorf("%s tells %q without the password", target, s)
			}
		}
	}
	if r := v.get(at, "Accept", "*/*"); r.Code != 401 || !strings.Contains(r.Body.String(), "password") {
		t.Errorf("a program: %d %s", r.Code, r.Body)
	}
	if r := v.do("POST", at, "password=wrong"); r.Code != 401 || v.cookie != nil {
		t.Errorf("wrong password: %d, cookie %v", r.Code, v.cookie)
	}
	r := v.do("POST", at, "password="+url.QueryEscape("open sesame"))
	if r.Code != 303 || r.Header().Get("Location") != at || v.cookie == nil {
		t.Fatalf("right password: %d %v", r.Code, r.Header())
	}
	if c := v.cookie; c.Path != at || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.MaxAge > 24*3600 {
		t.Errorf("cookie %+v", c)
	}
	if r := v.get(at); r.Code != 200 || !strings.Contains(r.Body.String(), "inside.txt") || !strings.Contains(r.Body.String(), "?download=1") {
		t.Errorf("page: %d %s", r.Code, r.Body)
	}
	if r := v.get(at + "?download=1"); r.Code != 200 || r.Body.String() != "content of inside.txt" {
		t.Errorf("download: %d %q", r.Code, r.Body)
	}

	// The cookie is for this link and this password only.
	forged := &visitor{e: e, addr: v.addr, resume: map[string]*http.Cookie{}, cookie: &http.Cookie{Name: linkCookie, Value: v.cookie.Value, Path: otherAt}}
	if r := forged.get(otherAt); r.Code != 401 {
		t.Errorf("another link with the same password: %d", r.Code)
	}
	forged.cookie.Value = e.srv.tokens.SignLink(other.ID, "", time.Now().Add(time.Hour))
	if r := forged.get(otherAt); r.Code != 401 {
		t.Errorf("signed for no password: %d", r.Code)
	}
	if e.srv.tokens.CheckLink(e.srv.tokens.SignLink(1, "h", time.Now().Add(-time.Second)), 1, "h") {
		t.Error("an old cookie is still good")
	}
	if r := e.change("owner", l.ID, `{"password":"another one"}`); r.Code != 200 {
		t.Fatalf("change: %d %s", r.Code, r.Body)
	}
	if r := v.get(at + "?download=1"); r.Code != 401 {
		t.Errorf("after the password changed: %d", r.Code)
	}
	if r := e.change("owner", l.ID, `{"password":""}`); r.Code != 200 || decode[presignedResponse](t, r).HasPassword {
		t.Fatalf("remove: %d %s", r.Code, r.Body)
	}
	if r := v.get(at); r.Code != 200 || r.Body.String() != "content of inside.txt" {
		t.Errorf("without a password any more: %d %q", r.Code, r.Body)
	}
}

func TestGuessingLinkPasswords(t *testing.T) {
	e := newMatrixEnv(t)
	l, at := e.link("owner", e.item["inside"], map[string]any{"password": "open sesame"})
	v := e.visitor("198.51.100.1")
	for i := range maxFailsPerKey {
		if r := v.do("POST", at, "password=guess"); r.Code != 401 {
			t.Fatalf("guess %d: %d", i+1, r.Code)
		}
	}
	r := v.do("POST", at, "password=open+sesame")
	if r.Code != 429 || r.Header().Get(retryAfterHeader) == "" || v.cookie != nil {
		t.Errorf("one more, and right: %d %v", r.Code, r.Header())
	}
	// Someone else isn't kept out, until it's many addresses together.
	if r := e.visitor("198.51.100.2").do("POST", at, "password=open+sesame"); r.Code != 303 {
		t.Errorf("another visitor: %d", r.Code)
	}
	// Counted here without checking them: bcrypt takes its time.
	for i := maxFailsPerKey + 1; i < maxFailsPerLink; i++ {
		e.srv.limiter.admit(map[string]int{"link:" + itoa(l.ID): maxFailsPerLink})
	}
	if r := e.visitor("192.0.2.1").do("POST", at, "password=guess"); r.Code != 401 {
		t.Fatalf("guess %d: %d", maxFailsPerLink, r.Code)
	}
	if r := e.visitor("192.0.2.2").do("POST", at, "password=open+sesame"); r.Code != 429 {
		t.Errorf("after %d wrong ones from everywhere: %d", maxFailsPerLink, r.Code)
	}
}

func TestLinkDownloadLimit(t *testing.T) {
	e := newMatrixEnv(t)
	l, at := e.link("owner", e.item["inside"], map[string]any{"max_downloads": 2})
	a, b := e.visitor("198.51.100.1"), e.visitor("198.51.100.2")
	// Looking doesn't count: not the page, nor HEAD.
	for range 5 {
		if r := a.get(at); r.Code != 200 || strings.Contains(r.Body.String(), "content of") {
			t.Fatalf("page: %d %s", r.Code, r.Body)
		}
		a.do(http.MethodHead, at+"?download=1", "")
	}
	// Leaving out the first byte is no way around the limit.
	if r := a.get(at+"?download=1", "Range", "bytes=1-"); r.Code != 206 {
		t.Fatalf("first, from the second byte on: %d", r.Code)
	}
	if r := b.get(at + "?download=1"); r.Code != 200 {
		t.Fatalf("second: %d", r.Code)
	}
	for _, v := range []*visitor{a, b, e.visitor("198.51.100.3")} {
		for _, target := range []string{at, at + "?download=1"} {
			if r := v.get(target); r.Code != 410 {
				t.Errorf("%s: third download at %s: %d, want 410", v.addr, target, r.Code)
			}
		}
	}
	// Who began may fetch the rest of it, and nobody else.
	if r := b.get(at+"?download=1", "Range", "bytes=8-9"); r.Code != 206 || r.Body.String() != "of" {
		t.Errorf("going on: %d %q", r.Code, r.Body)
	}
	// Not somebody else at the same address either, nor for another file or link.
	if r := e.visitor(b.addr).get(at+"?download=1", "Range", "bytes=8-9"); r.Code != 410 {
		t.Errorf("a stranger's part: %d, want 410", r.Code)
	}
	forged := e.visitor(b.addr)
	name := resumeCookie + itoa(e.item["inside"])
	for _, value := range []string{
		"", "x", e.srv.tokens.SignLink(l.ID, name, time.Now().Add(-time.Second)), e.srv.tokens.SignLink(l.ID+1, name, time.Now().Add(time.Hour)),
		e.srv.tokens.SignLink(l.ID, resumeCookie+"1", time.Now().Add(time.Hour)), e.srv.tokens.SignLink(l.ID, "", time.Now().Add(time.Hour)),
	} {
		forged.resume[name] = &http.Cookie{Name: name, Value: value, Path: at}
		if r := forged.get(at+"?download=1", "Range", "bytes=8-9"); r.Code != 410 {
			t.Errorf("a forged cookie %q: %d, want 410", value, r.Code)
		}
	}
	list := decode[[]presignedResponse](t, e.as("owner", "GET", "/api/presigned", nil, nil))
	if len(list) != 1 || list[0].Downloads != 2 || list[0].Status != "used_up" || list[0].Visitors != 2 || list[0].LastUsedAt == nil {
		t.Errorf("list: %+v", list)
	}
	// More downloads make it work again.
	if r := e.change("owner", l.ID, `{"max_downloads":3}`); decode[presignedResponse](t, r).Status != "working" {
		t.Errorf("raised: %s", r.Body)
	}
	if r := a.get(at + "?download=1"); r.Code != 200 {
		t.Errorf("after raising the limit: %d", r.Code)
	}
	if r := e.change("owner", l.ID, `{"max_downloads":0}`); decode[presignedResponse](t, r).MaxDownloads != nil {
		t.Errorf("no limit: %s", r.Body)
	}
}

// Two at the same moment can't both have the last download.
func TestLastDownloadOnlyOnce(t *testing.T) {
	e := newMatrixEnv(t)
	_, at := e.link("owner", e.item["inside"], map[string]any{"max_downloads": 1})
	const n = 8
	codes := make(chan int, n)
	for i := range n {
		go func() { codes <- e.visitor("198.51.100." + itoa(int64(i+1))).get(at + "?download=1").Code }()
	}
	got := map[int]int{}
	for range n {
		got[<-codes]++
	}
	if got[200] != 1 || got[410] != n-1 {
		t.Errorf("answers %v, want one 200 and the others 410", got)
	}
}

func TestFolderLink(t *testing.T) {
	e := newMatrixEnv(t)
	shared := e.item["shared"]
	sub := e.folder("owner", &shared, "Sub <b>")
	deep := e.upload("owner", &sub, `<script>alert(1)".txt`)
	l, at := e.link("viewUser", shared, map[string]any{"expires_in_hours": 24, "label": " For Ada "})
	if !l.IsDir || l.Label != "For Ada" || l.ExpiresAt == nil {
		t.Errorf("link %+v", l)
	}
	v := e.visitor("198.51.100.1")
	r := v.get(at)
	page := r.Body.String()
	for _, want := range []string{"Shared", "inside.txt", "21 B", "Sub &lt;b&gt;", at + "/f/" + itoa(sub), at + "/zip?folder=" + itoa(shared), "Available until"} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	for _, secret := range []string{"For Ada", "viewUser", "owner@"} {
		if strings.Contains(page, secret) {
			t.Errorf("the page tells %q", secret)
		}
	}
	h := r.Header()
	csp := h.Get("Content-Security-Policy")
	if r.Code != 200 || !strings.Contains(csp, "default-src 'none'") || strings.Contains(csp, "unsafe") || h.Get("Referrer-Policy") != "no-referrer" ||
		h.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(h.Get("Cache-Control"), "no-store") || !strings.Contains(h.Get("X-Robots-Tag"), "noindex") {
		t.Errorf("%d, headers %v", r.Code, h)
	}
	r = v.get(at + "/f/" + itoa(sub))
	if page = r.Body.String(); r.Code != 200 || strings.Contains(page, "<script") || !strings.Contains(page, "&lt;script&gt;") || !strings.Contains(page, `href="`+at+`"`) {
		t.Errorf("the folder in it: %d %s", r.Code, page)
	}
	if r = v.get(at + "/f/" + itoa(deep)); r.Code != 200 || !strings.HasPrefix(r.Body.String(), "content of <script>") || !strings.HasPrefix(r.Header().Get("Content-Disposition"), "attachment") {
		t.Errorf("a file in it: %d %q %v", r.Code, r.Body, r.Header())
	}
	if r = v.get(at + "/zip"); r.Code != 200 || len(unzip(t, r.Body.Bytes())) != 4 {
		t.Errorf("all of it: %d", r.Code)
	}
	if r = v.get(at + "/zip?folder=" + itoa(sub)); r.Code != 200 || len(unzip(t, r.Body.Bytes())) != 2 {
		t.Errorf("the folder in it as a ZIP: %d", r.Code)
	}

	// Nothing else, whoever owns it. A link to a file leads to that file only.
	_, file := e.link("owner", e.item["inside"], nil)
	for _, target := range []string{
		at + "/f/" + itoa(e.item["private"]), at + "/f/" + itoa(e.item["public"]), at + "/f/999999", at + "/f/x", at + "/f/-1",
		at + "/zip?folder=" + itoa(e.item["private"]), at + "/zip?folder=0", file + "/f/" + itoa(e.item["inside"]), file + "/zip",
	} {
		if r := v.get(target); r.Code != 404 {
			t.Errorf("%s: %d, want 404", target, r.Code)
		}
	}
	// In the bin, or moved out: gone.
	if c := e.code("owner", "DELETE", "/api/files/"+itoa(deep)); c != 204 {
		t.Fatal(c)
	}
	if r := v.get(at + "/f/" + itoa(deep)); r.Code != 404 {
		t.Errorf("a deleted file: %d", r.Code)
	}

	// What was used is in the history: one visit, and three downloads.
	list := decode[[]presignedResponse](t, e.as("viewUser", "GET", "/api/presigned", nil, nil))
	if len(list) != 1 || list[0].Downloads != 3 || list[0].Visitors != 1 {
		t.Errorf("list %+v", list)
	}
	var events []struct {
		Kind, Client, Name string
		Visitor            int
	}
	raw := e.as("viewUser", "GET", "/api/presigned/"+itoa(l.ID)+"/activity", nil, nil)
	_ = json.Unmarshal(raw.Body.Bytes(), &events)
	if len(events) != 4 || events[3].Kind != "opened" || events[0].Name != "Sub <b>.zip" || events[0].Kind != "downloaded" || events[0].Client != "phone" || events[0].Visitor != 1 {
		t.Errorf("activity %+v", events)
	}
	if strings.Contains(raw.Body.String(), "198.51.100") {
		t.Error("the activity has the visitor's address")
	}

	// Revoked: at once, everywhere.
	if c := e.code("viewUser", "DELETE", "/api/presigned/"+itoa(l.ID)); c != 204 {
		t.Fatalf("revoke: %d", c)
	}
	for _, target := range []string{at, at + "/f/" + itoa(sub), at + "/f/" + itoa(e.item["inside"]), at + "/zip"} {
		if r := v.get(target); r.Code != 404 {
			t.Errorf("%s after it was revoked: %d", target, r.Code)
		}
	}
	list = decode[[]presignedResponse](t, e.as("viewUser", "GET", "/api/presigned", nil, nil))
	if len(list) != 1 || list[0].Status != "revoked" {
		t.Errorf("a revoked link in the list: %+v", list)
	}
	if r := e.change("viewUser", l.ID, `{"label":"x"}`); r.Code != 409 {
		t.Errorf("changing a revoked link: %d", r.Code)
	}
}

func TestExpiredLink(t *testing.T) {
	e := newMatrixEnv(t)
	past := time.Now().Add(-time.Minute)
	l, err := e.store.CreatePresignedURL(context.Background(), &store.PresignedURL{Token: "old", FileID: e.item["shared"], CreatedBy: e.ids["owner"], ExpiresAt: &past})
	if err != nil {
		t.Fatal(err)
	}
	if r := e.visitor("198.51.100.1").get("/s/old"); r.Code != 404 || !strings.Contains(r.Body.String(), "expired</h1>") || !strings.Contains(r.Body.String(), "Ask whoever") {
		t.Errorf("%d %s", r.Code, r.Body)
	}
	if r := e.change("owner", l.ID, `{"expires_in_hours":1}`); r.Code != 200 || decode[presignedResponse](t, r).Status != "working" {
		t.Errorf("extended: %d %s", r.Code, r.Body)
	}
	if r := e.visitor("198.51.100.1").get("/s/old"); r.Code != 200 {
		t.Errorf("after it was extended: %d", r.Code)
	}
	if r := e.change("owner", l.ID, `{"expires_in_hours":0}`); decode[presignedResponse](t, r).ExpiresAt != nil {
		t.Errorf("never: %s", r.Body)
	}
}

func TestLinkOptionsAreChecked(t *testing.T) {
	e := newMatrixEnv(t)
	l, _ := e.link("owner", e.item["inside"], nil)
	for _, bad := range []string{
		`"password":"abc"`, `"password":"` + strings.Repeat("x", 73) + `"`, `"max_downloads":-1`, `"max_downloads":1000001`,
		`"expires_in_hours":-1`, `"expires_in_hours":100000`, `"label":"` + strings.Repeat("é", 101) + `"`,
	} {
		if r := e.change("owner", l.ID, "{"+bad+"}"); r.Code != 400 {
			t.Errorf("change %s: %d", bad, r.Code)
		}
		if r := e.as("owner", "POST", "/api/presigned", []byte(`{"file_id":`+itoa(e.item["inside"])+`,`+bad+`}`), nil); r.Code != 400 {
			t.Errorf("create with %s: %d", bad, r.Code)
		}
	}
	// What isn't named stays.
	e.change("owner", l.ID, `{"password":"secret","max_downloads":5,"label":"one"}`)
	got := decode[presignedResponse](t, e.change("owner", l.ID, `{"label":"two"}`))
	if !got.HasPassword || got.MaxDownloads == nil || *got.MaxDownloads != 5 || got.Label != "two" {
		t.Errorf("%+v", got)
	}
}

// Who may see, change and revoke links they didn't make.
func TestManagingLinks(t *testing.T) {
	e := newMatrixEnv(t)
	ctx := context.Background()
	role, err := e.store.CreateRole(ctx, "Link manager", []store.Privilege{store.PrivSharesManage})
	if err != nil {
		t.Fatal(err)
	}
	u, err := e.store.CreateUser(ctx, "manager@test.local", "x", role.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	e.tok["manager"], _ = e.tokens.Issue(u.ID)
	l, at := e.link("viewUser", e.item["inside"], map[string]any{"label": "mine"})
	one := "/api/presigned/" + itoa(l.ID)

	for actor, want := range map[string][4]int{ // everyone's list, change, activity, revoke (last)
		"stranger": {403, 404, 404, 404},
		"editUser": {403, 404, 404, 404},
		"owner":    {403, 200, 200, 0},
		"admin":    {200, 200, 200, 0},
		"manager":  {200, 403, 403, 204},
	} {
		got := [4]int{e.code(actor, "GET", "/api/presigned?all=1"), e.change(actor, l.ID, `{"label":"mine"}`).Code, e.code(actor, "GET", one+"/activity")}
		if want[3] == 404 {
			got[3] = e.code(actor, "DELETE", one)
		}
		if actor == "manager" {
			// Sees that it's there, not where it leads.
			list := decode[[]presignedResponse](t, e.as(actor, "GET", "/api/presigned?all=1", nil, nil))
			if len(list) != 1 || list[0].URL != "" || list[0].Token != "" || list[0].CanChange || list[0].CreatedBy != "viewUser@test.local" || list[0].FileName != "inside.txt" {
				t.Errorf("a manager's list: %+v", list)
			}
			got[3] = want[3]
		}
		if got != want {
			t.Errorf("%s: %v, want %v", actor, got, want)
		}
	}
	if list := decode[[]presignedResponse](t, e.as("admin", "GET", "/api/presigned?all=1", nil, nil)); len(list) != 1 || list[0].URL == "" || !list[0].CanChange {
		t.Errorf("an admin, who can open the file: %+v", list)
	}
	if c := e.code("adminKey", "GET", "/api/presigned?all=1"); c != 403 {
		t.Errorf("an API key: %d", c)
	}
	if c := e.code("manager", "DELETE", one); c != 204 {
		t.Errorf("a manager revokes: %d", c)
	}
	if r := e.visitor("198.51.100.1").get(at); r.Code != 404 {
		t.Errorf("afterwards: %d", r.Code)
	}

	// Who lost the item can still stop their link, but not learn anything new.
	l, _ = e.link("viewUser", e.item["inside"], nil)
	if err := e.store.Unshare(ctx, e.item["shared"], store.PrincipalUser, e.ids["viewUser"]); err != nil {
		t.Fatal(err)
	}
	list := decode[[]presignedResponse](t, e.as("viewUser", "GET", "/api/presigned", nil, nil))
	if len(list) != 2 || list[0].ID != l.ID || list[0].Status != "unavailable" || list[0].CanChange || list[0].FileName+list[0].URL+list[0].Token != "" {
		t.Errorf("a link to something lost: %+v, want it listed without what it leads to", list[0])
	}
	if r := e.change("viewUser", l.ID, `{"label":"x"}`); r.Code != 404 {
		t.Errorf("changing a link to something lost: %d", r.Code)
	}
	if c := e.code("viewUser", "DELETE", "/api/presigned/"+itoa(l.ID)); c != 204 {
		t.Errorf("revoking it: %d", c)
	}
}

// Who may no longer download can't have others do it for them.
func TestLinksEndWithTheMakersPrivilege(t *testing.T) {
	e := newMatrixEnv(t)
	_, at := e.link("owner", e.item["shared"], nil)
	v := e.visitor("198.51.100.1")
	if r := v.get(at); r.Code != 200 {
		t.Fatal(r.Code)
	}
	u, err := e.store.UserByID(context.Background(), e.ids["owner"])
	if err != nil {
		t.Fatal(err)
	}
	if err := e.store.UpdateRolePrivileges(context.Background(), *u.RoleID, []store.Privilege{store.PrivFilesView}); err != nil {
		t.Fatal(err)
	}
	if r := v.get(at); r.Code != 404 {
		t.Errorf("without files.download: %d, want 404", r.Code)
	}
}

func TestPublicZipPlaces(t *testing.T) {
	e := newMatrixEnv(t)
	l, at := e.link("owner", e.item["shared"], nil)
	for range linkZipsAtOnce {
		release, ok := e.srv.transfers.startZip("link:"+itoa(l.ID), linkZipsAtOnce)
		if !ok {
			t.Fatal("no place")
		}
		defer release()
	}
	for _, method := range []string{"GET", "HEAD"} { // both look through the folder
		if r := e.visitor("198.51.100.1").do(method, at+"/zip", ""); r.Code != 429 || r.Header().Get(retryAfterHeader) == "" {
			t.Errorf("%s: %d", method, r.Code)
		}
	}
}

// A link that ends while a ZIP is sent: expiring is fine, anything else isn't.
func TestDownloadsOfALinkThatEnds(t *testing.T) {
	e := newMatrixEnv(t)
	ctx := context.Background()
	past, hash := time.Now().Add(-time.Second), "another"
	ended := &past
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	for what, end := range map[string]func(l *store.PresignedURL) error{
		"":        func(*store.PresignedURL) error { return nil },
		"revoked": func(l *store.PresignedURL) error { return e.store.RevokePresigned(ctx, l.ID) },
		"expired": func(l *store.PresignedURL) error {
			return e.store.ChangePresigned(ctx, l.ID, store.LinkChange{ExpiresAt: &ended})
		},
		"another password": func(l *store.PresignedURL) error {
			return e.store.ChangePresigned(ctx, l.ID, store.LinkChange{PasswordHash: &hash})
		},
	} {
		l, _ := e.link("viewUser", e.item["shared"], nil)
		link, err := e.store.PresignedByID(ctx, l.ID)
		if err == nil {
			err = end(link)
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := e.srv.linkGoesOn(r, link); (err == nil) != (what == "" || what == "expired") {
			t.Errorf("%q: %v", what, err)
		}
	}
	l, _ := e.link("viewUser", e.item["shared"], nil)
	link, _ := e.store.PresignedByID(ctx, l.ID)
	if err := e.store.Unshare(ctx, e.item["shared"], store.PrincipalUser, e.ids["viewUser"]); err != nil {
		t.Fatal(err)
	}
	if err := e.srv.linkGoesOn(r, link); err == nil {
		t.Error("goes on after its maker lost the folder")
	}
}

func TestLinkPages(t *testing.T) {
	e := newMatrixEnv(t)
	e.srv.publicURL = "https://files.example.com/disk"
	shared := e.item["shared"]
	ctx := context.Background()
	for i := range linkItems {
		if _, err := e.store.CreateFile(ctx, &store.File{UserID: e.ids["owner"], ParentID: &shared, Name: "f" + itoa(int64(i)), IsDir: true}); err != nil {
			t.Fatal(err)
		}
	}
	l, _ := e.link("owner", shared, map[string]any{"password": "secret"})
	at := "/s/" + l.Token
	v := e.visitor("198.51.100.1")
	if r := v.do("POST", at, "password=secret"); r.Header().Get("Location") != "/disk"+at || v.cookie == nil || v.cookie.Path != "/disk"+at || v.cookie.Secure {
		t.Fatalf("below a path: %v, %+v", r.Header(), v.cookie)
	}
	v.cookie.Path = at // the proxy takes the path off
	first, second := v.get(at).Body.String(), v.get(at+"?page=2").Body.String()
	if strings.Count(first, "<li>") != linkItems || !strings.Contains(first, `href="/disk`+at+`?page=2"`) || strings.Contains(first, "inside.txt") {
		t.Error("first page")
	}
	if strings.Count(second, "<li>") != 1 || !strings.Contains(second, "inside.txt") || !strings.Contains(second, `?page=1"`) || strings.Contains(second, "page=3") {
		t.Errorf("second page: %s", second)
	}
}
