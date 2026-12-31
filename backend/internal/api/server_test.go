package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/unidisk/unidisk/internal/auth"
	"github.com/unidisk/unidisk/internal/crypto"
	"github.com/unidisk/unidisk/internal/discovery"
	"github.com/unidisk/unidisk/internal/pool"
	"github.com/unidisk/unidisk/internal/provider"
	"github.com/unidisk/unidisk/internal/store"
)

// testEnv is a real API server over a real (temporary) SQLite database. No
// storage providers are registered, so these tests cover everything up to the
// point where bytes would leave for a provider.
type testEnv struct {
	t       *testing.T
	store   *store.Store
	tokens  *auth.TokenManager
	handler http.Handler
	adminID int64
	token   string
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "unidisk.db"))
	if err != nil {
		// go-sqlite3 needs cgo; without a C toolchain the driver is a stub.
		// CI sets UNIDISK_REQUIRE_SQLITE=1 so these tests can never be
		// silently skipped there.
		if strings.Contains(err.Error(), "CGO_ENABLED=0") && os.Getenv("UNIDISK_REQUIRE_SQLITE") == "" {
			t.Skip("sqlite3 driver unavailable (built without cgo)")
		}
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := st.CheckObjects(context.Background()); err != nil {
			t.Errorf("at the end: %v", err)
		}
		_ = st.Close()
	})

	ctx := context.Background()
	if err := st.SeedRoles(ctx); err != nil {
		t.Fatalf("seed roles: %v", err)
	}
	tokens, err := auth.NewTokenManager("test-secret")
	if err != nil {
		t.Fatal(err)
	}
	authSvc := auth.NewService(st, tokens)
	if err := authSvc.SeedAdmin(ctx, "admin@test.local", "password123"); err != nil {
		t.Fatalf("seed admin: %v", err)
	}
	admin, err := st.UserByEmail(ctx, "admin@test.local")
	if err != nil {
		t.Fatal(err)
	}
	token, err := tokens.Issue(admin.ID)
	if err != nil {
		t.Fatal(err)
	}

	box, err := crypto.New("test-encryption-key")
	if err != nil {
		t.Fatal(err)
	}
	registry := provider.NewRegistry()
	ps := pool.NewService(st, registry, box)
	srv := NewServer(st, authSvc, tokens, registry, ps, discovery.New(st, ps, registry), box, "")
	srv.Version = "1.2.3-test"
	return &testEnv{t: t, store: st, tokens: tokens, handler: srv.Handler(nil), adminID: admin.ID, token: token}
}

// do sends a request authenticated as the seeded admin.
func (e *testEnv) do(method, target string, body []byte, header map[string]string) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(method, target, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+e.token)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec
}

func (e *testEnv) createFolder(name string, parent *int64) *httptest.ResponseRecorder {
	e.t.Helper()
	body, _ := json.Marshal(map[string]any{"name": name, "parent_id": parent})
	return e.do(http.MethodPost, "/api/files/folder", body, nil)
}

func TestCreateFolderValidation(t *testing.T) {
	e := newTestEnv(t)

	if rec := e.createFolder("Docs", nil); rec.Code != http.StatusCreated {
		t.Fatalf("create root folder: %d %s", rec.Code, rec.Body)
	}

	missing := int64(9999)
	if rec := e.createFolder("Child", &missing); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing parent: got %d, want 400", rec.Code)
	}

	// A file node (not a folder) cannot be a parent.
	file, err := e.store.CreateFile(context.Background(), &store.File{
		UserID: e.adminID, Name: "notes.txt", MimeType: "text/plain",
	})
	if err != nil {
		t.Fatal(err)
	}
	if rec := e.createFolder("Child", &file.ID); rec.Code != http.StatusBadRequest {
		t.Fatalf("file as parent: got %d, want 400", rec.Code)
	}

	for _, name := range []string{"", "..", "a/b", `a\b`} {
		if rec := e.createFolder(name, nil); rec.Code != http.StatusBadRequest {
			t.Errorf("folder name %q: got %d, want 400", name, rec.Code)
		}
	}
}

// Upload rejects a bad name or destination before contacting any provider
// (none are registered here, so reaching one would fail differently).
func TestUploadValidatesBeforeStreaming(t *testing.T) {
	e := newTestEnv(t)

	rec := e.do(http.MethodPost, "/api/files/upload", []byte("data"),
		map[string]string{"X-Filename": "..%2Fescape.txt"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("traversal name: got %d, want 400 (%s)", rec.Code, rec.Body)
	}

	file, err := e.store.CreateFile(context.Background(), &store.File{
		UserID: e.adminID, Name: "notes.txt", MimeType: "text/plain",
	})
	if err != nil {
		t.Fatal(err)
	}
	rec = e.do(http.MethodPost, "/api/files/upload?parent="+itoa(file.ID), []byte("data"),
		map[string]string{"X-Filename": "ok.txt"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("file as parent: got %d, want 400 (%s)", rec.Code, rec.Body)
	}
}

func TestRenameValidation(t *testing.T) {
	e := newTestEnv(t)
	rec := e.createFolder("Docs", nil)
	var f store.File
	if err := json.Unmarshal(rec.Body.Bytes(), &f); err != nil {
		t.Fatal(err)
	}
	rec = e.do(http.MethodPut, "/api/files/"+itoa(f.ID), []byte(`{"name":"../x"}`), nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("rename to traversal name: got %d, want 400", rec.Code)
	}
	rec = e.do(http.MethodPut, "/api/files/"+itoa(f.ID), []byte(`{"name":"Documents"}`), nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("valid rename: got %d, want 204 (%s)", rec.Code, rec.Body)
	}
}

// An OAuth state token must not authenticate API requests.
func TestStateTokenRejectedByAPI(t *testing.T) {
	e := newTestEnv(t)
	state, err := e.tokens.IssueState(e.adminID, 0)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	req.Header.Set("Authorization", "Bearer "+state)
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("state token as session: got %d, want 401", rec.Code)
	}

	if rec := e.do(http.MethodGet, "/api/auth/me", nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("session token: got %d, want 200", rec.Code)
	}
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
