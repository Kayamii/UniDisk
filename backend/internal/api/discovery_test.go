package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/unidisk/unidisk/internal/auth"
	"github.com/unidisk/unidisk/internal/crypto"
	"github.com/unidisk/unidisk/internal/discovery"
	"github.com/unidisk/unidisk/internal/pool"
	"github.com/unidisk/unidisk/internal/provider"
	"github.com/unidisk/unidisk/internal/provider/providertest"
	"github.com/unidisk/unidisk/internal/store"
)

// discoveryEnv is a full API over real SQLite with one in-memory provider
// account ("fake") whose content was not created by UniDisk.
type discoveryEnv struct {
	*testEnv
	fake    *providertest.Fake
	scanner *discovery.Scanner
	account *store.Account
}

func newDiscoveryEnv(t *testing.T) *discoveryEnv {
	t.Helper()
	base := newTestEnv(t) // skips without sqlite
	fake := providertest.New("fake")
	box, err := crypto.New("test-encryption-key")
	if err != nil {
		t.Fatal(err)
	}
	reg := provider.NewRegistry(fake)
	ps := pool.NewService(base.store, reg, box)
	sc := discovery.New(base.store, ps, reg)
	t.Cleanup(func() { sc.Shutdown(context.Background()) })
	srv := NewServer(base.store, auth.NewService(base.store, base.tokens), base.tokens, reg, ps, sc, box, "")
	base.handler = srv.Handler(nil)

	enc, _ := box.Encrypt(`{}`)
	acct, err := base.store.CreateAccount(context.Background(), &store.Account{
		UserID: base.adminID, Provider: "fake", DisplayName: "me@fake.example",
		CredentialsJSON: enc, Status: "active", Priority: 100,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &discoveryEnv{testEnv: base, fake: fake, scanner: sc, account: acct}
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return v
}

type fileJSON struct {
	ID                 int64  `json:"id"`
	Name               string `json:"name"`
	IsDir              bool   `json:"is_dir"`
	SizeBytes          int64  `json:"size_bytes"`
	MimeType           string `json:"mime_type"`
	AccountID          *int64 `json:"account_id"`
	Origin             string `json:"origin"`
	Downloadable       bool   `json:"downloadable"`
	ProviderModifiedAt string `json:"provider_modified_at"`
	LastSyncedAt       string `json:"last_synced_at"`
	RemoteID           any    `json:"remote_id"`
}

func (e *discoveryEnv) list(parent *int64) []fileJSON {
	e.t.Helper()
	target := "/api/files"
	if parent != nil {
		target += "?parent=" + itoa(*parent)
	}
	rec := e.do(http.MethodGet, target, nil, nil)
	if rec.Code != http.StatusOK {
		e.t.Fatalf("list %s: %d %s", target, rec.Code, rec.Body)
	}
	return decode[[]fileJSON](e.t, rec)
}

func find(t *testing.T, nodes []fileJSON, name string) fileJSON {
	t.Helper()
	for _, n := range nodes {
		if n.Name == name {
			return n
		}
	}
	t.Fatalf("%q not in listing %+v", name, nodes)
	return fileJSON{}
}

// scanNow starts a scan through the API and waits for it to finish.
func (e *discoveryEnv) scanNow() {
	e.t.Helper()
	rec := e.do(http.MethodPost, "/api/accounts/"+itoa(e.account.ID)+"/scan", nil, nil)
	if rec.Code != http.StatusAccepted {
		e.t.Fatalf("start scan: %d %s", rec.Code, rec.Body)
	}
	e.scanner.Wait()
}

func TestScanThroughAPIAndBrowseDiscoveredFiles(t *testing.T) {
	e := newDiscoveryEnv(t)
	photos := e.fake.AddFolder("", "Photos")
	e.fake.AddFile(photos, "cat.jpg", []byte("jpegbytes"))
	e.fake.AddFile("", "notes.txt", []byte("hello"))

	e.scanNow()

	scans := decode[[]map[string]any](t, e.do(http.MethodGet, "/api/scans", nil, nil))
	if len(scans) != 1 || scans[0]["status"] != "completed" || scans[0]["items_seen"].(float64) != 3 {
		t.Fatalf("scans = %+v", scans)
	}

	root := find(t, e.list(nil), "me@fake.example")
	if !root.IsDir || root.Origin != "discovered" || root.AccountID == nil || *root.AccountID != e.account.ID {
		t.Fatalf("account root = %+v", root)
	}
	if root.LastSyncedAt == "" {
		t.Fatal("account root should report when it was last synced")
	}
	inside := e.list(&root.ID)
	notes := find(t, inside, "notes.txt")
	if notes.Origin != "discovered" || !notes.Downloadable || notes.SizeBytes != 5 ||
		notes.MimeType != "text/plain" || notes.ProviderModifiedAt == "" {
		t.Fatalf("notes.txt = %+v", notes)
	}
	if notes.RemoteID != nil {
		t.Fatal("the provider object id must not be exposed")
	}
	ph := find(t, inside, "Photos")
	find(t, e.list(&ph.ID), "cat.jpg")

	// Searching covers discovered files too.
	res := decode[[]fileJSON](t, e.do(http.MethodGet, "/api/files/search?q=cat", nil, nil))
	if len(res) != 1 || res[0].Name != "cat.jpg" {
		t.Fatalf("search = %+v", res)
	}
}

func TestDiscoveredItemsAreReadOnly(t *testing.T) {
	e := newDiscoveryEnv(t)
	dir := e.fake.AddFolder("", "Shared")
	e.fake.AddFile(dir, "plan.txt", []byte("p"))
	e.scanNow()
	root := find(t, e.list(nil), "me@fake.example")
	shared := find(t, e.list(&root.ID), "Shared")
	plan := find(t, e.list(&shared.ID), "plan.txt")

	for _, id := range []int64{root.ID, shared.ID, plan.ID} {
		body, _ := json.Marshal(map[string]string{"name": "renamed"})
		if rec := e.do(http.MethodPut, "/api/files/"+itoa(id), body, nil); rec.Code != http.StatusForbidden {
			t.Errorf("rename discovered %d: %d, want 403", id, rec.Code)
		}
		if rec := e.do(http.MethodDelete, "/api/files/"+itoa(id), nil, nil); rec.Code != http.StatusForbidden {
			t.Errorf("delete discovered %d: %d, want 403", id, rec.Code)
		}
	}
	if rec := e.createFolder("New", &shared.ID); rec.Code != http.StatusForbidden {
		t.Errorf("create folder in discovered folder: %d, want 403", rec.Code)
	}
	rec := e.do(http.MethodPost, "/api/files/upload?parent="+itoa(shared.ID), []byte("x"),
		map[string]string{"X-Filename": "x.txt"})
	if rec.Code != http.StatusForbidden {
		t.Errorf("upload into discovered folder: %d, want 403", rec.Code)
	}

	if d := e.fake.Deletes(); len(d) != 0 {
		t.Fatalf("provider objects deleted: %v", d)
	}
	if u := e.fake.Uploads(); len(u) != 0 {
		t.Fatalf("provider objects created: %v", u)
	}
	if got := find(t, e.list(&shared.ID), "plan.txt"); got.ID != plan.ID {
		t.Fatal("discovered file changed")
	}
}

func TestDownloadAndShareDiscoveredFiles(t *testing.T) {
	e := newDiscoveryEnv(t)
	e.fake.AddFile("", "page.html", []byte("<script>alert(1)</script>"))
	e.fake.AddItem("", provider.RemoteItem{ID: "gdoc", Name: "Budget", MimeType: "application/vnd.google-apps.spreadsheet"})
	e.scanNow()
	root := find(t, e.list(nil), "me@fake.example")
	items := e.list(&root.ID)
	page := find(t, items, "page.html")
	doc := find(t, items, "Budget")

	for _, q := range []string{"", "?inline=1"} {
		rec := e.do(http.MethodGet, "/api/files/"+itoa(page.ID)+"/download"+q, nil, nil)
		if rec.Code != http.StatusOK || rec.Body.String() != "<script>alert(1)</script>" {
			t.Fatalf("download%s: %d %q", q, rec.Code, rec.Body)
		}
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" ||
			!strings.Contains(rec.Header().Get("Content-Security-Policy"), "sandbox") {
			t.Fatalf("download%s is missing hardening headers: %v", q, rec.Header())
		}
	}

	if doc.Downloadable {
		t.Fatal("a Google-native document must be reported as not downloadable")
	}
	if rec := e.do(http.MethodGet, "/api/files/"+itoa(doc.ID)+"/download", nil, nil); rec.Code != http.StatusConflict {
		t.Fatalf("download non-downloadable: %d, want 409", rec.Code)
	}
	body, _ := json.Marshal(map[string]any{"file_id": doc.ID, "expires_in_hours": 1})
	if rec := e.do(http.MethodPost, "/api/presigned", body, nil); rec.Code != http.StatusConflict {
		t.Fatalf("share non-downloadable: %d, want 409", rec.Code)
	}

	// A discovered file can be shared like any other; the public link
	// streams it with the same hardening.
	body, _ = json.Marshal(map[string]any{"file_id": page.ID, "expires_in_hours": 1})
	rec := e.do(http.MethodPost, "/api/presigned", body, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("share discovered file: %d %s", rec.Code, rec.Body)
	}
	link := decode[map[string]any](t, rec)
	pub := httptest.NewRecorder()
	e.handler.ServeHTTP(pub, httptest.NewRequest(http.MethodGet, "/s/"+link["token"].(string), nil))
	if pub.Code != http.StatusOK || pub.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("public download: %d %v", pub.Code, pub.Header())
	}
}

func TestScanEndpointsRequireProvidersManage(t *testing.T) {
	e := newDiscoveryEnv(t)
	e.fake.AddFile("", "secret.txt", []byte("s"))
	ctx := context.Background()

	viewerRole, err := e.store.RoleByName(ctx, "Viewer")
	if err != nil {
		t.Fatal(err)
	}
	viewer, err := e.store.CreateUser(ctx, "viewer@test.local", "x", viewerRole.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	viewerToken, _ := e.tokens.Issue(viewer.ID)
	as := func(tok, method, target string) int {
		req := httptest.NewRequest(method, target, nil)
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		rec := httptest.NewRecorder()
		e.handler.ServeHTTP(rec, req)
		return rec.Code
	}
	scanURL := "/api/accounts/" + itoa(e.account.ID) + "/scan"

	if c := as("", http.MethodPost, scanURL); c != http.StatusUnauthorized {
		t.Errorf("anonymous start scan: %d, want 401", c)
	}
	if c := as(viewerToken, http.MethodPost, scanURL); c != http.StatusForbidden {
		t.Errorf("viewer start scan: %d, want 403", c)
	}
	if c := as(viewerToken, http.MethodGet, "/api/scans"); c != http.StatusForbidden {
		t.Errorf("viewer list scans: %d, want 403", c)
	}

	// An API key never carries providers.manage.
	body, _ := json.Marshal(map[string]any{"name": "k", "privileges": []string{"files.view"}, "expires_in_days": 1})
	key := decode[map[string]any](t, e.do(http.MethodPost, "/api/keys", body, nil))["key"].(string)
	if c := as(key, http.MethodPost, scanURL); c != http.StatusForbidden {
		t.Errorf("API key start scan: %d, want 403", c)
	}

	// Since v1.3.0, indexed content is visible to admins (files.all) only,
	// until it's shared.
	e.scanNow()
	search := func(tok string) string {
		req := httptest.NewRequest(http.MethodGet, "/api/files/search?q=secret", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		e.handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("search: %d %s", rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	if body := search(viewerToken); strings.Contains(body, "secret.txt") {
		t.Fatalf("viewer found unshared indexed content: %s", body)
	}
	if body := search(e.token); !strings.Contains(body, "secret.txt") {
		t.Fatalf("admin can't find indexed content: %s", body)
	}
	var rootID int64
	for _, f := range e.list(nil) {
		if f.Origin == store.OriginDiscovered {
			rootID = f.ID
		}
	}
	if err := e.store.Share(ctx, rootID, store.PrincipalEveryone, 0, store.PermissionView, e.adminID); err != nil {
		t.Fatal(err)
	}
	if body := search(viewerToken); !strings.Contains(body, "secret.txt") {
		t.Fatalf("viewer can't find indexed content shared with everyone: %s", body)
	}
}

func TestStartScanErrors(t *testing.T) {
	e := newDiscoveryEnv(t)
	if rec := e.do(http.MethodPost, "/api/accounts/9999/scan", nil, nil); rec.Code != http.StatusNotFound {
		t.Errorf("unknown account: %d, want 404", rec.Code)
	}
	if err := e.store.SetAccountStatus(context.Background(), e.account.ID, "error"); err != nil {
		t.Fatal(err)
	}
	if rec := e.do(http.MethodPost, "/api/accounts/"+itoa(e.account.ID)+"/scan", nil, nil); rec.Code != http.StatusConflict {
		t.Errorf("account needing reconnection: %d, want 409", rec.Code)
	}
}

func TestDeletingAccountRemovesOnlyItsIndex(t *testing.T) {
	e := newDiscoveryEnv(t)
	e.fake.AddFile("", "external.txt", []byte("e"))
	// A file uploaded through UniDisk to the same account.
	rec := e.do(http.MethodPost, "/api/files/upload", []byte("mine"), map[string]string{"X-Filename": "mine.txt"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload: %d %s", rec.Code, rec.Body)
	}
	e.scanNow()
	root := find(t, e.list(nil), "me@fake.example")
	if len(e.list(&root.ID)) != 1 {
		t.Fatalf("expected only external.txt to be discovered: %+v", e.list(&root.ID))
	}

	if rec := e.do(http.MethodDelete, "/api/accounts/"+itoa(e.account.ID), nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete account: %d %s", rec.Code, rec.Body)
	}
	top := e.list(nil)
	for _, n := range top {
		if n.Origin == "discovered" {
			t.Fatalf("discovered entry survived account deletion: %+v", n)
		}
	}
	find(t, top, "mine.txt") // UniDisk-managed metadata is kept, as in v1.0.0
	if d := e.fake.Deletes(); len(d) != 0 {
		t.Fatalf("disconnecting deleted provider objects: %v", d)
	}
}

func TestAddingAccountStartsFirstScan(t *testing.T) {
	e := newDiscoveryEnv(t)
	e.fake.AddFile("", "already-there.txt", []byte("x"))
	body, _ := json.Marshal(map[string]any{"provider": "fake", "display_name": "second", "credentials": map[string]string{}})
	rec := e.do(http.MethodPost, "/api/accounts", body, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("add account: %d %s", rec.Code, rec.Body)
	}
	e.scanner.Wait()
	second := find(t, e.list(nil), "second")
	find(t, e.list(&second.ID), "already-there.txt")
}

func TestListFilesPaging(t *testing.T) {
	e := newDiscoveryEnv(t)
	for _, n := range []string{"a", "b", "c", "d", "e"} {
		if rec := e.createFolder(n, nil); rec.Code != http.StatusCreated {
			t.Fatal(rec.Body)
		}
	}
	all := e.list(nil)
	if len(all) != 5 {
		t.Fatalf("unpaged listing returned %d, want all 5", len(all))
	}
	page := decode[[]fileJSON](t, e.do(http.MethodGet, "/api/files?limit=2&offset=2", nil, nil))
	if len(page) != 2 || page[0].Name != "c" || page[1].Name != "d" {
		t.Fatalf("page = %+v", page)
	}
	for _, q := range []string{"limit=0", "limit=-1", "limit=x", "limit=99999", "offset=-1"} {
		if rec := e.do(http.MethodGet, "/api/files?"+q, nil, nil); rec.Code != http.StatusBadRequest {
			t.Errorf("?%s: %d, want 400", q, rec.Code)
		}
	}
}
