package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/unidisk/unidisk/internal/store"
)

// Cases beyond the main matrix: nested and deep shares, edit shares by role
// and to everyone, files.all through a custom role and an API key, and
// public links after a share is revoked.

func (e *matrixEnv) rename(actor string, id int64, name string) int {
	body, _ := json.Marshal(map[string]any{"name": name})
	return e.as(actor, http.MethodPut, "/api/files/"+itoa(id), body, nil).Code
}

func (e *matrixEnv) userID(email string) int64 {
	e.t.Helper()
	u, err := e.store.UserByEmail(context.Background(), email)
	if err != nil {
		e.t.Fatal(err)
	}
	return u.ID
}

// A folder shared with edit, nested in a private folder: the grantee manages
// what's inside it but not the shared folder itself; the tree's owner
// manages everything, including the grantee's uploads.
func TestNestedEditShare(t *testing.T) {
	e := newMatrixEnv(t)
	ctx := context.Background()
	private := e.folder("owner", nil, "Private")
	nested := e.folder("owner", &private, "Nested")
	if err := e.store.Share(ctx, nested, store.PrincipalUser, e.userID("editUser@test.local"), store.PermissionEdit, 0); err != nil {
		t.Fatal(err)
	}
	if c := e.rename("editUser", nested, "Renamed"); c != http.StatusForbidden {
		t.Errorf("grantee renames the shared folder itself: %d, want 403", c)
	}
	if c := e.as("editUser", http.MethodDelete, "/api/files/"+itoa(nested), nil, nil).Code; c != http.StatusForbidden {
		t.Errorf("grantee deletes the shared folder itself: %d, want 403", c)
	}
	if c := e.as("editUser", http.MethodGet, "/api/files?parent="+itoa(private), nil, nil).Code; c != http.StatusNotFound {
		t.Errorf("grantee lists the private parent: %d, want 404", c)
	}
	up := e.upload("editUser", &nested, "grantee.txt")
	if c := e.rename("editUser", up, "grantee-renamed.txt"); c != http.StatusNoContent {
		t.Errorf("grantee renames their upload inside: %d, want 204", c)
	}
	if c := e.as("owner", http.MethodDelete, "/api/files/"+itoa(up), nil, nil).Code; c != http.StatusNoContent {
		t.Errorf("tree owner deletes the grantee's upload: %d, want 204", c)
	}
}

// Shares cover everything below, however deep.
func TestShareInheritsDeep(t *testing.T) {
	e := newMatrixEnv(t)
	shared := e.item["shared"]
	sub := e.folder("owner", &shared, "Sub")
	deeper := e.folder("owner", &sub, "Deeper")
	deep := e.upload("owner", &deeper, "deep.txt")
	for actor, want := range map[string]int{"viewUser": 200, "teamUser": 200, "editUser": 200, "stranger": 404, "adminKey": 404} {
		if c := e.as(actor, http.MethodGet, "/api/files/"+itoa(deep)+"/download", nil, nil).Code; c != want {
			t.Errorf("%s download two levels below the share: %d, want %d", actor, c, want)
		}
	}
	if !strings.Contains(e.as("viewUser", http.MethodGet, "/api/files/search?q=deep", nil, nil).Body.String(), "deep.txt") {
		t.Error("viewUser can't find a deep file by search")
	}
}

// Edit shares through a role and to everyone allow adding and changing
// inside, never the shared item itself.
func TestEditSharesByRoleAndEveryone(t *testing.T) {
	e := newMatrixEnv(t)
	ctx := context.Background()
	team, err := e.store.RoleByName(ctx, "Team")
	if err != nil {
		t.Fatal(err)
	}
	shared := e.item["shared"]
	if c := e.as("teamUser", http.MethodPost, "/api/files/upload?parent="+itoa(shared), []byte("x"), map[string]string{"X-Filename": "t.txt"}).Code; c != http.StatusForbidden {
		t.Errorf("role view share, upload: %d, want 403", c)
	}
	if err := e.store.Share(ctx, shared, store.PrincipalRole, team.ID, store.PermissionEdit, 0); err != nil {
		t.Fatal(err)
	}
	e.upload("teamUser", &shared, "t.txt") // fatal unless 201

	open := e.folder("owner", nil, "Open")
	if err := e.store.Share(ctx, open, store.PrincipalEveryone, 0, store.PermissionEdit, 0); err != nil {
		t.Fatal(err)
	}
	mine := e.upload("stranger", &open, "s.txt")
	if c := e.rename("stranger", mine, "s2.txt"); c != http.StatusNoContent {
		t.Errorf("everyone-edit, rename inside: %d, want 204", c)
	}
	if c := e.rename("stranger", open, "Closed"); c != http.StatusForbidden {
		t.Errorf("everyone-edit, rename the shared folder: %d, want 403", c)
	}
}

// files.all from a custom role, and from an API key that carries it; a key
// can't be given files.all by a user who doesn't have it.
func TestFilesAllThroughRolesAndKeys(t *testing.T) {
	e := newMatrixEnv(t)
	ctx := context.Background()
	auditor, err := e.store.CreateRole(ctx, "Auditor", []store.Privilege{store.PrivFilesView, store.PrivFilesDownload, store.PrivFilesAll})
	if err != nil {
		t.Fatal(err)
	}
	u, err := e.store.CreateUser(ctx, "auditor@test.local", "x", auditor.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	e.tok["auditor"], _ = e.tokens.Issue(u.ID)
	if c := e.as("auditor", http.MethodGet, "/api/files/"+itoa(e.item["private"])+"/download", nil, nil).Code; c != http.StatusOK {
		t.Errorf("custom role with files.all downloads a private file: %d", c)
	}
	if c := e.rename("auditor", e.item["private"], "x.txt"); c != http.StatusForbidden {
		t.Errorf("files.all without files.upload renames: %d, want 403 (privileges stay a ceiling)", c)
	}

	newKey := func(actor string, privs ...string) (string, []string) {
		body, _ := json.Marshal(map[string]any{"name": "k", "privileges": privs, "expires_in_days": 1})
		rec := e.as(actor, http.MethodPost, "/api/keys", body, nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("%s create key: %d %s", actor, rec.Code, rec.Body)
		}
		out := decode[struct {
			Key    string `json:"key"`
			APIKey struct {
				Privileges []string `json:"privileges"`
			} `json:"api_key"`
		}](t, rec)
		return out.Key, out.APIKey.Privileges
	}
	key, _ := newKey("admin", "files.view", "files.download", "files.all")
	e.tok["adminAllKey"] = key
	if c := e.as("adminAllKey", http.MethodGet, "/api/files/"+itoa(e.item["private"])+"/download", nil, nil).Code; c != http.StatusOK {
		t.Errorf("admin key with files.all downloads a private file: %d", c)
	}
	_, privs := newKey("owner", "files.view", "files.all")
	if strings.Contains(strings.Join(privs, ","), "files.all") {
		t.Errorf("a user without files.all minted a key with it: %v", privs)
	}
}

// A public link stops working, and leaves its creator's list, when the
// creator can no longer see the file.
func TestPublicLinksFollowTheCreatorsAccess(t *testing.T) {
	e := newMatrixEnv(t)
	ctx := context.Background()
	body, _ := json.Marshal(map[string]any{"file_id": e.item["inside"]})
	rec := e.as("viewUser", http.MethodPost, "/api/presigned", body, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create link: %d %s", rec.Code, rec.Body)
	}
	token := decode[map[string]any](t, rec)["token"].(string)
	public := func() int { // anonymous, as anyone with the link
		rec := httptest.NewRecorder()
		e.handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/s/"+token, nil))
		return rec.Code
	}
	listed := func() bool {
		return strings.Contains(e.as("viewUser", http.MethodGet, "/api/presigned", nil, nil).Body.String(), token)
	}
	if c := public(); c != http.StatusOK || !listed() {
		t.Fatalf("while shared: public %d, listed %v", c, listed())
	}
	if err := e.store.Unshare(ctx, e.item["shared"], store.PrincipalUser, e.userID("viewUser@test.local")); err != nil {
		t.Fatal(err)
	}
	if c := public(); c != http.StatusNotFound {
		t.Errorf("after the share is revoked, the public link: %d, want 404", c)
	}
	if listed() {
		t.Error("after the share is revoked, the link is still listed (with the file's name)")
	}
}

// The owner sees and can stop every public link to their file, also those
// made by people it's shared with; others only deal with their own.
func TestOwnersManageAllLinksToTheirFiles(t *testing.T) {
	e := newMatrixEnv(t)
	type link struct {
		ID        int64  `json:"id"`
		CreatedBy string `json:"created_by"`
		Working   bool   `json:"working"`
	}
	create := func(actor string) int64 {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"file_id": e.item["inside"]})
		return decode[link](t, e.as(actor, http.MethodPost, "/api/presigned", body, nil)).ID
	}
	list := func(actor string) []link {
		t.Helper()
		return decode[[]link](t, e.as(actor, http.MethodGet, "/api/presigned?file_id="+itoa(e.item["inside"]), nil, nil))
	}
	remove := func(actor string, id int64) int {
		return e.as(actor, http.MethodDelete, "/api/presigned/"+itoa(id), nil, nil).Code
	}
	view, edit, own := create("viewUser"), create("editUser"), create("owner")

	if got := list("owner"); len(got) != 3 || got[2].ID != view || got[2].CreatedBy != "viewUser@test.local" {
		t.Errorf("owner sees %+v, want all three links with who made them", got)
	}
	if got := list("admin"); len(got) != 3 {
		t.Errorf("admin sees %+v, want all three", got)
	}
	if got := list("editUser"); len(got) != 1 || got[0].ID != edit {
		t.Errorf("editUser sees %+v, want only their own", got)
	}
	if rec := e.as("stranger", http.MethodGet, "/api/presigned?file_id="+itoa(e.item["inside"]), nil, nil); rec.Code != http.StatusNotFound {
		t.Errorf("stranger lists links: %d, want 404", rec.Code)
	}
	if rec := e.as("owner", http.MethodGet, "/api/presigned?file_id=x", nil, nil); rec.Code != http.StatusBadRequest {
		t.Errorf("bad file_id: %d, want 400", rec.Code)
	}
	// A link that stopped with its creator's access still shows to the owner,
	// who can remove it before it could come back.
	if err := e.store.Unshare(context.Background(), e.item["shared"], store.PrincipalUser, e.userID("viewUser@test.local")); err != nil {
		t.Fatal(err)
	}
	if got := list("owner"); len(got) != 3 || got[2].Working || !got[1].Working || !got[0].Working {
		t.Errorf("after unsharing with viewUser the owner sees %+v, want their link listed as not working", got)
	}
	for _, actor := range []string{"stranger", "editUser"} {
		if c := remove(actor, own); c != http.StatusNotFound {
			t.Errorf("%s removes the owner's link: %d, want 404", actor, c)
		}
	}
	if c := remove("owner", view); c != http.StatusNoContent {
		t.Errorf("owner removes viewUser's link: %d", c)
	}
	if c := remove("editUser", edit); c != http.StatusNoContent {
		t.Errorf("editUser removes their own link: %d", c)
	}
	if c := remove("admin", own); c != http.StatusNoContent {
		t.Errorf("admin removes the owner's link: %d", c)
	}
	if got := list("owner"); len(got) != 0 {
		t.Errorf("links left: %+v", got)
	}
}

// Uploading a name the folder already holds says so, sends nothing to the
// provider and leaves the existing file alone. Top-level names may repeat.
func TestUploadToATakenName(t *testing.T) {
	e := newMatrixEnv(t)
	up := func(target string) *httptest.ResponseRecorder {
		return e.as("owner", http.MethodPost, target, []byte("other content"), map[string]string{"X-Filename": "inside.txt"})
	}
	rec := up("/api/files/upload?parent=" + itoa(e.item["shared"]))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "already exists") {
		t.Errorf("taken name: %d %s, want 409 saying so", rec.Code, rec.Body)
	}
	if got := e.as("owner", http.MethodGet, "/api/files/"+itoa(e.item["inside"])+"/download", nil, nil).Body.String(); got != "content of inside.txt" {
		t.Errorf("existing file now holds %q", got)
	}
	for range 2 {
		if rec := up("/api/files/upload"); rec.Code != http.StatusCreated {
			t.Errorf("same name at the top level: %d %s", rec.Code, rec.Body)
		}
	}
	// Two uploads racing for one name: the database decides, with the same error.
	parent := e.item["shared"]
	if _, err := e.store.CreateFile(context.Background(), &store.File{UserID: e.adminID, ParentID: &parent, Name: "inside.txt"}); !errors.Is(err, store.ErrNameTaken) {
		t.Errorf("CreateFile on a taken name: %v, want ErrNameTaken", err)
	}
}
