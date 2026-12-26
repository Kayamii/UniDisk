package api

import (
	"net/http"
	"strings"
	"testing"
)

func (e *matrixEnv) move(actor, body string) (int, string) {
	e.t.Helper()
	rec := e.as(actor, http.MethodPost, "/api/files/move", []byte(body), nil)
	return rec.Code, rec.Body.String()
}

func TestMoveFiles(t *testing.T) {
	e := newMatrixEnv(t)
	private, shared, inside, found := itoa(e.item["private"]), itoa(e.item["shared"]), itoa(e.item["inside"]), itoa(e.item["found"])
	sub := itoa(e.folder("owner", new(e.item["shared"]), "Sub"))
	e.upload("owner", new(e.item["shared"]), "public.txt")
	uploads, deletes := len(e.prov.Uploads()), len(e.prov.Deletes())

	for _, c := range []struct {
		name, actor, body string
		want              int
	}{
		{"nothing to move", "owner", `{"ids":[],"parent_id":null}`, 400},
		{"too many", "owner", `{"ids":[1` + strings.Repeat(",1", 1000) + `],"parent_id":null}`, 400},
		{"no destination", "owner", `{"ids":[` + inside + `]}`, 400},
		{"nonsense destination", "owner", `{"ids":[` + inside + `],"parent_id":"x"}`, 400},
		{"unknown destination", "owner", `{"ids":[` + private + `],"parent_id":999999}`, 400},
		{"into itself", "owner", `{"ids":[` + shared + `],"parent_id":` + sub + `}`, 400},
		{"without files.upload", "viewerEdit", `{"ids":[` + inside + `],"parent_id":` + sub + `}`, 403},
		{"view share", "viewUser", `{"ids":[` + inside + `],"parent_id":` + sub + `}`, 403},
		{"stranger", "stranger", `{"ids":[` + inside + `],"parent_id":null}`, 404},
		{"admin's key without files.all", "adminKey", `{"ids":[` + private + `],"parent_id":null}`, 404},
		{"editor taking it away", "editUser", `{"ids":[` + inside + `],"parent_id":null}`, 403},
		{"indexed item", "admin", `{"ids":[` + found + `],"parent_id":` + shared + `}`, 403},
		{"name taken", "owner", `{"ids":[` + private + `,` + itoa(e.item["public"]) + `],"parent_id":` + shared + `}`, 409},
	} {
		if code, body := e.move(c.actor, c.body); code != c.want {
			t.Errorf("%s: %d %s, want %d", c.name, code, body, c.want)
		} else if c.name == "name taken" && !strings.Contains(body, `public.txt`) {
			t.Errorf("name taken doesn't say which: %s", body)
		}
	}
	if got := e.names("owner", e.item["shared"]); got != "Sub,inside.txt,public.txt" {
		t.Fatalf("refused moves changed the folder: %s", got)
	}

	// Trying it out changes nothing, and is refused like the move itself.
	if code, body := e.move("owner", `{"ids":[`+inside+`],"parent_id":null,"dry_run":true}`); code != http.StatusOK || !strings.Contains(body, `"name":"editUser@test.local","from":"edit","to":"none"`) {
		t.Errorf("dry run: %d %s", code, body)
	}
	if code, body := e.move("editUser", `{"ids":[`+inside+`],"parent_id":`+sub+`,"dry_run":true}`); code != http.StatusOK || strings.Contains(body, "@") {
		t.Errorf("an editor's dry run names people: %d %s", code, body)
	}
	if code, _ := e.move("editUser", `{"ids":[`+inside+`],"parent_id":null,"dry_run":true}`); code != http.StatusForbidden {
		t.Errorf("dry run of a refused move: %d", code)
	}
	if got := e.names("owner", e.item["shared"]); got != "Sub,inside.txt,public.txt" {
		t.Fatalf("a dry run moved something: %s", got)
	}

	if code, body := e.move("editUser", `{"ids":[`+inside+`,`+inside+`],"parent_id":`+sub+`}`); code != http.StatusNoContent {
		t.Fatalf("editor within the folder: %d %s", code, body)
	}
	if code, body := e.move("owner", `{"ids":[`+inside+`],"parent_id":null}`); code != http.StatusNoContent {
		t.Fatalf("owner to the top level: %d %s", code, body)
	}
	// The share was on the folder: it no longer applies.
	if rec := e.as("editUser", http.MethodGet, "/api/files/"+inside+"/download", nil, nil); rec.Code != http.StatusNotFound {
		t.Errorf("former audience downloads it: %d", rec.Code)
	}
	if rec := e.as("owner", http.MethodGet, "/api/files/"+inside+"/download", nil, nil); rec.Body.String() != "content of inside.txt" {
		t.Errorf("after moving: %d %s", rec.Code, rec.Body)
	}
	if len(e.prov.Uploads()) != uploads || len(e.prov.Deletes()) != deletes {
		t.Error("moving touched the provider")
	}
}

// Nothing slips into a folder while its deletion runs, or out of it.
func TestMoveDuringDeletion(t *testing.T) {
	e := newMatrixEnv(t)
	doomed := e.folder("owner", nil, "Doomed")
	sub := e.folder("owner", &doomed, "Sub")
	e.stored(doomed, "a", 1)
	started, release := make(chan struct{}), make(chan struct{})
	e.prov.DeleteHook = func(string) error {
		close(started)
		<-release
		return nil
	}
	done := make(chan int)
	go func() {
		done <- e.as("owner", http.MethodDelete, "/api/files/"+itoa(doomed)+"?permanent=true", nil, nil).Code
	}()
	<-started
	in, _ := e.move("owner", `{"ids":[`+itoa(e.item["private"])+`],"parent_id":`+itoa(sub)+`}`)
	out, _ := e.move("owner", `{"ids":[`+itoa(sub)+`],"parent_id":null}`)
	close(release)
	if in != http.StatusConflict || out != http.StatusConflict {
		t.Errorf("moves during the deletion: in %d, out %d; want 409", in, out)
	}
	if code := <-done; code != http.StatusNoContent {
		t.Errorf("delete: %d", code)
	}
	if rec := e.as("owner", http.MethodGet, "/api/files/"+itoa(e.item["private"])+"/download", nil, nil); rec.Code != http.StatusOK {
		t.Errorf("the file that wasn't moved: %d", rec.Code)
	}
}
