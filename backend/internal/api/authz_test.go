package api

import (
	"bytes"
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

// Authorization matrix for file access (v1.3.0).
//
// Every registered route is classified below. File routes are exercised for
// every actor against every kind of item; a route that isn't classified
// fails TestEveryRouteDeclaresItsAccessRule, so new routes must say how they
// are protected.

// fileRoutes are checked by the matrix.
var fileRoutes = map[string]bool{
	"GET /api/files/{id}/access":   true,
	"PUT /api/files/{id}/access":   true,
	"PUT /api/files/access":        true,
	"GET /api/files":               true,
	"GET /api/files/search":        true,
	"POST /api/files/folder":       true,
	"POST /api/files/upload":       true,
	"POST /api/files/move":         true,
	"GET /api/files/{id}/download": true,
	"PUT /api/files/{id}":          true,
	"DELETE /api/files/{id}":       true,
	"POST /api/presigned":          true,
	"PUT /api/files/{id}/favorite": true,
}

// otherRoutes don't reach a file by id or list files; each says why.
var otherRoutes = map[string]string{
	"GET /api/transfers":                                  "the caller's own uploads and downloads; see transfers_test.go",
	"POST /api/uploads":                                   "where the caller can add to, or content of a file they can change; see uploads_test.go",
	"GET /api/uploads/{id}":                               "the caller's own uploads; see uploads_test.go",
	"PUT /api/uploads/{id}":                               "the caller's own uploads, if they can still add to the folder; see uploads_test.go",
	"DELETE /api/uploads/{id}":                            "the caller's own uploads; see uploads_test.go",
	"GET /api/files/shared-with-me":                       "lists only what is shared with the caller",
	"GET /api/files/shared-by-me":                         "lists only the caller's own trees",
	"GET /api/files/recent":                               "session only; the caller's own list, of what they can still reach",
	"GET /api/files/favorites":                            "session only; the caller's own list, of what they can still reach",
	"DELETE /api/files/{id}/favorite":                     "session only; the caller's own list, whether or not the item exists",
	"POST /api/files/conflicts":                           "names in a folder the caller can add to, or at their own top level; see version_files_test.go",
	"PUT /api/files/{id}/content":                         "who can change the file; see version_files_test.go",
	"GET /api/files/{id}/versions":                        "who can change the file; see version_files_test.go",
	"GET /api/files/{id}/versions/{version}/download":     "who can change the file; see version_files_test.go",
	"POST /api/files/{id}/versions/{version}/restore":     "who can change the file; see version_files_test.go",
	"DELETE /api/files/{id}/versions/{version}":           "the item's owner or files.all; see version_files_test.go",
	"GET /api/trash":                                      "the caller's own items and what they deleted; everyone's with files.all",
	"DELETE /api/trash":                                   "the caller's own items; everyone's with files.all",
	"DELETE /api/trash/{id}":                              "the item's owner or files.all; see trash_test.go",
	"POST /api/trash/{id}/restore":                        "the item's owner, files.all, or who deleted it while they can change its folder; see trash_test.go",
	"GET /api/directory":                                  "share picker: session only, searches of 2+ characters, at most 10 users",
	"GET /api/health":                                     "public, no data",
	"GET /api/version":                                    "any signed-in caller",
	"POST /api/auth/login":                                "public; rate limited",
	"GET /api/auth/me":                                    "the caller's own profile",
	"POST /api/auth/change-password":                      "the caller's own password",
	"GET /api/providers":                                  "providers.manage",
	"GET /api/accounts":                                   "ids and providers only, unless files.all or providers.manage",
	"POST /api/accounts":                                  "providers.manage",
	"DELETE /api/accounts/{id}":                           "providers.manage",
	"POST /api/accounts/{id}/scan":                        "providers.manage",
	"DELETE /api/accounts/{id}/scan":                      "providers.manage",
	"PUT /api/accounts/{id}":                              "providers.manage",
	"GET /api/integrity":                                  "providers.manage; names of files need files.all too, see integrity_test.go",
	"POST /api/integrity/check":                           "providers.manage",
	"GET /api/compression":                                "providers.manage; numbers only",
	"GET /api/files/{id}/compression":                     "providers.manage, and who can see the item; see compression_test.go",
	"POST /api/files/{id}/compression":                    "providers.manage, and who can see the item; see compression_test.go",
	"DELETE /api/files/{id}/compression":                  "providers.manage, and who can see the item; see compression_test.go",
	"GET /api/scans":                                      "providers.manage",
	"GET /api/oauth/{provider}/start":                     "providers.manage",
	"GET /api/oauth/{provider}/callback":                  "OAuth state token",
	"GET /api/stats":                                      "files.all or providers.manage",
	"GET /api/stats/users":                                "files.all or providers.manage",
	"GET /api/me/usage":                                   "the caller's own storage use",
	"GET /api/settings":                                   "routing threshold only",
	"PUT /api/settings":                                   "settings.manage",
	"GET /api/users":                                      "users.manage",
	"POST /api/users":                                     "users.manage",
	"PUT /api/users/{id}/role":                            "users.manage",
	"PUT /api/users/{id}/password":                        "users.manage",
	"DELETE /api/users/{id}":                              "users.manage",
	"GET /api/roles":                                      "role names; privileges gated",
	"GET /api/privileges":                                 "roles.manage",
	"POST /api/roles":                                     "roles.manage",
	"PUT /api/roles/{id}":                                 "roles.manage",
	"DELETE /api/roles/{id}":                              "roles.manage",
	"GET /api/keys":                                       "the caller's own keys",
	"GET /api/keys/grantable":                             "the caller's own privileges",
	"POST /api/keys":                                      "the caller's own keys",
	"DELETE /api/keys/{id}":                               "the caller's own keys",
	"GET /api/presigned":                                  "the caller's own links; all of a file's for its owner",
	"DELETE /api/presigned/{id}":                          "the caller's own links; any of a file's for its owner; any with shares.manage",
	"POST /api/files/{id}/stream":                         "session only, and who can open the file; see content_range_test.go",
	"POST /api/files/{id}/zip":                            "session only, and who can open the folder; see zip_test.go",
	"GET /api/files/{id}/zip":                             "who can open the folder; see zip_test.go",
	"GET /api/zip/{token}":                                "the token's user while they can open the folder; see zip_test.go",
	"GET /api/stream/{token}":                             "the token's user while they can open the file, media only; see content_range_test.go",
	"PUT /api/presigned/{id}":                             "the caller's own links; any of a file's for its owner",
	"GET /api/presigned/{id}/activity":                    "the caller's own links; any of a file's for its owner",
	"POST /s/{token}":                                     "public link: its password; see links_test.go",
	"GET /s/{token}/f/{id}":                               "public link to a folder: what's in it; see links_test.go",
	"GET /s/{token}/zip":                                  "public link to a folder: what's in it; see links_test.go",
	"GET /api/upload-requests":                            "session only; the caller's own, and those for folders they own; see requests_test.go",
	"POST /api/upload-requests":                           "session only, and where the caller can add to; see requests_test.go",
	"GET /api/upload-requests/waiting":                    "session only; counts the caller's own",
	"PUT /api/upload-requests/{id}":                       "session only; as for the list",
	"DELETE /api/upload-requests/{id}":                    "session only; as for the list",
	"GET /api/upload-requests/{id}/files":                 "session only; as for the list",
	"GET /api/upload-requests/{id}/files/{file}/download": "session only; as for the list",
	"POST /api/upload-requests/{id}/review":               "session only; as for the list, and accepting where the caller can add to",
	"GET /u/{token}":                                      "upload request: anyone with the token, by design; see requests_test.go",
	"POST /u/{token}":                                     "upload request: its password",
	"POST /u/{token}/uploads":                             "upload request: anyone with the token and password, by design",
	"GET /u/{token}/uploads/{id}":                         "upload request: who knows the upload's id",
	"PUT /u/{token}/uploads/{id}":                         "upload request: who knows the upload's id",
	"DELETE /u/{token}/uploads/{id}":                      "upload request: who knows the upload's id",
	"GET /s/{token}":                                      "public link: anyone with the token, by design",
}

func TestEveryRouteDeclaresItsAccessRule(t *testing.T) {
	s := NewServer(nil, nil, nil, provider.NewRegistry(), nil, nil, nil, "")
	s.Handler(nil)
	if len(s.routes) == 0 {
		t.Fatal("no routes recorded")
	}
	for _, r := range s.routes {
		if !fileRoutes[r] && otherRoutes[r] == "" {
			t.Errorf("route %q has no access rule in authz_test.go: add it to fileRoutes (and the matrix) or otherRoutes", r)
		}
	}
}

// matrixEnv: a server over real SQLite with one fake storage account.
//
// Items (owner: the "owner" user unless noted):
//
//	private.txt          root, not shared
//	Shared/              root; shared view with viewUser, edit with editUser
//	                     and with viewerEdit, view with the Team role
//	  inside.txt         in Shared
//	public.txt           root; shared view with everyone
//	found.txt            discovered by a scan (no owner); not shared
type matrixEnv struct {
	*testEnv
	scanner *discovery.Scanner
	prov    *providertest.Fake // the storage account's provider
	tok     map[string]string  // actor -> bearer token or API key
	item    map[string]int64   // item -> file id
	srv     *Server
	ids     map[string]int64 // user ids, except the admin's
}

// Actors. All but viewerEdit and the admin have the Uploader role's
// privileges (view, upload, download, delete); teamUser's role is "Team".
var actors = []string{"admin", "adminKey", "owner", "viewUser", "editUser", "teamUser", "viewerEdit", "stranger"}

// expected access level per actor and item.
var expectedAccess = map[string]map[string]store.AccessLevel{
	"admin":      {"private": store.AccessFull, "shared": store.AccessFull, "inside": store.AccessFull, "public": store.AccessFull, "found": store.AccessFull},
	"adminKey":   {"public": store.AccessView}, // an API key without files.all: like any user
	"owner":      {"private": store.AccessFull, "shared": store.AccessFull, "inside": store.AccessFull, "public": store.AccessFull},
	"viewUser":   {"shared": store.AccessView, "inside": store.AccessView, "public": store.AccessView},
	"editUser":   {"shared": store.AccessEdit, "inside": store.AccessEdit, "public": store.AccessView},
	"teamUser":   {"shared": store.AccessView, "inside": store.AccessView, "public": store.AccessView},
	"viewerEdit": {"shared": store.AccessEdit, "inside": store.AccessEdit, "public": store.AccessView},
	"stranger":   {"public": store.AccessView},
}

func newMatrixEnv(t *testing.T) *matrixEnv {
	t.Helper()
	base := newTestEnv(t) // skips without sqlite
	ctx := context.Background()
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
	acct, err := base.store.CreateAccount(ctx, &store.Account{
		UserID: base.adminID, Provider: "fake", DisplayName: "fake", CredentialsJSON: enc, Status: "active", Priority: 100,
	})
	if err != nil {
		t.Fatal(err)
	}
	e := &matrixEnv{testEnv: base, scanner: sc, prov: fake, tok: map[string]string{"admin": base.token}, item: map[string]int64{}, srv: srv, ids: map[string]int64{}}

	uploader, err := base.store.CreateRole(ctx, "Uploader",
		[]store.Privilege{store.PrivFilesView, store.PrivFilesUpload, store.PrivFilesDownload, store.PrivFilesDelete})
	if err != nil {
		t.Fatal(err)
	}
	team, err := base.store.CreateRole(ctx, "Team",
		[]store.Privilege{store.PrivFilesView, store.PrivFilesUpload, store.PrivFilesDownload, store.PrivFilesDelete})
	if err != nil {
		t.Fatal(err)
	}
	viewer, err := base.store.RoleByName(ctx, "Viewer")
	if err != nil {
		t.Fatal(err)
	}
	ids := e.ids
	for name, role := range map[string]int64{
		"owner": uploader.ID, "viewUser": uploader.ID, "editUser": uploader.ID,
		"teamUser": team.ID, "viewerEdit": viewer.ID, "stranger": uploader.ID,
	} {
		u, err := base.store.CreateUser(ctx, name+"@test.local", "x", role, false)
		if err != nil {
			t.Fatal(err)
		}
		ids[name] = u.ID
		e.tok[name], _ = base.tokens.Issue(u.ID)
	}
	// The admin's API key without files.all.
	body, _ := json.Marshal(map[string]any{"name": "k", "privileges": []string{"files.view", "files.upload", "files.download", "files.delete"}, "expires_in_days": 1})
	rec := e.do(http.MethodPost, "/api/keys", body, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create key: %d %s", rec.Code, rec.Body)
	}
	e.tok["adminKey"] = decode[map[string]any](t, rec)["key"].(string)

	// The owner's items, created through the API.
	e.item["private"] = e.upload("owner", nil, "private.txt")
	shared := e.folder("owner", nil, "Shared")
	e.item["shared"] = shared
	e.item["inside"] = e.upload("owner", &shared, "inside.txt")
	e.item["public"] = e.upload("owner", nil, "public.txt")
	share := func(id int64, kind string, principal int64, perm string) {
		if err := base.store.Share(ctx, id, kind, principal, perm, ids["owner"]); err != nil {
			t.Fatal(err)
		}
	}
	share(shared, store.PrincipalUser, ids["viewUser"], store.PermissionView)
	share(shared, store.PrincipalUser, ids["editUser"], store.PermissionEdit)
	share(shared, store.PrincipalUser, ids["viewerEdit"], store.PermissionEdit)
	share(shared, store.PrincipalRole, team.ID, store.PermissionView)
	share(e.item["public"], store.PrincipalEveryone, 0, store.PermissionView)

	// A discovered file, via a real scan.
	fake.AddFile("", "found.txt", []byte("found"))
	if rec := e.do(http.MethodPost, "/api/accounts/"+itoa(acct.ID)+"/scan", nil, nil); rec.Code != http.StatusAccepted {
		t.Fatalf("scan: %d %s", rec.Code, rec.Body)
	}
	sc.Wait()
	for _, f := range decode[[]fileJSON](t, e.do(http.MethodGet, "/api/files/search?q=found.txt", nil, nil)) {
		e.item["found"] = f.ID
	}
	if e.item["found"] == 0 {
		t.Fatal("scan didn't index found.txt")
	}
	return e
}

func (e *matrixEnv) as(actor, method, target string, body []byte, header map[string]string) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(method, target, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+e.tok[actor])
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec
}

func (e *matrixEnv) upload(actor string, parent *int64, name string) int64 {
	e.t.Helper()
	target := "/api/files/upload"
	if parent != nil {
		target += "?parent=" + itoa(*parent)
	}
	rec := e.as(actor, http.MethodPost, target, []byte("content of "+name), map[string]string{"X-Filename": name})
	if rec.Code != http.StatusCreated {
		e.t.Fatalf("%s upload %s: %d %s", actor, name, rec.Code, rec.Body)
	}
	return decode[fileJSON](e.t, rec).ID
}

func (e *matrixEnv) folder(actor string, parent *int64, name string) int64 {
	e.t.Helper()
	body, _ := json.Marshal(map[string]any{"name": name, "parent_id": parent})
	rec := e.as(actor, http.MethodPost, "/api/files/folder", body, nil)
	if rec.Code != http.StatusCreated {
		e.t.Fatalf("%s create folder %s: %d %s", actor, name, rec.Code, rec.Body)
	}
	return decode[fileJSON](e.t, rec).ID
}

var itemNames = map[string]string{
	"private": "private.txt", "shared": "Shared", "inside": "inside.txt", "public": "public.txt", "found": "found.txt",
}

// canModify mirrors the rule: full access, or edit on the containing folder.
func canModify(actor, item string) bool {
	if expectedAccess[actor][item] == store.AccessFull {
		return true
	}
	return item == "inside" && expectedAccess[actor]["shared"] >= store.AccessEdit
}

func TestFileAccessMatrix(t *testing.T) {
	e := newMatrixEnv(t)
	for _, actor := range actors {
		for item, id := range e.item {
			level := expectedAccess[actor][item]
			visible := level >= store.AccessView
			isDir := item == "shared"
			name := actor + "/" + item

			// Search finds an item exactly when it's visible (search returns files).
			if !isDir {
				rec := e.as(actor, http.MethodGet, "/api/files/search?q="+itemNames[item], nil, nil)
				found := strings.Contains(rec.Body.String(), `"name":"`+itemNames[item]+`"`)
				if rec.Code != http.StatusOK || found != visible {
					t.Errorf("%s search: %d found=%v, want found=%v", name, rec.Code, found, visible)
				}
			}

			// Listing a folder, and downloading a file: 200 when visible, else 404.
			if isDir {
				want := http.StatusNotFound
				if visible {
					want = http.StatusOK
				}
				if rec := e.as(actor, http.MethodGet, "/api/files?parent="+itoa(id), nil, nil); rec.Code != want {
					t.Errorf("%s list: %d, want %d", name, rec.Code, want)
				}
			} else {
				want := http.StatusNotFound
				if visible {
					want = http.StatusOK
				}
				if rec := e.as(actor, http.MethodGet, "/api/files/"+itoa(id)+"/download", nil, nil); rec.Code != want {
					t.Errorf("%s download: %d, want %d %s", name, rec.Code, want, rec.Body)
				}
			}

			// Public links: session only; then like download.
			if !isDir {
				body, _ := json.Marshal(map[string]any{"file_id": id})
				want := http.StatusNotFound
				switch {
				case actor == "adminKey":
					want = http.StatusForbidden
				case visible:
					want = http.StatusCreated
				}
				if rec := e.as(actor, http.MethodPost, "/api/presigned", body, nil); rec.Code != want {
					t.Errorf("%s public link: %d, want %d", name, rec.Code, want)
				}
			}

			// Favorites: session only; whatever is visible.
			{
				want := http.StatusNotFound
				switch {
				case actor == "adminKey":
					want = http.StatusForbidden
				case visible:
					want = http.StatusNoContent
				}
				if rec := e.as(actor, http.MethodPut, "/api/files/"+itoa(id)+"/favorite", nil, nil); rec.Code != want {
					t.Errorf("%s favorite: %d, want %d", name, rec.Code, want)
				}
			}

			// Adding into a folder: needs edit (and the upload privilege).
			if isDir {
				body, _ := json.Marshal(map[string]any{"name": "new-by-" + actor, "parent_id": id})
				want := http.StatusForbidden // view only
				switch {
				case actor == "viewerEdit":
					want = http.StatusForbidden // edit share, but no files.upload
				case !visible:
					want = http.StatusBadRequest // "parent folder not found"
				case level >= store.AccessEdit:
					want = http.StatusCreated
				}
				if rec := e.as(actor, http.MethodPost, "/api/files/folder", body, nil); rec.Code != want {
					t.Errorf("%s create folder inside: %d, want %d %s", name, rec.Code, want, rec.Body)
				}
				rec := e.as(actor, http.MethodPost, "/api/files/upload?parent="+itoa(id), []byte("x"),
					map[string]string{"X-Filename": "up-by-" + actor + ".txt"})
				if rec.Code != want {
					t.Errorf("%s upload inside: %d, want %d %s", name, rec.Code, want, rec.Body)
				}
			}

			// Who an item is shared with: its owner and files.all only.
			{
				want := http.StatusForbidden
				switch {
				case !visible:
					want = http.StatusNotFound
				case level == store.AccessFull:
					want = http.StatusOK
				}
				if rec := e.as(actor, http.MethodGet, "/api/files/"+itoa(id)+"/access", nil, nil); rec.Code != want {
					t.Errorf("%s get access: %d, want %d", name, rec.Code, want)
				}
				wantPut := want
				if actor == "viewerEdit" {
					wantPut = http.StatusForbidden // changing shares needs files.upload
				}
				if wantPut != http.StatusOK { // changing shares is checked where it's allowed, in sharing_test.go
					body, _ := json.Marshal(map[string]any{"entries": []any{}})
					if rec := e.as(actor, http.MethodPut, "/api/files/"+itoa(id)+"/access", body, nil); rec.Code != wantPut {
						t.Errorf("%s replace access: %d, want %d", name, rec.Code, wantPut)
					}
					body, _ = json.Marshal(map[string]any{"ids": []int64{id}, "remove": []map[string]any{{"principal_kind": "everyone"}}})
					if rec := e.as(actor, http.MethodPut, "/api/files/access", body, nil); rec.Code != wantPut {
						t.Errorf("%s bulk access: %d, want %d", name, rec.Code, wantPut)
					}
				}
			}

			// Renaming: 404 when invisible, 403 for read-only or not modifiable.
			body, _ := json.Marshal(map[string]any{"name": itemNames[item]}) // same name: no real change
			want := http.StatusForbidden
			switch {
			case actor == "viewerEdit":
				want = http.StatusForbidden // no files.upload: refused before access is checked
			case !visible:
				want = http.StatusNotFound
			case item == "found":
				want = http.StatusForbidden // discovered: read-only
			case canModify(actor, item):
				want = http.StatusNoContent
			}
			if rec := e.as(actor, http.MethodPut, "/api/files/"+itoa(id), body, nil); rec.Code != want {
				t.Errorf("%s rename: %d, want %d %s", name, rec.Code, want, rec.Body)
			}

			// Moving, to where it already is: the same rule. Where to, and what
			// moving away takes, are checked in move_test.go.
			var parent *int64
			if item == "inside" && want == http.StatusNoContent {
				parent = new(e.item["shared"])
			}
			body, _ = json.Marshal(map[string]any{"ids": []int64{id}, "parent_id": parent})
			if rec := e.as(actor, http.MethodPost, "/api/files/move", body, nil); rec.Code != want {
				t.Errorf("%s move: %d, want %d %s", name, rec.Code, want, rec.Body)
			}

			// Deleting, except where it would succeed (checked on fresh
			// environments below so the matrix keeps its items).
			wantDel := http.StatusForbidden
			switch {
			case actor == "viewerEdit":
				wantDel = http.StatusForbidden // no files.delete
			case !visible:
				wantDel = http.StatusNotFound
			case item == "found":
				wantDel = http.StatusForbidden
			case canModify(actor, item):
				continue
			}
			if rec := e.as(actor, http.MethodDelete, "/api/files/"+itoa(id), nil, nil); rec.Code != wantDel {
				t.Errorf("%s delete: %d, want %d %s", name, rec.Code, wantDel, rec.Body)
			}
		}
	}
}

// Deletes that are allowed, each on a fresh environment.
func TestAllowedDeletes(t *testing.T) {
	for _, c := range []struct{ actor, item string }{
		{"owner", "private"}, {"owner", "shared"}, {"admin", "private"},
		{"editUser", "inside"}, // edit on the folder: manage what's inside it
	} {
		e := newMatrixEnv(t)
		if rec := e.as(c.actor, http.MethodDelete, "/api/files/"+itoa(e.item[c.item]), nil, nil); rec.Code != http.StatusNoContent {
			t.Errorf("%s delete %s: %d %s", c.actor, c.item, rec.Code, rec.Body)
		}
	}
}

// Homes: each user's root lists what they own; files.all lists every root item.
func TestRootListingIsPerUser(t *testing.T) {
	e := newMatrixEnv(t)
	root := func(actor string) []string {
		var names []string
		for _, f := range decode[[]fileJSON](t, e.as(actor, http.MethodGet, "/api/files", nil, nil)) {
			names = append(names, f.Name)
		}
		return names
	}
	if got := strings.Join(root("owner"), ","); got != "Shared,private.txt,public.txt" {
		t.Errorf("owner's root = %s", got)
	}
	if got := root("stranger"); len(got) != 0 {
		t.Errorf("stranger's root = %v, want empty (shared items come in Shared with me)", got)
	}
	if got := strings.Join(root("admin"), ","); !strings.Contains(got, "Shared") || !strings.Contains(got, "private.txt") {
		t.Errorf("admin's root = %s, want every root item", got)
	}
	// An item uploaded into someone else's shared folder stays visible to
	// the folder's owner and audience, and manageable by its uploader.
	shared := e.item["shared"]
	mine := e.upload("editUser", &shared, "edit-user-file.txt")
	for _, actor := range []string{"owner", "viewUser", "teamUser", "editUser"} {
		if rec := e.as(actor, http.MethodGet, "/api/files/"+itoa(mine)+"/download", nil, nil); rec.Code != http.StatusOK {
			t.Errorf("%s download of a file uploaded into the shared folder: %d", actor, rec.Code)
		}
	}
	if rec := e.as("stranger", http.MethodGet, "/api/files/"+itoa(mine)+"/download", nil, nil); rec.Code != http.StatusNotFound {
		t.Errorf("stranger download: %d, want 404", rec.Code)
	}
}
