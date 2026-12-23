package api

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/unidisk/unidisk/internal/store"
)

func TestSyncIntervalAndStoppingAScan(t *testing.T) {
	e := newMatrixEnv(t)
	accounts, err := e.store.ListAccounts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	account := "/api/accounts/" + itoa(accounts[0].ID)
	type view struct {
		Interval   *int       `json:"sync_interval_minutes"`
		NextSyncAt *time.Time `json:"next_sync_at"`
	}
	get := func() view { return decode[[]view](t, e.as("admin", http.MethodGet, "/api/accounts", nil, nil))[0] }

	if v := get(); v.Interval != nil || v.NextSyncAt != nil {
		t.Errorf("by default: %+v, want no schedule", v)
	}
	for body, want := range map[string]int{
		`{"sync_interval_minutes":59}`: 400, `{"sync_interval_minutes":-60}`: 400, `{"sync_interval_minutes":43201}`: 400, `{}`: 400,
		`{"sync_interval_minutes":60}`: 204,
	} {
		if rec := e.as("admin", http.MethodPut, account, []byte(body), nil); rec.Code != want {
			t.Errorf("PUT %s: %d, want %d", body, rec.Code, want)
		}
	}
	// The environment's scan has just finished.
	if v := get(); v.Interval == nil || *v.Interval != 60 || v.NextSyncAt == nil || time.Until(*v.NextSyncAt) < 50*time.Minute {
		t.Errorf("hourly: %+v", v)
	}
	if rec := e.as("admin", http.MethodPut, account, []byte(`{"sync_interval_minutes":0}`), nil); rec.Code != http.StatusNoContent {
		t.Errorf("turn off: %d", rec.Code)
	}
	if v := get(); v.Interval != nil || v.NextSyncAt != nil {
		t.Errorf("turned off: %+v", v)
	}
	if rec := e.as("admin", http.MethodPut, "/api/accounts/999", []byte(`{"sync_interval_minutes":60}`), nil); rec.Code != http.StatusNotFound {
		t.Errorf("unknown account: %d", rec.Code)
	}

	if rec := e.as("admin", http.MethodDelete, account+"/scan", nil, nil); rec.Code != http.StatusNotFound {
		t.Errorf("stop without a scan: %d", rec.Code)
	}
	at, release := make(chan struct{}), make(chan struct{})
	e.prov.ListHook = func(string, string) error { close(at); <-release; return nil }
	if rec := e.as("admin", http.MethodPost, account+"/scan", nil, nil); rec.Code != http.StatusAccepted {
		t.Fatalf("scan: %d", rec.Code)
	}
	<-at
	rec := e.as("admin", http.MethodDelete, account+"/scan", nil, nil)
	if sc := decode[store.Scan](t, rec); rec.Code != http.StatusOK || sc.Status != store.ScanCancelled {
		t.Errorf("stop: %d %s", rec.Code, rec.Body)
	}
	close(release)
	e.scanner.Wait()
	for _, actor := range []string{"owner", "adminKey"} {
		for _, method := range []string{http.MethodPut, http.MethodDelete} {
			target := account
			if method == http.MethodDelete {
				target += "/scan"
			}
			if rec := e.as(actor, method, target, []byte(`{"sync_interval_minutes":60}`), nil); rec.Code != http.StatusForbidden {
				t.Errorf("%s %s %s: %d, want 403", actor, method, target, rec.Code)
			}
		}
	}
}
