package api

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/unidisk/unidisk/internal/store"
)

type entryJSON struct {
	PrincipalKind string `json:"principal_kind"`
	PrincipalID   int64  `json:"principal_id"`
	Name          string `json:"name"`
	Permission    string `json:"permission"`
}

func (e *matrixEnv) entries(actor string, id int64) []string {
	e.t.Helper()
	rec := e.as(actor, http.MethodGet, "/api/files/"+itoa(id)+"/access", nil, nil)
	if rec.Code != http.StatusOK {
		e.t.Fatalf("%s get access %d: %d %s", actor, id, rec.Code, rec.Body)
	}
	var out []string
	for _, en := range decode[struct {
		Entries []entryJSON `json:"entries"`
	}](e.t, rec).Entries {
		out = append(out, en.PrincipalKind+":"+en.Name+":"+en.Permission)
	}
	sort.Strings(out)
	return out
}

func (e *matrixEnv) roleID(name string) int64 {
	e.t.Helper()
	r, err := e.store.RoleByName(context.Background(), name)
	if err != nil {
		e.t.Fatal(err)
	}
	return r.ID
}

func TestUploadVisibility(t *testing.T) {
	e := newMatrixEnv(t)
	team, view := e.roleID("Team"), e.userID("viewUser@test.local")

	// Custom: exactly the roles and users asked for.
	rec := e.as("owner", http.MethodPost, "/api/files/upload?visibility=custom&roles="+itoa(team)+"&users="+itoa(view)+"&permission=edit",
		[]byte("x"), map[string]string{"X-Filename": "c.txt"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("custom upload: %d %s", rec.Code, rec.Body)
	}
	c := decode[fileJSON](t, rec).ID
	if got := strings.Join(e.entries("owner", c), " "); got != "role:Team:edit user:viewUser@test.local:edit" {
		t.Errorf("custom entries = %s", got)
	}

	// At the root, nothing asked: private by default.
	p := e.upload("owner", nil, "default.txt")
	if got := e.entries("owner", p); len(got) != 0 {
		t.Errorf("default root upload entries = %v, want none (private)", got)
	}
	// The instance default can be "everyone"; changing only it keeps the threshold.
	body, _ := json.Marshal(map[string]any{"default_upload_visibility": "everyone"})
	if rec := e.do(http.MethodPut, "/api/settings", body, nil); rec.Code != http.StatusOK {
		t.Fatalf("settings: %d %s", rec.Code, rec.Body)
	}
	set := decode[map[string]any](t, e.do(http.MethodGet, "/api/settings", nil, nil))
	if set["default_upload_visibility"] != "everyone" || set["fill_threshold_pct"] != float64(80) {
		t.Errorf("settings after a partial update = %v", set)
	}
	ev := e.upload("owner", nil, "everyone-default.txt")
	if got := strings.Join(e.entries("owner", ev), " "); got != "everyone:Everyone:view" {
		t.Errorf("root upload with the everyone default = %s", got)
	}
	// An older client sending only the threshold doesn't reset the default.
	body, _ = json.Marshal(map[string]any{"fill_threshold_pct": 70})
	e.do(http.MethodPut, "/api/settings", body, nil)
	if set := decode[map[string]any](t, e.do(http.MethodGet, "/api/settings", nil, nil)); set["default_upload_visibility"] != "everyone" {
		t.Errorf("threshold-only update reset the default visibility: %v", set)
	}
	body, _ = json.Marshal(map[string]any{"default_upload_visibility": "public"})
	if rec := e.do(http.MethodPut, "/api/settings", body, nil); rec.Code != http.StatusBadRequest {
		t.Errorf("invalid default visibility: %d, want 400", rec.Code)
	}

	// Inside a folder, nothing asked: no entries, the folder's audience applies.
	shared := e.item["shared"]
	in := e.upload("owner", &shared, "inherits.txt")
	if got := e.entries("owner", in); len(got) != 0 {
		t.Errorf("upload inside a shared folder got entries %v, want none", got)
	}
	if c := e.as("viewUser", http.MethodGet, "/api/files/"+itoa(in)+"/download", nil, nil).Code; c != http.StatusOK {
		t.Errorf("the folder's audience downloads the inherited upload: %d", c)
	}
}

// Requests that can't be honoured are refused before anything is uploaded.
func TestUploadVisibilityIsCheckedBeforeUploading(t *testing.T) {
	e := newMatrixEnv(t)
	shared := e.item["shared"]
	uploads := func() int { return len(e.prov.Uploads()) }
	before := uploads()
	cases := []struct {
		actor, target string
		want          int
	}{
		{"editUser", "/api/files/upload?parent=" + itoa(shared) + "&visibility=everyone", http.StatusForbidden}, // not the folder's owner
		{"owner", "/api/files/upload?visibility=custom&roles=999999", http.StatusBadRequest},                    // unknown role
		{"owner", "/api/files/upload?visibility=custom", http.StatusBadRequest},                                 // nobody named
		{"owner", "/api/files/upload?visibility=friends", http.StatusBadRequest},
		{"owner", "/api/files/upload?visibility=everyone&permission=admin", http.StatusBadRequest},
		{"owner", "/api/files/upload?visibility=custom&users=abc", http.StatusBadRequest},
	}
	for _, c := range cases {
		if rec := e.as(c.actor, http.MethodPost, c.target, []byte("x"), map[string]string{"X-Filename": "v.txt"}); rec.Code != c.want {
			t.Errorf("%s %s: %d, want %d %s", c.actor, c.target, rec.Code, c.want, rec.Body)
		}
	}
	if n := uploads(); n != before {
		t.Errorf("%d objects reached the provider for refused requests", n-before)
	}
	// The same rules apply to folders.
	body, _ := json.Marshal(map[string]any{"name": "F", "parent_id": shared, "visibility": "everyone"})
	if rec := e.as("editUser", http.MethodPost, "/api/files/folder", body, nil); rec.Code != http.StatusForbidden {
		t.Errorf("editUser folder with a visibility inside the share: %d, want 403", rec.Code)
	}
	body, _ = json.Marshal(map[string]any{"name": "Team folder", "visibility": "custom", "roles": []int64{e.roleID("Team")}})
	rec := e.as("owner", http.MethodPost, "/api/files/folder", body, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("folder with a role visibility: %d %s", rec.Code, rec.Body)
	}
	if got := strings.Join(e.entries("owner", decode[fileJSON](t, rec).ID), " "); got != "role:Team:view" {
		t.Errorf("folder entries = %s", got)
	}
}

func TestManagingShares(t *testing.T) {
	e := newMatrixEnv(t)
	private := e.item["private"]
	put := func(actor string, id int64, entries ...map[string]any) int {
		body, _ := json.Marshal(map[string]any{"entries": entries})
		return e.as(actor, http.MethodPut, "/api/files/"+itoa(id)+"/access", body, nil).Code
	}
	if c := put("owner", private,
		map[string]any{"principal_kind": "user", "principal_id": e.userID("stranger@test.local"), "permission": "edit"},
		map[string]any{"principal_kind": "role", "principal_id": e.roleID("Team")}); c != http.StatusOK {
		t.Fatalf("owner replaces shares: %d", c)
	}
	if got := strings.Join(e.entries("owner", private), " "); got != "role:Team:view user:stranger@test.local:edit" {
		t.Errorf("entries = %s", got)
	}
	if c := e.as("stranger", http.MethodGet, "/api/files/"+itoa(private)+"/download", nil, nil).Code; c != http.StatusOK {
		t.Errorf("stranger after being shared with: %d", c)
	}
	// Replacing again: the old entries go.
	if c := put("owner", private); c != http.StatusOK || len(e.entries("owner", private)) != 0 {
		t.Errorf("replacing with nothing: %d %v", c, e.entries("owner", private))
	}
	// Invalid entries are refused as a whole.
	for _, bad := range []map[string]any{
		{"principal_kind": "user", "principal_id": 999999},
		{"principal_kind": "role", "principal_id": 0},
		{"principal_kind": "group", "principal_id": 1},
		{"principal_kind": "everyone", "permission": "owner"},
	} {
		if c := put("owner", private, bad); c != http.StatusBadRequest {
			t.Errorf("invalid entry %v: %d, want 400", bad, c)
		}
	}
	// Indexed content can be shared to view, never to edit.
	if c := put("admin", e.item["found"], map[string]any{"principal_kind": "everyone", "permission": "edit"}); c != http.StatusBadRequest {
		t.Errorf("edit share on indexed content: %d, want 400", c)
	}
	if c := put("admin", e.item["found"], map[string]any{"principal_kind": "everyone"}); c != http.StatusOK {
		t.Errorf("view share on indexed content: %d, want 200", c)
	}
	// Bulk: an admin makes several items private at once; all or nothing.
	body, _ := json.Marshal(map[string]any{"ids": []int64{e.item["public"], e.item["found"]}, "remove": []map[string]any{{"principal_kind": "everyone"}}})
	if rec := e.as("admin", http.MethodPut, "/api/files/access", body, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("bulk make private: %d %s", rec.Code, rec.Body)
	}
	if c := e.as("stranger", http.MethodGet, "/api/files/"+itoa(e.item["public"])+"/download", nil, nil).Code; c != http.StatusNotFound {
		t.Errorf("after making it private: %d, want 404", c)
	}
	body, _ = json.Marshal(map[string]any{"ids": []int64{e.item["private"], e.item["found"]}, "add": []map[string]any{{"principal_kind": "everyone"}}})
	if rec := e.as("owner", http.MethodPut, "/api/files/access", body, nil); rec.Code != http.StatusNotFound {
		t.Errorf("bulk with an item the owner can't see: %d, want 404", rec.Code)
	}
	if got := e.entries("owner", private); len(got) != 0 {
		t.Errorf("a refused bulk call changed the owner's item: %v", got)
	}
}

func TestSharedWithMeAndByMe(t *testing.T) {
	e := newMatrixEnv(t)
	shared := e.item["shared"]
	sub := e.folder("owner", &shared, "Sub")
	if err := e.store.Share(context.Background(), sub, store.PrincipalUser, e.userID("viewUser@test.local"), store.PermissionEdit, e.userID("owner@test.local")); err != nil {
		t.Fatal(err)
	}
	type sharedJSON struct {
		Name       string      `json:"name"`
		Permission string      `json:"permission"`
		SharedBy   string      `json:"shared_by"`
		Entries    []entryJSON `json:"entries"`
	}
	list := func(actor, which string) map[string]sharedJSON {
		rec := e.as(actor, http.MethodGet, "/api/files/shared-"+which, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s shared-%s: %d %s", actor, which, rec.Code, rec.Body)
		}
		out := map[string]sharedJSON{}
		for _, x := range decode[[]sharedJSON](t, rec) {
			out[x.Name] = x
		}
		return out
	}
	// viewUser: the shared folder once (not Sub, reached through it; not the
	// file inside), and the everyone-shared file.
	got := list("viewUser", "with-me")
	if len(got) != 2 || got["Shared"].Name == "" || got["public.txt"].Name == "" {
		t.Fatalf("viewUser shared with me = %v", got)
	}
	if got["Shared"].Permission != "view" || got["Shared"].SharedBy != "owner@test.local" {
		t.Errorf("Shared row = %+v", got["Shared"])
	}
	// The owner's own items aren't "shared with" them.
	if got := list("owner", "with-me"); len(got) != 0 {
		t.Errorf("owner shared with me = %v", got)
	}
	// An item shared lower down, in a folder the user can't reach otherwise,
	// is listed itself.
	if err := e.store.Unshare(context.Background(), shared, store.PrincipalUser, e.userID("viewUser@test.local")); err != nil {
		t.Fatal(err)
	}
	if got := list("viewUser", "with-me"); got["Sub"].Name == "" || got["Sub"].Permission != "edit" || got["Shared"].Name != "" {
		t.Errorf("after unsharing the top folder: %v", got)
	}
	// Shared by me: the owner's items with entries, with those entries.
	by := list("owner", "by-me")
	if len(by["Shared"].Entries) == 0 || len(by["public.txt"].Entries) != 1 || by["Sub"].Name == "" {
		t.Errorf("owner shared by me = %+v", by)
	}
	if got := list("viewUser", "by-me"); len(got) != 0 {
		t.Errorf("viewUser shared by me = %v", got)
	}
}

func TestDirectoryAndOwnerColumn(t *testing.T) {
	e := newMatrixEnv(t)
	dir := decode[struct {
		Users []struct {
			Email string `json:"email"`
		} `json:"users"`
		Roles []struct {
			Name string `json:"name"`
		} `json:"roles"`
	}](t, e.as("owner", http.MethodGet, "/api/directory?q=user", nil, nil))
	var emails []string
	for _, u := range dir.Users {
		emails = append(emails, u.Email)
	}
	sort.Strings(emails)
	if strings.Join(emails, ",") != "editUser@test.local,teamUser@test.local,viewUser@test.local" {
		t.Errorf("directory users for q=user = %v", emails)
	}
	if len(dir.Roles) < 4 {
		t.Errorf("directory roles = %v", dir.Roles)
	}
	if got := decode[map[string]any](t, e.as("owner", http.MethodGet, "/api/directory?q=owner", nil, nil))["users"]; len(got.([]any)) != 0 {
		t.Errorf("the directory lists the caller themselves: %v", got)
	}

	// files.all users see whose each root item is; others don't get the field.
	type rootJSON struct {
		Name  string `json:"name"`
		Owner string `json:"owner"`
	}
	owners := map[string]string{}
	for _, f := range decode[[]rootJSON](t, e.as("admin", http.MethodGet, "/api/files", nil, nil)) {
		owners[f.Name] = f.Owner
	}
	if owners["private.txt"] != "owner@test.local" || owners["Shared"] != "owner@test.local" {
		t.Errorf("admin root owners = %v", owners)
	}
	if strings.Contains(e.as("owner", http.MethodGet, "/api/files", nil, nil).Body.String(), `"owner"`) {
		t.Error("a non-admin root listing carries the owner field")
	}
}

// A read-only key can't change who sees its owner's files; a Viewer neither.
func TestChangingSharesNeedsAChangingPrivilege(t *testing.T) {
	e := newMatrixEnv(t)
	body, _ := json.Marshal(map[string]any{"name": "ro", "privileges": []string{"files.view", "files.download"}, "expires_in_days": 1})
	rec := e.as("owner", http.MethodPost, "/api/keys", body, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create key: %d %s", rec.Code, rec.Body)
	}
	e.tok["ownerReadKey"] = decode[map[string]any](t, rec)["key"].(string)
	private := e.item["private"]
	if c := e.as("ownerReadKey", http.MethodGet, "/api/files/"+itoa(private)+"/access", nil, nil).Code; c != http.StatusOK {
		t.Errorf("read-only key reads shares of its owner's file: %d, want 200", c)
	}
	body, _ = json.Marshal(map[string]any{"entries": []map[string]any{{"principal_kind": "everyone", "permission": "edit"}}})
	if c := e.as("ownerReadKey", http.MethodPut, "/api/files/"+itoa(private)+"/access", body, nil).Code; c != http.StatusForbidden {
		t.Errorf("read-only key replaces shares: %d, want 403", c)
	}
	body, _ = json.Marshal(map[string]any{"ids": []int64{private}, "add": []map[string]any{{"principal_kind": "everyone"}}})
	if c := e.as("ownerReadKey", http.MethodPut, "/api/files/access", body, nil).Code; c != http.StatusForbidden {
		t.Errorf("read-only key bulk-shares: %d, want 403", c)
	}
	if got := e.entries("owner", private); len(got) != 0 {
		t.Errorf("shares changed through a read-only key: %v", got)
	}
}

// Inside a folder, items follow its audience: "private" is refused rather
// than silently not honoured.
func TestPrivateInsideAFolderIsRefused(t *testing.T) {
	e := newMatrixEnv(t)
	shared := e.item["shared"]
	before := len(e.prov.Uploads())
	for _, actor := range []string{"owner", "editUser"} {
		rec := e.as(actor, http.MethodPost, "/api/files/upload?parent="+itoa(shared)+"&visibility=private", []byte("x"), map[string]string{"X-Filename": "p.txt"})
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s private inside a folder: %d, want 400", actor, rec.Code)
		}
	}
	if n := len(e.prov.Uploads()) - before; n != 0 {
		t.Errorf("%d refused uploads reached the provider", n)
	}
	if rec := e.as("owner", http.MethodPost, "/api/files/upload?visibility=private", []byte("x"), map[string]string{"X-Filename": "p.txt"}); rec.Code != http.StatusCreated {
		t.Errorf("private at the root: %d, want 201", rec.Code)
	}
}

// Requests can't be made big enough to tie up the server.
func TestShareRequestsAreBounded(t *testing.T) {
	e := newMatrixEnv(t)
	private := e.item["private"]
	many := make([]map[string]any, 101)
	for i := range many {
		many[i] = map[string]any{"principal_kind": "everyone"}
	}
	body, _ := json.Marshal(map[string]any{"ids": []int64{private}, "add": many})
	if c := e.as("owner", http.MethodPut, "/api/files/access", body, nil).Code; c != http.StatusBadRequest {
		t.Errorf("101 additions: %d, want 400", c)
	}
	body, _ = json.Marshal(map[string]any{"entries": many})
	if c := e.as("owner", http.MethodPut, "/api/files/"+itoa(private)+"/access", body, nil).Code; c != http.StatusBadRequest {
		t.Errorf("101 entries: %d, want 400", c)
	}
	big := []byte(`{"ids":[` + strings.Repeat("1,", 600000) + `1]}`)
	if c := e.as("owner", http.MethodPut, "/api/files/access", big, nil).Code; c != http.StatusRequestEntityTooLarge {
		t.Errorf("1.2 MB body: %d, want 413", c)
	}
	// Repeated ids count once.
	ids := make([]int64, 1500)
	for i := range ids {
		ids[i] = private
	}
	body, _ = json.Marshal(map[string]any{"ids": ids, "add": []map[string]any{{"principal_kind": "everyone"}}})
	if c := e.as("owner", http.MethodPut, "/api/files/access", body, nil).Code; c != http.StatusNoContent {
		t.Errorf("one id repeated 1500 times: %d, want 204", c)
	}
}

// Shared with me: role shares, role changes, the newest sharer, no parent
// id for folders the user can't open, and dates that don't move when
// nothing changed.
func TestSharedWithMeRolesAndSharers(t *testing.T) {
	e := newMatrixEnv(t)
	ctx := context.Background()
	private := e.item["private"]
	team := e.roleID("Team")
	type row struct {
		Name       string `json:"name"`
		SharedBy   string `json:"shared_by"`
		ParentID   *int64 `json:"parent_id"`
		Permission string `json:"permission"`
	}
	list := func(actor string) map[string]row {
		out := map[string]row{}
		for _, x := range decode[[]row](t, e.as(actor, http.MethodGet, "/api/files/shared-with-me", nil, nil)) {
			out[x.Name] = x
		}
		return out
	}
	if err := e.store.Share(ctx, private, store.PrincipalRole, team, store.PermissionView, e.userID("owner@test.local")); err != nil {
		t.Fatal(err)
	}
	if err := e.store.Share(ctx, private, store.PrincipalUser, e.userID("teamUser@test.local"), store.PermissionEdit, e.adminID); err != nil {
		t.Fatal(err)
	}
	got := list("teamUser")["private.txt"]
	if got.Name == "" || got.SharedBy != "admin@test.local" || got.Permission != "edit" {
		t.Errorf("teamUser's row = %+v, want shared by the admin (newest), edit", got)
	}
	shared := e.item["shared"]
	inner := e.folder("owner", &shared, "Inner")
	if err := e.store.Share(ctx, inner, store.PrincipalUser, e.userID("stranger@test.local"), store.PermissionView, 0); err != nil {
		t.Fatal(err)
	}
	if r := list("stranger")["Inner"]; r.Name == "" || r.ParentID != nil {
		t.Errorf("stranger's Inner row = %+v, want listed without a parent id", r)
	}
	// Leaving the role removes the role share from the list.
	if err := e.store.Unshare(ctx, private, store.PrincipalUser, e.userID("teamUser@test.local")); err != nil {
		t.Fatal(err)
	}
	if list("teamUser")["private.txt"].Name == "" {
		t.Fatal("role share missing")
	}
	if err := e.store.SetUserRole(ctx, e.userID("teamUser@test.local"), e.roleID("Viewer")); err != nil {
		t.Fatal(err)
	}
	if list("teamUser")["private.txt"].Name != "" {
		t.Error("after leaving the role, the role share is still listed")
	}
	// Re-saving the same shares keeps their dates.
	before := e.as("owner", http.MethodGet, "/api/files/"+itoa(private)+"/access", nil, nil).Body.String()
	body, _ := json.Marshal(map[string]any{"entries": []map[string]any{{"principal_kind": "role", "principal_id": team}}})
	if c := e.as("owner", http.MethodPut, "/api/files/"+itoa(private)+"/access", body, nil).Code; c != http.StatusOK {
		t.Fatalf("re-save: %d", c)
	}
	if after := e.as("owner", http.MethodGet, "/api/files/"+itoa(private)+"/access", nil, nil).Body.String(); after != before {
		t.Errorf("re-saving unchanged shares changed them:\n%s\n%s", before, after)
	}
}

// The share picker is for people in the app: no API keys, no listing
// everyone with one-letter searches.
func TestDirectoryLimits(t *testing.T) {
	e := newMatrixEnv(t)
	users := func(actor, q string) (int, int) {
		rec := e.as(actor, http.MethodGet, "/api/directory?q="+q, nil, nil)
		if rec.Code != http.StatusOK {
			return rec.Code, -1
		}
		return rec.Code, len(decode[map[string][]any](t, rec)["users"])
	}
	if _, n := users("owner", "e"); n != 0 {
		t.Errorf("one-letter search returned %d users, want 0", n)
	}
	if _, n := users("owner", "er"); n <= 0 {
		t.Error("two-letter search returned nobody")
	}
	if c, _ := users("adminKey", "user"); c != http.StatusForbidden {
		t.Errorf("API key: %d, want 403", c)
	}
}

// Listings, search and shared folders tell a client what the caller can do
// with each item, and it matches what the server then allows.
func TestListingsSayWhatTheCallerCanDo(t *testing.T) {
	e := newMatrixEnv(t)
	shared := e.item["shared"]
	type view struct {
		ID        int64  `json:"id"`
		Name      string `json:"name"`
		Access    string `json:"access"`
		CanModify bool   `json:"can_modify"`
		Shared    bool   `json:"shared"`
	}
	get := func(actor, target string) map[string]view {
		t.Helper()
		out := map[string]view{}
		for _, v := range decode[[]view](t, e.as(actor, http.MethodGet, target, nil, nil)) {
			out[v.Name] = v
		}
		return out
	}
	levels := map[string]string{"owner": "full", "admin": "full", "editUser": "edit", "viewUser": "view", "teamUser": "view"}
	for actor, want := range levels {
		for _, target := range []string{"/api/files?parent=" + itoa(shared), "/api/files/search?q=inside"} {
			v := get(actor, target)["inside.txt"]
			if v.Access != want || v.CanModify != canModify(actor, "inside") {
				t.Errorf("%s %s: %+v, want access %s, can_modify %v", actor, target, v, want, canModify(actor, "inside"))
			}
		}
	}
	// The root shows which items are shared; people a file is shared with
	// aren't told about its other shares.
	root := get("owner", "/api/files")
	if !root["Shared"].Shared || !root["public.txt"].Shared || root["private.txt"].Shared {
		t.Errorf("owner's root shared flags = %+v", root)
	}
	// What's inside a shared folder is shared too, wherever it's listed; only
	// who manages it is told.
	for _, target := range []string{"/api/files?parent=" + itoa(shared), "/api/files/search?q=inside"} {
		for actor, want := range map[string]bool{"owner": true, "admin": true, "editUser": false} {
			if got := get(actor, target)["inside.txt"].Shared; got != want {
				t.Errorf("%s %s: inside.txt shared = %v, want %v", actor, target, got, want)
			}
		}
	}
	if v := get("stranger", "/api/files/search?q=public")["public.txt"]; v.Access != "view" || v.CanModify || v.Shared {
		t.Errorf("stranger's public.txt = %+v, want view only, no shared flag", v)
	}
	// Indexed content is never modifiable, even for files.all.
	if v := get("admin", "/api/files/search?q=found")["found.txt"]; v.Access != "full" || v.CanModify {
		t.Errorf("admin's found.txt = %+v, want full access but not modifiable", v)
	}
	// An item shared for more than its folder says so.
	if err := e.store.Share(context.Background(), e.folder("owner", &shared, "Drop"), store.PrincipalUser, e.userID("viewUser@test.local"), store.PermissionEdit, 0); err != nil {
		t.Fatal(err)
	}
	if v := get("viewUser", "/api/files?parent="+itoa(shared))["Drop"]; v.Access != "edit" || v.CanModify {
		t.Errorf("viewUser's Drop = %+v, want edit inside, but not modifiable itself", v)
	}
	// The shared lists say it too: an edit share still doesn't make the
	// shared item itself modifiable; the owner's own items are.
	if v := get("editUser", "/api/files/shared-with-me")["Shared"]; v.Access != "edit" || v.CanModify || v.Shared {
		t.Errorf("editUser's shared-with-me row = %+v, want edit, not modifiable", v)
	}
	if v := get("owner", "/api/files/shared-by-me")["Shared"]; v.Access != "full" || !v.CanModify || !v.Shared {
		t.Errorf("owner's shared-by-me row = %+v, want full and modifiable", v)
	}
	if err := e.store.Share(context.Background(), shared, store.PrincipalUser, e.adminID, store.PermissionView, 0); err != nil {
		t.Fatal(err)
	}
	if v := get("admin", "/api/files/shared-with-me")["Shared"]; v.Access != "full" || !v.CanModify {
		t.Errorf("admin's shared-with-me row = %+v, want full (files.all)", v)
	}
	// files.all: everyone's items by default, only their own with owner=me.
	e.upload("admin", nil, "admins.txt")
	if mine := get("admin", "/api/files?owner=me"); len(mine) != 1 || mine["admins.txt"].Name == "" {
		t.Errorf("admin's own root = %v", mine)
	}
	if all := get("admin", "/api/files"); all["private.txt"].Name == "" || all["admins.txt"].Name == "" {
		t.Errorf("admin's full root = %v", all)
	}
	if got := get("stranger", "/api/files?owner=all"); len(got) != 0 {
		t.Errorf("owner=all widened a stranger's root: %v", got)
	}
}

// The share dialog can say an item is also visible through a folder above.
func TestAccessListsInheritedShares(t *testing.T) {
	e := newMatrixEnv(t)
	got := decode[struct {
		Entries   []entryJSON `json:"entries"`
		Inherited []struct {
			entryJSON
			FolderID   int64  `json:"folder_id"`
			FolderName string `json:"folder_name"`
		} `json:"inherited"`
	}](t, e.as("owner", http.MethodGet, "/api/files/"+itoa(e.item["inside"])+"/access", nil, nil))
	if len(got.Entries) != 0 || len(got.Inherited) != 4 {
		t.Fatalf("inside.txt: own %v, inherited %v; want none of its own and Shared's four", got.Entries, got.Inherited)
	}
	for _, in := range got.Inherited {
		if in.FolderID != e.item["shared"] || in.FolderName != "Shared" || in.Name == "" {
			t.Errorf("inherited entry = %+v", in)
		}
	}
}
