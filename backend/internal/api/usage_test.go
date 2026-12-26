package api

import (
	"context"
	"net/http"
	"testing"

	"github.com/unidisk/unidisk/internal/auth"
	"github.com/unidisk/unidisk/internal/crypto"
	"github.com/unidisk/unidisk/internal/discovery"
	"github.com/unidisk/unidisk/internal/pool"
	"github.com/unidisk/unidisk/internal/provider"
	"github.com/unidisk/unidisk/internal/provider/providertest"
	"github.com/unidisk/unidisk/internal/store"
)

// countedFake is a provider whose usage UniDisk counts from its files, like
// S3 (provider.FileCountedUsage).
type countedFake struct{ *providertest.Fake }

func (countedFake) CountsUsageFromFiles() {}

type usageReport struct {
	statsUsed, listUsed map[int64]int64 // per account, from /api/stats and /api/accounts
	poolUsed, poolFree  int64           // /api/stats totals
}

// S3-like accounts report the size of the files UniDisk knows on them,
// uploaded or found by a scan, each counted once, in both the pool stats and
// the account list; other providers keep the figure they reported.
func TestUsageIsCountedFromFilesForProvidersWithoutUsage(t *testing.T) {
	base := newTestEnv(t) // skips without sqlite
	ctx := context.Background()
	bucket := countedFake{providertest.New("bucket")}
	drive := providertest.New("drive")
	box, err := crypto.New("test-encryption-key")
	if err != nil {
		t.Fatal(err)
	}
	reg := provider.NewRegistry(bucket, drive)
	ps := pool.NewService(base.store, reg, box)
	sc := discovery.New(base.store, ps, reg)
	t.Cleanup(func() { sc.Shutdown(context.Background()) })
	srv := NewServer(base.store, auth.NewService(base.store, base.tokens), base.tokens, reg, ps, sc, box, "")
	base.handler = srv.Handler(nil)

	enc, _ := box.Encrypt(`{}`)
	add := func(name string, quota, used int64) *store.Account {
		a, err := base.store.CreateAccount(ctx, &store.Account{
			UserID: base.adminID, Provider: name, DisplayName: name, CredentialsJSON: enc,
			Status: "active", Priority: 100, QuotaBytes: quota, UsedBytes: used,
		})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	s3 := add("bucket", 0, 0)
	other := add("drive", 1000, 600) // reports its own usage: 400 free

	usage := func() usageReport {
		t.Helper()
		rec := base.do(http.MethodGet, "/api/stats", nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("stats: %d %s", rec.Code, rec.Body)
		}
		st := decode[struct {
			UsedBytes      int64 `json:"used_bytes"`
			AvailableBytes int64 `json:"available_bytes"`
			Accounts       []struct {
				ID        int64 `json:"id"`
				UsedBytes int64 `json:"used_bytes"`
			} `json:"accounts"`
		}](t, rec)
		r := usageReport{statsUsed: map[int64]int64{}, listUsed: map[int64]int64{}, poolUsed: st.UsedBytes, poolFree: st.AvailableBytes}
		for _, a := range st.Accounts {
			r.statsUsed[a.ID] = a.UsedBytes
		}
		rec = base.do(http.MethodGet, "/api/accounts", nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("accounts: %d %s", rec.Code, rec.Body)
		}
		for _, a := range decode[[]struct {
			ID        int64 `json:"id"`
			UsedBytes int64 `json:"used_bytes"`
		}](t, rec) {
			r.listUsed[a.ID] = a.UsedBytes
		}
		return r
	}
	check := func(when string, wantS3 int64) {
		t.Helper()
		r := usage()
		if r.statsUsed[s3.ID] != wantS3 || r.listUsed[s3.ID] != wantS3 {
			t.Errorf("%s: S3-like account used = %d (stats) / %d (accounts), want %d", when, r.statsUsed[s3.ID], r.listUsed[s3.ID], wantS3)
		}
		if r.statsUsed[other.ID] != 600 || r.listUsed[other.ID] != 600 {
			t.Errorf("%s: other provider used = %d / %d, want its own 600", when, r.statsUsed[other.ID], r.listUsed[other.ID])
		}
		if r.poolUsed != wantS3+600 {
			t.Errorf("%s: pool used = %d, want %d", when, r.poolUsed, wantS3+600)
		}
		// Free space is the other account's; usage on an account without a
		// quota takes nothing away from it.
		if r.poolFree != 400 {
			t.Errorf("%s: pool available = %d, want 400", when, r.poolFree)
		}
	}
	scan := func() {
		t.Helper()
		rec := base.do(http.MethodPost, "/api/accounts/"+itoa(s3.ID)+"/scan", nil, nil)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("start scan: %d %s", rec.Code, rec.Body)
		}
		sc.Wait()
	}
	managed := func(name, remoteID string, size int64, dir bool) *store.File {
		t.Helper()
		f, err := base.store.CreateFile(ctx, &store.File{
			UserID: base.adminID, Name: name, IsDir: dir, SizeBytes: size,
			AccountID: &s3.ID, RemoteID: &remoteID,
		})
		if err != nil {
			t.Fatal(err)
		}
		return f
	}

	check("no files yet", 0)

	// Files uploaded through UniDisk count; folders don't.
	a := managed("a.bin", "key/a.bin", 100, false)
	managed("folder", "key/folder", 4096, true)
	check("after uploads", 100)

	// An uploaded object the bucket also lists is skipped by the scan, so
	// it still counts once; an object found only by the scan counts too.
	both := bucket.AddFile("", "both.bin", make([]byte, 70))
	managed("both.bin", both, 70, false)
	found := bucket.AddFile("", "found.bin", make([]byte, 40))
	stale := bucket.AddFile("", "stale.bin", make([]byte, 5))
	scan()
	check("after a scan", 100+70+40+5)

	// An upload recorded after a scan already indexed its object (the scan
	// listed it between the provider call and the insert) replaces the
	// discovered row: still counted once.
	managed("found-again.bin", found, 40, false)
	check("with a managed and a discovered row for one object", 100+70+40+5)

	// An object deleted in the bucket stops counting after the next scan.
	bucket.Remove(stale)
	scan()
	check("after the deleted object's row is swept", 100+70+40)

	// Deleting a file in UniDisk is reflected straight away.
	if rec := base.do(http.MethodDelete, "/api/files/"+itoa(a.ID)+"?permanent=true", nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	check("after a delete", 70+40)

	// A removed account's files no longer count anywhere.
	if rec := base.do(http.MethodDelete, "/api/accounts/"+itoa(s3.ID), nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete account: %d %s", rec.Code, rec.Body)
	}
	r := usage()
	if _, ok := r.statsUsed[s3.ID]; ok || r.poolUsed != 600 || r.poolFree != 400 {
		t.Errorf("after removing the account: %+v", r)
	}
}
