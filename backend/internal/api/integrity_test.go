package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/unidisk/unidisk/internal/jobs"
	"github.com/unidisk/unidisk/internal/store"
)

func TestIntegrity(t *testing.T) {
	e := newMatrixEnv(t)
	ctx := context.Background()
	r := jobs.New(e.store)
	if err := e.srv.pool.UseJobs(ctx, r); err != nil {
		t.Fatal(err)
	}
	keeper, err := e.store.CreateRole(ctx, "Keeper", []store.Privilege{store.PrivFilesView, store.PrivProvidersManage})
	if err != nil {
		t.Fatal(err)
	}
	u, err := e.store.CreateUser(ctx, "keeper@test.local", "x", keeper.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	e.tok["keeper"], _ = e.tokens.Issue(u.ID)

	inside, err := e.store.FileByID(ctx, e.item["inside"])
	if err != nil {
		t.Fatal(err)
	}
	e.prov.Remove(*inside.RemoteID)
	if _, err := e.store.DB().Exec(`UPDATE objects SET status = 'missing', verified_at = 1 WHERE remote_id = ?`, *inside.RemoteID); err != nil {
		t.Fatal(err)
	}
	if c := e.code("admin", http.MethodPost, "/api/integrity/check"); c != http.StatusAccepted {
		t.Fatalf("check: %d", c)
	}
	type answer struct {
		store.Integrity
		Checking bool `json:"checking"`
	}
	get := func(actor string) (a answer) {
		t.Helper()
		rec := e.as(actor, http.MethodGet, "/api/integrity", nil, nil)
		if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", actor, rec.Code, rec.Body)
		}
		return a
	}
	if !get("admin").Checking {
		t.Error("not checking")
	}
	if err := r.Start(); err != nil {
		t.Fatal(err)
	}
	defer r.Shutdown(ctx)
	for end := time.Now().Add(10 * time.Second); get("admin").Checking; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("still checking")
		}
	}
	a := get("admin")
	if a.Objects != 3 || a.Checked != 1 || a.Affected != 1 || len(a.Problems) != 1 {
		t.Fatalf("%+v", a)
	}
	if p := a.Problems[0]; p.Name != "inside.txt" || p.Folder != "Shared" || p.Owner != "owner@test.local" || p.Status != store.ObjectMissing || *p.FileID != inside.ID {
		t.Errorf("%+v", p)
	}
	// Who manages the accounts learns that there's a problem, but not the names
	// of files they can't see.
	if a := get("keeper"); a.Affected != 1 || len(a.Problems) != 0 {
		t.Errorf("keeper: %+v", a)
	}
	for _, target := range []string{"GET /api/integrity", "POST /api/integrity/check"} {
		var method, path string
		if method, path = "GET", "/api/integrity"; target[0] == 'P' {
			method, path = "POST", "/api/integrity/check"
		}
		if c := e.code("owner", method, path); c != http.StatusForbidden {
			t.Errorf("%s by a user: %d", target, c)
		}
	}
}
