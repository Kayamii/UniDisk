package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/unidisk/unidisk/internal/store"
)

type trashJSON struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Files     int64  `json:"files"`
	DeletedBy string `json:"deleted_by"`
	Owner     string `json:"owner"`
	Folder    string `json:"folder"`
	CanPurge  bool   `json:"can_purge"`
}

func (e *matrixEnv) bin(actor, query string) string {
	e.t.Helper()
	rec := e.as(actor, http.MethodGet, "/api/trash"+query, nil, nil)
	if rec.Code != http.StatusOK {
		return http.StatusText(rec.Code)
	}
	var names []string
	for _, i := range decode[[]trashJSON](e.t, rec) {
		names = append(names, i.Name)
	}
	return strings.Join(names, ",")
}

func (e *matrixEnv) code(actor, method, target string) int {
	e.t.Helper()
	return e.as(actor, method, target, nil, nil).Code
}

func (e *matrixEnv) trashDays(n string) {
	e.t.Helper()
	if rec := e.as("admin", http.MethodPut, "/api/settings", []byte(`{"trash_retention_days":`+n+`}`), nil); rec.Code != http.StatusOK {
		e.t.Fatalf("set the retention: %d %s", rec.Code, rec.Body)
	}
}

func TestDeleteAndRestore(t *testing.T) {
	e := newMatrixEnv(t)
	inside := itoa(e.item["inside"])
	link := decode[struct {
		URL string `json:"url"`
	}](t, e.as("owner", http.MethodPost, "/api/presigned", []byte(`{"file_id":`+inside+`}`), nil))
	link.URL = link.URL[strings.Index(link.URL, "/s/"):]

	if c := e.code("editUser", http.MethodDelete, "/api/files/"+inside); c != http.StatusNoContent {
		t.Fatalf("delete: %d", c)
	}
	if n := len(e.prov.Deletes()); n != 0 {
		t.Fatalf("%d provider deletes, want none yet", n)
	}
	for _, actor := range []string{"owner", "admin", "editUser", "viewUser"} {
		for _, get := range []string{"/api/files/" + inside + "/download", "/api/files/" + inside + "/access"} {
			if c := e.code(actor, http.MethodGet, get); c != http.StatusNotFound {
				t.Errorf("%s GET %s of a deleted file: %d", actor, get, c)
			}
		}
		if got := e.names(actor, e.item["shared"]); got != "" {
			t.Errorf("%s still sees %q in the folder", actor, got)
		}
		if got, _ := e.search(actor, "q=inside"); got != "" {
			t.Errorf("%s finds %q", actor, got)
		}
	}
	if c := e.code("stranger", http.MethodGet, link.URL); c != http.StatusNotFound {
		t.Errorf("public link to a deleted file: %d", c)
	}

	// The owner and who deleted it have it in the bin; others don't.
	for actor, want := range map[string]string{
		"owner": "inside.txt", "editUser": "inside.txt", "viewUser": "", "teamUser": "", "stranger": "", "admin": "", "adminKey": "",
		"viewerEdit": "Forbidden", // no files.delete
	} {
		if got := e.bin(actor, ""); got != want {
			t.Errorf("%s's bin = %q, want %q", actor, got, want)
		}
	}
	item := decode[[]trashJSON](t, e.as("owner", http.MethodGet, "/api/trash", nil, nil))[0]
	if item.DeletedBy != "edituser@test.local" && item.DeletedBy != "editUser@test.local" || item.Folder != "Shared" || item.Files != 1 || !item.CanPurge {
		t.Errorf("in the owner's bin: %+v", item)
	}
	for actor, told := range map[string]bool{"owner": true, "editUser": false} {
		if i := decode[[]trashJSON](t, e.as(actor, http.MethodGet, "/api/trash", nil, nil))[0]; (i.Owner != "") != told {
			t.Errorf("%s is told whose it is: %q", actor, i.Owner)
		}
	}
	if got := e.bin("admin", "?owner=all"); got != "inside.txt" {
		t.Errorf("everyone's bin = %q", got)
	}
	if got := e.bin("owner", "?owner=all"); got != "Forbidden" {
		t.Errorf("the owner asks for everyone's bin: %q", got)
	}

	restore := "/api/trash/" + inside + "/restore"
	for actor, want := range map[string]int{"viewUser": 404, "stranger": 404, "adminKey": 404, "viewerEdit": 403} {
		if c := e.code(actor, http.MethodPost, restore); c != want {
			t.Errorf("%s restores: %d, want %d", actor, c, want)
		}
	}
	rec := e.as("editUser", http.MethodPost, restore, nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"folder":"Shared"`) {
		t.Fatalf("restore: %d %s", rec.Code, rec.Body)
	}
	if c := e.code("viewUser", http.MethodGet, "/api/files/"+inside+"/download"); c != http.StatusOK {
		t.Errorf("download after restoring: %d", c)
	}
	if c := e.code("stranger", http.MethodGet, link.URL); c != http.StatusOK {
		t.Errorf("public link after restoring: %d", c)
	}
	if c := e.code("owner", http.MethodPost, restore); c != http.StatusNotFound {
		t.Errorf("restoring what isn't in the bin: %d", c)
	}
}

func TestDeletingForGood(t *testing.T) {
	e := newMatrixEnv(t)
	inside := itoa(e.item["inside"])
	// Someone with an edit share can't take the owner's way back away.
	if c := e.code("editUser", http.MethodDelete, "/api/files/"+inside+"?permanent=true"); c != http.StatusForbidden {
		t.Errorf("editor skips the bin: %d", c)
	}
	if c := e.code("editUser", http.MethodDelete, "/api/files/"+inside); c != http.StatusNoContent {
		t.Fatalf("delete: %d", c)
	}
	for actor, want := range map[string]int{"editUser": 403, "viewUser": 404, "stranger": 404, "adminKey": 404, "viewerEdit": 403} {
		if c := e.code(actor, http.MethodDelete, "/api/trash/"+inside); c != want {
			t.Errorf("%s deletes it for good: %d, want %d", actor, c, want)
		}
	}
	// Emptying is about one's own items.
	if c := e.code("editUser", http.MethodDelete, "/api/trash"); c != http.StatusNoContent || e.bin("owner", "") != "inside.txt" {
		t.Errorf("editor empties the bin: %d, and the owner has %q left", c, e.bin("owner", ""))
	}
	if c := e.code("admin", http.MethodDelete, "/api/trash"); c != http.StatusNoContent || e.bin("owner", "") != "inside.txt" {
		t.Errorf("admin empties their own bin: %d, and the owner has %q left", c, e.bin("owner", ""))
	}
	if c := e.code("owner", http.MethodDelete, "/api/trash?owner=all"); c != http.StatusForbidden {
		t.Errorf("owner empties everyone's bin: %d", c)
	}

	e.prov.DeleteHook = func(string) error { return errors.New("secret") }
	rec := e.as("owner", http.MethodDelete, "/api/trash", nil, nil)
	if rec.Code != http.StatusBadGateway || strings.Contains(rec.Body.String(), "secret") || e.bin("owner", "") != "inside.txt" {
		t.Errorf("emptying while the provider refuses: %d %s", rec.Code, rec.Body)
	}
	e.prov.DeleteHook = nil
	if c := e.code("owner", http.MethodDelete, "/api/trash/"+inside); c != http.StatusNoContent || len(e.prov.Deletes()) != 1 {
		t.Errorf("owner deletes it for good: %d, provider deletes %v", c, e.prov.Deletes())
	}
	if c := e.code("owner", http.MethodDelete, "/api/trash/"+itoa(e.item["private"])); c != http.StatusNotFound {
		t.Errorf("deleting a file that isn't in the bin: %d", c)
	}

	if c := e.code("owner", http.MethodDelete, "/api/files/"+itoa(e.item["shared"])); c != http.StatusNoContent {
		t.Fatal(c)
	}
	if c := e.code("owner", http.MethodDelete, "/api/files/"+itoa(e.item["private"])+"?permanent=true"); c != http.StatusNoContent || e.bin("owner", "") != "Shared" {
		t.Errorf("owner skips the bin: %d, bin %q", c, e.bin("owner", ""))
	}
	if c := e.code("admin", http.MethodDelete, "/api/trash?owner=all"); c != http.StatusNoContent || e.bin("admin", "?owner=all") != "" {
		t.Errorf("admin empties everyone's bin: %d", c)
	}
	// The indexed file is never deleted, whatever is asked.
	found := "/api/files/" + itoa(e.item["found"])
	for _, q := range []string{"", "?permanent=true", "?permanent=false"} {
		if c := e.code("admin", http.MethodDelete, found+q); c != http.StatusForbidden {
			t.Errorf("deleting an indexed file %s: %d", q, c)
		}
	}
}

func TestWithTheRecycleBinOff(t *testing.T) {
	e := newMatrixEnv(t)
	inside, private := "/api/files/"+itoa(e.item["inside"]), "/api/files/"+itoa(e.item["private"])
	if c := e.code("owner", http.MethodDelete, private); c != http.StatusNoContent {
		t.Fatal(c)
	}
	e.trashDays("0")
	// Whoever counts on the bin is told, and keeps the file.
	if c := e.code("owner", http.MethodDelete, inside+"?permanent=false"); c != http.StatusConflict {
		t.Errorf("delete that relies on the bin: %d", c)
	}
	if n := len(e.prov.Deletes()); n != 0 {
		t.Fatalf("%d provider deletes", n)
	}
	// Otherwise deleting works as before 1.6.0, for editors too.
	if c := e.code("editUser", http.MethodDelete, inside); c != http.StatusNoContent || len(e.prov.Deletes()) != 1 {
		t.Errorf("delete: %d, provider deletes %v", c, e.prov.Deletes())
	}
	// What was in the bin stays there and can be restored.
	if got := e.bin("owner", ""); got != "private.txt" {
		t.Errorf("bin = %q", got)
	}
	if c := e.code("owner", http.MethodPost, "/api/trash/"+itoa(e.item["private"])+"/restore"); c != http.StatusOK {
		t.Errorf("restore: %d", c)
	}
	for _, bad := range []string{"-1", "3651", `"x"`} {
		if rec := e.as("admin", http.MethodPut, "/api/settings", []byte(`{"trash_retention_days":`+bad+`}`), nil); rec.Code != http.StatusBadRequest {
			t.Errorf("%s days: %d", bad, rec.Code)
		}
	}
	if c := e.code("owner", http.MethodDelete, private+"?permanent=maybe"); c != http.StatusBadRequest {
		t.Errorf("permanent=maybe: %d", c)
	}
}

// A scan must not bring deleted files back as indexed ones.
func TestScansLeaveTheRecycleBinAlone(t *testing.T) {
	e := newMatrixEnv(t)
	if c := e.code("owner", http.MethodDelete, "/api/files/"+itoa(e.item["private"])); c != http.StatusNoContent {
		t.Fatal(c)
	}
	accounts, err := e.store.ListAccounts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if c := e.code("admin", http.MethodPost, "/api/accounts/"+itoa(accounts[0].ID)+"/scan"); c != http.StatusAccepted {
		t.Fatalf("scan: %d", c)
	}
	e.scanner.Wait()
	got, _, err := e.store.Search(context.Background(), store.Caller{All: true}, store.SearchQuery{Name: "private", Limit: 10})
	if err != nil || len(got) != 0 {
		t.Errorf("after a scan, search finds %d (%v)", len(got), err)
	}
	if got := e.bin("owner", ""); got != "private.txt" {
		t.Errorf("bin after a scan = %q", got)
	}
}
