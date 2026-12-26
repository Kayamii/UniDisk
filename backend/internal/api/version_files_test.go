package api

import (
	"net/http"
	"strings"
	"testing"
)

type versionsJSON struct {
	Current  versionJSON   `json:"current"`
	Versions []versionJSON `json:"versions"`
	Can      bool          `json:"can_delete"`
	Keep     int           `json:"keep"`
}

type versionJSON struct {
	ID         int64  `json:"id"`
	UploadedBy string `json:"uploaded_by"`
}

func (e *matrixEnv) replace(actor string, id int64, content string) int {
	return e.as(actor, http.MethodPut, "/api/files/"+itoa(id)+"/content", []byte(content), nil).Code
}

func (e *matrixEnv) versions(actor string, id int64) versionsJSON {
	e.t.Helper()
	rec := e.as(actor, http.MethodGet, "/api/files/"+itoa(id)+"/versions", nil, nil)
	if rec.Code != http.StatusOK {
		e.t.Fatalf("%s lists the versions: %d %s", actor, rec.Code, rec.Body)
	}
	return decode[versionsJSON](e.t, rec)
}

func (e *matrixEnv) body(actor, target string) string {
	e.t.Helper()
	rec := e.as(actor, http.MethodGet, target, nil, nil)
	if rec.Code != http.StatusOK {
		return http.StatusText(rec.Code)
	}
	return rec.Body.String()
}

func TestFileVersions(t *testing.T) {
	e := newMatrixEnv(t)
	id := e.item["inside"]
	file := "/api/files/" + itoa(id)
	if c := e.replace("editUser", id, "second"); c != http.StatusOK {
		t.Fatalf("an editor replaces the content: %d", c)
	}
	if got := e.body("viewUser", file+"/download"); got != "second" {
		t.Errorf("who it's shared with gets %q", got)
	}
	list := e.versions("owner", id)
	if len(list.Versions) != 1 || list.Current.UploadedBy != "editUser@test.local" || list.Versions[0].UploadedBy != "owner@test.local" || !list.Can || list.Keep != 10 {
		t.Fatalf("the owner sees %+v", list)
	}
	if l := e.versions("editUser", id); l.Current.UploadedBy != "editUser@test.local" || l.Versions[0].UploadedBy != "" || l.Can {
		t.Errorf("the editor sees %+v; only their own name is theirs to know", l)
	}
	old := file + "/versions/" + itoa(list.Versions[0].ID)
	if got := e.body("editUser", old+"/download"); got != "content of inside.txt" {
		t.Errorf("the first version: %q", got)
	}

	// Who can't change the file doesn't get to its versions.
	for actor, want := range map[string]int{"viewUser": 403, "teamUser": 403, "stranger": 404, "adminKey": 404} {
		for _, req := range [][2]string{
			{http.MethodPut, file + "/content"}, {http.MethodGet, file + "/versions"},
			{http.MethodGet, old + "/download"}, {http.MethodPost, old + "/restore"}, {http.MethodDelete, old},
		} {
			if c := e.code(actor, req[0], req[1]); c != want {
				t.Errorf("%s %s %s: %d, want %d", actor, req[0], req[1], c, want)
			}
		}
	}
	// A Viewer with an edit share lacks the privileges to change anything.
	if a, b, c := e.replace("viewerEdit", id, "x"), e.code("viewerEdit", http.MethodPost, old+"/restore"), e.code("viewerEdit", http.MethodDelete, old); a != 403 || b != 403 || c != 403 {
		t.Errorf("viewerEdit: %d %d %d", a, b, c)
	}
	if c := e.code("editUser", http.MethodDelete, old); c != http.StatusForbidden {
		t.Errorf("an editor deletes a version: %d", c)
	}
	// A version belongs to its file: another file's id doesn't open it.
	if got := e.body("owner", "/api/files/"+itoa(e.item["private"])+"/versions/"+itoa(list.Versions[0].ID)+"/download"); got != "Not Found" {
		t.Errorf("through another file: %q", got)
	}
	for item, want := range map[string]int{"shared": 400, "found": 403} {
		if c := e.replace("admin", e.item[item], "x"); c != want {
			t.Errorf("replace %s: %d, want %d", item, c, want)
		}
		if c := e.code("admin", http.MethodGet, "/api/files/"+itoa(e.item[item])+"/versions"); c != want {
			t.Errorf("versions of %s: %d, want %d", item, c, want)
		}
	}

	if c := e.code("editUser", http.MethodPost, old+"/restore"); c != http.StatusOK {
		t.Fatalf("restore: %d", c)
	}
	if got := e.body("viewUser", file+"/download"); got != "content of inside.txt" {
		t.Errorf("after restoring: %q", got)
	}
	if c := e.code("owner", http.MethodPost, old+"/restore"); c != http.StatusNotFound {
		t.Errorf("restored twice: %d", c)
	}
	list = e.versions("owner", id)
	last := file + "/versions/" + itoa(list.Versions[0].ID)
	if got := e.body("owner", last+"/download"); len(list.Versions) != 1 || got != "second" {
		t.Errorf("what it replaced: %+v %q", list.Versions, got)
	}

	// In the recycle bin nobody gets to them; restored, they're back.
	if c := e.code("owner", http.MethodDelete, file); c != http.StatusNoContent {
		t.Fatal(c)
	}
	if a, b := e.body("owner", last+"/download"), e.replace("owner", id, "x"); a != "Not Found" || b != 404 {
		t.Errorf("in the recycle bin: %q %d", a, b)
	}
	e.code("owner", http.MethodPost, "/api/trash/"+itoa(id)+"/restore")
	if got := e.body("owner", last+"/download"); got != "second" {
		t.Errorf("back again: %q", got)
	}
	if c := e.code("owner", http.MethodDelete, last); c != http.StatusNoContent || len(e.prov.Deletes()) != 1 {
		t.Errorf("the owner deletes a version: %d, %v", c, e.prov.Deletes())
	}
	if c := e.code("owner", http.MethodDelete, last); c != http.StatusNotFound {
		t.Errorf("deleted twice: %d", c)
	}
}

func TestUploadOnConflict(t *testing.T) {
	e := newMatrixEnv(t)
	shared, inside := e.item["shared"], e.item["inside"]
	up := func(actor, name, query string) (int, string, int64) {
		rec := e.as(actor, http.MethodPost, "/api/files/upload?"+query, []byte("new"), map[string]string{"X-Filename": name})
		if rec.Code >= 300 {
			return rec.Code, rec.Body.String(), 0
		}
		f := decode[fileJSON](t, rec)
		return rec.Code, f.Name, f.ID
	}
	in := "parent=" + itoa(shared)
	for _, q := range []string{in, in + "&on_conflict=error"} {
		if c, _, _ := up("owner", "inside.txt", q); c != http.StatusConflict {
			t.Errorf("%s: %d, want a conflict as before", q, c)
		}
	}
	if c, _, _ := up("owner", "inside.txt", in+"&on_conflict=maybe"); c != http.StatusBadRequest {
		t.Errorf("unknown value: %d", c)
	}
	if c, name, id := up("editUser", "inside.txt", in+"&on_conflict=version"); c != http.StatusOK || name != "inside.txt" || id != inside {
		t.Errorf("version: %d %s %d", c, name, id)
	}
	if c, name, id := up("editUser", "inside.txt", in+"&on_conflict=rename"); c != http.StatusCreated || name != "inside (2).txt" || id == inside {
		t.Errorf("rename: %d %s", c, name)
	}
	if c, name, _ := up("owner", "fresh.txt", in+"&on_conflict=version"); c != http.StatusCreated || name != "fresh.txt" {
		t.Errorf("version of nothing: %d %s", c, name)
	}
	if c, _, _ := up("viewUser", "inside.txt", in+"&on_conflict=version"); c != http.StatusForbidden {
		t.Errorf("a viewer: %d", c)
	}
	sub := e.folder("owner", &shared, "Sub")
	if c, body, _ := up("owner", "Sub", in+"&on_conflict=version"); c != http.StatusConflict || !strings.Contains(body, "folder") {
		t.Errorf("a folder of that name: %d %s", c, body)
	}

	// At the top level only the caller's own items count, for the admin too.
	if c, _, id := up("owner", "private.txt", "on_conflict=version"); c != http.StatusOK || id != e.item["private"] {
		t.Errorf("own top level: %d", c)
	}
	if c, _, id := up("admin", "private.txt", "on_conflict=version"); c != http.StatusCreated || id == e.item["private"] {
		t.Errorf("someone else's top level: %d", c)
	}
	if c, name, _ := up("owner", "Shared", "on_conflict=version"); c != http.StatusCreated || name != "Shared" {
		t.Errorf("names may repeat at the top level: %d %s", c, name)
	}

	conflicts := func(actor, body string) string {
		rec := e.as(actor, http.MethodPost, "/api/files/conflicts", []byte(body), nil)
		return strings.TrimSpace(rec.Body.String())
	}
	if got, want := conflicts("editUser", `{"parent_id":`+itoa(shared)+`,"names":["inside.txt","Sub","none"]}`),
		`[{"id":`+itoa(sub)+`,"name":"Sub","is_dir":true},{"id":`+itoa(inside)+`,"name":"inside.txt","is_dir":false}]`; got != want {
		t.Errorf("conflicts: %s\nwant %s", got, want)
	}
	if got := conflicts("stranger", `{"parent_id":`+itoa(shared)+`,"names":["inside.txt"]}`); strings.Contains(got, `"id"`) || !strings.Contains(got, "not found") {
		t.Errorf("a stranger learns %s", got)
	}
	if got := conflicts("admin", `{"names":["public.txt"]}`); got != "[]" {
		t.Errorf("someone else's top level: %s", got)
	}
	if got := conflicts("owner", `{"names":[]}`); !strings.Contains(got, "error") {
		t.Errorf("no names: %s", got)
	}
}

// Older versions are UniDisk's own objects: a scan that finds them in the
// account doesn't add them as files.
func TestScansLeaveVersionsAlone(t *testing.T) {
	e := newMatrixEnv(t)
	e.replace("owner", e.item["private"], "second")
	accounts := decode[[]struct {
		ID int64 `json:"id"`
	}](t, e.do(http.MethodGet, "/api/accounts", nil, nil))
	if rec := e.do(http.MethodPost, "/api/accounts/"+itoa(accounts[0].ID)+"/scan", nil, nil); rec.Code != http.StatusAccepted {
		t.Fatal(rec.Code)
	}
	e.scanner.Wait()
	found := decode[[]fileJSON](t, e.do(http.MethodGet, "/api/files/search?q=private.txt", nil, nil))
	if len(found) != 1 || found[0].ID != e.item["private"] {
		t.Errorf("after a scan: %+v", found)
	}
}

func TestVersionSettings(t *testing.T) {
	e := newTestEnv(t)
	for body, want := range map[string]int{
		`{"versions_keep":3,"versions_max_age_days":90}`: 200,
		`{"versions_keep":0}`:                            400,
		`{"versions_keep":101}`:                          400,
		`{"versions_max_age_days":-1}`:                   400,
		`{"versions_max_age_days":3651}`:                 400,
	} {
		if rec := e.do(http.MethodPut, "/api/settings", []byte(body), nil); rec.Code != want {
			t.Errorf("%s: %d, want %d", body, rec.Code, want)
		}
	}
	got := decode[map[string]any](t, e.do(http.MethodGet, "/api/settings", nil, nil))
	if got["versions_keep"] != 3.0 || got["versions_max_age_days"] != 90.0 || got["trash_retention_days"] != 30.0 {
		t.Errorf("settings: %v", got)
	}
}
