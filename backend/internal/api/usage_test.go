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

// S3-like accounts report the size of the files UniDisk knows on them,
// uploaded or found by a scan, in both the pool stats and the account list;
// other providers keep the figure they reported.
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
	other := add("drive", 1<<30, 999) // reports its own usage

	usage := func() (stats, list map[int64]int64) {
		t.Helper()
		rec := base.do(http.MethodGet, "/api/stats", nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("stats: %d %s", rec.Code, rec.Body)
		}
		st := decode[struct {
			UsedBytes int64 `json:"used_bytes"`
			Accounts  []struct {
				ID        int64 `json:"id"`
				UsedBytes int64 `json:"used_bytes"`
			} `json:"accounts"`
		}](t, rec)
		stats = map[int64]int64{-1: st.UsedBytes}
		for _, a := range st.Accounts {
			stats[a.ID] = a.UsedBytes
		}
		rec = base.do(http.MethodGet, "/api/accounts", nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("accounts: %d %s", rec.Code, rec.Body)
		}
		list = map[int64]int64{}
		for _, a := range decode[[]struct {
			ID        int64 `json:"id"`
			UsedBytes int64 `json:"used_bytes"`
		}](t, rec) {
			list[a.ID] = a.UsedBytes
		}
		return stats, list
	}
	check := func(when string, wantS3 int64) {
		t.Helper()
		stats, list := usage()
		if stats[s3.ID] != wantS3 || list[s3.ID] != wantS3 {
			t.Errorf("%s: S3-like account used = %d (stats) / %d (accounts), want %d", when, stats[s3.ID], list[s3.ID], wantS3)
		}
		if stats[other.ID] != 999 || list[other.ID] != 999 {
			t.Errorf("%s: other provider used = %d / %d, want its own 999", when, stats[other.ID], list[other.ID])
		}
		if stats[-1] != wantS3+999 {
			t.Errorf("%s: pool used = %d, want %d", when, stats[-1], wantS3+999)
		}
	}

	check("no files yet", 0)

	// Files uploaded through UniDisk count; folders don't.
	managed := func(name string, size int64, dir bool) *store.File {
		rid := "key/" + name
		f, err := base.store.CreateFile(ctx, &store.File{
			UserID: base.adminID, Name: name, IsDir: dir, SizeBytes: size,
			AccountID: &s3.ID, RemoteID: &rid,
		})
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	a := managed("a.bin", 100, false)
	managed("b.bin", 250, false)
	managed("folder", 4096, true)
	check("after uploads", 350)

	// Files found by a scan count too, once.
	bucket.AddFile("", "found.bin", make([]byte, 40))
	rec := base.do(http.MethodPost, "/api/accounts/"+itoa(s3.ID)+"/scan", nil, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("start scan: %d %s", rec.Code, rec.Body)
	}
	sc.Wait()
	check("after a scan", 390)

	// Deleting a file is reflected straight away.
	if rec := base.do(http.MethodDelete, "/api/files/"+itoa(a.ID), nil, nil); rec.Code != http.StatusNoContent && rec.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	check("after a delete", 290)
}
