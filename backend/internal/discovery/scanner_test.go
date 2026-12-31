package discovery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/unidisk/unidisk/internal/crypto"
	"github.com/unidisk/unidisk/internal/pool"
	"github.com/unidisk/unidisk/internal/provider"
	"github.com/unidisk/unidisk/internal/provider/providertest"
	"github.com/unidisk/unidisk/internal/store"
)

type env struct {
	t       *testing.T
	store   *store.Store
	fake    *providertest.Fake
	pool    *pool.Service
	reg     *provider.Registry
	scanner *Scanner
	account *store.Account
}

func newEnv(t *testing.T) *env {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "unidisk.db"))
	if err != nil {
		if strings.Contains(err.Error(), "CGO_ENABLED=0") && os.Getenv("UNIDISK_REQUIRE_SQLITE") == "" {
			t.Skip("sqlite3 driver unavailable (built without cgo)")
		}
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := st.CheckObjects(context.Background()); err != nil {
			t.Errorf("at the end: %v", err)
		}
		_ = st.Close()
	})
	ctx := context.Background()
	if err := st.SeedRoles(ctx); err != nil {
		t.Fatal(err)
	}
	admin, err := st.RoleByName(ctx, "Admin")
	if err != nil {
		t.Fatal(err)
	}
	u, err := st.CreateUser(ctx, "owner@test.local", "x", admin.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	box, err := crypto.New("test-key")
	if err != nil {
		t.Fatal(err)
	}
	enc, err := box.Encrypt(`{}`)
	if err != nil {
		t.Fatal(err)
	}
	acct, err := st.CreateAccount(ctx, &store.Account{
		UserID: u.ID, Provider: "fake", DisplayName: "fake@example.com",
		CredentialsJSON: enc, Status: "active", Priority: 100,
	})
	if err != nil {
		t.Fatal(err)
	}
	fake := providertest.New("fake")
	reg := provider.NewRegistry(fake)
	ps := pool.NewService(st, reg, box)
	e := &env{t: t, store: st, fake: fake, pool: ps, reg: reg, account: acct}
	e.scanner = e.newScanner()
	t.Cleanup(func() { e.scanner.Shutdown(context.Background()) })
	return e
}

func (e *env) newScanner() *Scanner {
	s := New(e.store, e.pool, e.reg)
	s.backoff = func(int) time.Duration { return time.Millisecond }
	return s
}

// scan runs a scan to the end and returns its final state.
func (e *env) scan() *store.Scan {
	e.t.Helper()
	sc, err := e.scanner.Start(context.Background(), e.account.ID, nil)
	if err != nil {
		e.t.Fatalf("start scan: %v", err)
	}
	e.scanner.Wait()
	got, err := e.store.ScanByID(context.Background(), sc.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	return got
}

// index returns every indexed node under the account root keyed by path.
func (e *env) index() map[string]*store.File {
	e.t.Helper()
	ctx := context.Background()
	out := map[string]*store.File{}
	top, err := e.store.ListChildren(ctx, nil, store.Listing{})
	if err != nil {
		e.t.Fatal(err)
	}
	var walk func(parent int64, prefix string)
	walk = func(parent int64, prefix string) {
		kids, err := e.store.ListChildren(ctx, &parent, store.Listing{})
		if err != nil {
			e.t.Fatal(err)
		}
		for _, k := range kids {
			p := prefix + k.Name
			if _, dup := out[p]; dup {
				e.t.Fatalf("duplicate index entry %s", p)
			}
			out[p] = k
			if k.IsDir {
				walk(k.ID, p+"/")
			}
		}
	}
	for _, n := range top {
		if n.Discovered() && n.AccountID != nil && *n.AccountID == e.account.ID {
			out["/"] = n
			walk(n.ID, "/")
		}
	}
	return out
}

func paths(idx map[string]*store.File) []string {
	var out []string
	for p := range idx {
		if p != "/" {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

func assertPaths(t *testing.T, idx map[string]*store.File, want ...string) {
	t.Helper()
	sort.Strings(want)
	got := paths(idx)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("indexed paths:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// standardTree builds:
//
//	/a.txt
//	/Docs/b.pdf
//	/Docs/Deep/c.md
//	/Docs/Deep/Deeper/d.bin
//	/Empty/
func (e *env) standardTree() (docs, deep string) {
	e.fake.AddFile("", "a.txt", []byte("aaa"))
	docs = e.fake.AddFolder("", "Docs")
	e.fake.AddFile(docs, "b.pdf", []byte("%PDF"))
	deep = e.fake.AddFolder(docs, "Deep")
	e.fake.AddFile(deep, "c.md", []byte("# c"))
	deeper := e.fake.AddFolder(deep, "Deeper")
	e.fake.AddFile(deeper, "d.bin", []byte{0, 1, 2})
	e.fake.AddFolder("", "Empty")
	return docs, deep
}

var standardPaths = []string{
	"/a.txt", "/Docs", "/Docs/b.pdf", "/Docs/Deep", "/Docs/Deep/c.md",
	"/Docs/Deep/Deeper", "/Docs/Deep/Deeper/d.bin", "/Empty",
}

func TestScanIndexesNestedTreeAcrossPages(t *testing.T) {
	e := newEnv(t)
	e.standardTree()
	e.fake.SetPageSize(1) // every folder needs several pages

	sc := e.scan()
	if sc.Status != store.ScanCompleted {
		t.Fatalf("status = %s (%v), want completed", sc.Status, sc.Error)
	}
	idx := e.index()
	assertPaths(t, idx, standardPaths...)

	root := idx["/"]
	if root.Name != "fake@example.com" || !root.IsDir || root.ParentID != nil {
		t.Fatalf("account root node = %+v", root)
	}
	if got := *idx["/Docs/Deep"].ParentID; got != idx["/Docs"].ID {
		t.Fatalf("Deep's parent = %d, want Docs (%d)", got, idx["/Docs"].ID)
	}
	b := idx["/Docs/b.pdf"]
	if !b.Discovered() || !b.Downloadable || b.SizeBytes != 4 || b.MimeType != "application/pdf" {
		t.Fatalf("b.pdf metadata = %+v", b)
	}
	if b.ProviderModifiedAt == nil || b.DiscoveredAt == nil || b.LastSyncedAt == nil {
		t.Fatalf("b.pdf timestamps not recorded: %+v", b)
	}
	if !idx["/Empty"].IsDir {
		t.Fatal("empty folder should be indexed as a folder")
	}
	if sc.ItemsSeen != int64(len(standardPaths)) || sc.FoldersDone != sc.FoldersTotal || sc.FoldersTotal != 5 {
		t.Fatalf("progress = items %d, folders %d/%d", sc.ItemsSeen, sc.FoldersDone, sc.FoldersTotal)
	}
	if n := len(e.fake.Deletes()) + len(e.fake.Uploads()); n != 0 {
		t.Fatalf("scan made %d mutating provider calls", n)
	}
}

func TestRepeatedScansAreIdempotent(t *testing.T) {
	e := newEnv(t)
	e.standardTree()
	e.fake.SetPageSize(2)
	e.scan()
	first := e.index()

	for i := 0; i < 2; i++ {
		if sc := e.scan(); sc.Status != store.ScanCompleted {
			t.Fatalf("rescan %d: %s", i, sc.Status)
		}
	}
	second := e.index()
	assertPaths(t, second, standardPaths...)
	for p, f := range first {
		g := second[p]
		if g.ID != f.ID {
			t.Fatalf("%s changed id %d → %d on rescan", p, f.ID, g.ID)
		}
		if !g.UpdatedAt.Equal(f.UpdatedAt) {
			t.Fatalf("%s updated_at changed on an unchanged rescan", p)
		}
	}
}

func TestRescanAppliesProviderChanges(t *testing.T) {
	e := newEnv(t)
	docs, deep := e.standardTree()
	e.scan()
	before := e.index()

	e.fake.Rename(docs, "Documents")
	e.fake.Move(deep, "")                        // /Docs/Deep → /Deep
	e.fake.Remove(rid(t, before["/a.txt"]))      // deleted outside UniDisk
	e.fake.AddFile(docs, "new.txt", []byte("n")) // added outside UniDisk

	if sc := e.scan(); sc.Status != store.ScanCompleted {
		t.Fatalf("rescan: %s", sc.Status)
	}
	after := e.index()
	assertPaths(t, after,
		"/Documents", "/Documents/b.pdf", "/Documents/new.txt",
		"/Deep", "/Deep/c.md", "/Deep/Deeper", "/Deep/Deeper/d.bin", "/Empty")
	if after["/Documents"].ID != before["/Docs"].ID {
		t.Fatal("a renamed folder should keep its index entry")
	}
	if after["/Deep/c.md"].ID != before["/Docs/Deep/c.md"].ID {
		t.Fatal("a moved subtree should keep its index entries")
	}
}

func TestFailedScanKeepsExistingIndex(t *testing.T) {
	e := newEnv(t)
	docs, _ := e.standardTree()
	e.scan()
	before := e.index()

	// The provider now fails permanently on Docs, and a.txt was deleted.
	// A failed scan must neither lose entries nor sweep a.txt away.
	e.fake.Remove(rid(t, before["/a.txt"]))
	e.fake.ListHook = func(folder, _ string) error {
		if folder == docs {
			return errors.New("HTTP 500: upstream exploded (token=secret-token-123)")
		}
		return nil
	}
	sc := e.scan()
	if sc.Status != store.ScanFailed {
		t.Fatalf("status = %s, want failed", sc.Status)
	}
	if sc.Error == nil || strings.Contains(*sc.Error, "secret-token") {
		t.Fatalf("user-facing error = %v; must exist and not echo provider details", sc.Error)
	}
	assertPaths(t, e.index(), standardPaths...)
}

func TestTransientFailuresAreRetried(t *testing.T) {
	e := newEnv(t)
	e.standardTree()
	var failures atomic.Int32
	e.fake.ListHook = func(string, string) error {
		if failures.Add(1) <= 2 {
			return errors.New("HTTP 503: try again")
		}
		return nil
	}
	if sc := e.scan(); sc.Status != store.ScanCompleted {
		t.Fatalf("status = %s (%v), want completed after retries", sc.Status, sc.Error)
	}
	assertPaths(t, e.index(), standardPaths...)
}

func TestReauthRequiredFailsWithoutRetrying(t *testing.T) {
	e := newEnv(t)
	e.standardTree()
	e.fake.ListHook = func(string, string) error { return provider.ErrReauthRequired }
	sc := e.scan()
	if sc.Status != store.ScanFailed || sc.Error == nil || !strings.Contains(*sc.Error, "reconnect") {
		t.Fatalf("scan = %s %v, want failed asking to reconnect", sc.Status, sc.Error)
	}
	if n := e.fake.ListCalls(); n != 1 {
		t.Fatalf("ListFolder called %d times; an auth failure must not be retried", n)
	}
}

func TestInterruptedScanResumesWhereItStopped(t *testing.T) {
	e := newEnv(t)
	docs, _ := e.standardTree()
	e.fake.SetPageSize(1)

	// Count every page request so we can prove nothing is listed twice.
	var mu sync.Mutex
	calls := map[string]int{}
	record := func(folder, token string) {
		mu.Lock()
		calls[folder+"|"+token]++
		mu.Unlock()
	}

	// Simulate a shutdown in the middle of listing Docs (on its 2nd page).
	var once sync.Once
	interrupted := make(chan struct{})
	e.fake.ListHook = func(folder, token string) error {
		record(folder, token)
		if folder == docs && token != "" {
			stopped := false
			once.Do(func() { e.scanner.stop(); close(interrupted); stopped = true })
			if stopped {
				return context.Canceled
			}
		}
		return nil
	}
	sc, err := e.scanner.Start(context.Background(), e.account.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	<-interrupted
	e.scanner.Wait()
	mid, _ := e.store.ScanByID(context.Background(), sc.ID)
	if mid.Status != store.ScanRunning {
		t.Fatalf("interrupted scan status = %s, want running (to resume)", mid.Status)
	}

	// "Restart": a new scanner resumes from the recorded position.
	e.scanner = e.newScanner()
	if err := e.scanner.Resume(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.scanner.Wait()
	done, _ := e.store.ScanByID(context.Background(), sc.ID)
	if done.Status != store.ScanCompleted {
		t.Fatalf("resumed scan status = %s (%v)", done.Status, done.Error)
	}
	assertPaths(t, e.index(), standardPaths...)

	// Only the page that was cut off may be requested twice.
	for k, n := range calls {
		cutOff := strings.HasPrefix(k, docs+"|") && !strings.HasSuffix(k, "|")
		if n > 1 && !cutOff {
			t.Fatalf("page %q listed %d times; resume must continue, not restart", k, n)
		}
	}
	if calls["|"] != 1 {
		t.Fatalf("root first page listed %d times, want 1", calls["|"])
	}
}

func TestStartWhileScanningReturnsTheActiveScan(t *testing.T) {
	e := newEnv(t)
	e.standardTree()
	release := make(chan struct{})
	e.fake.ListHook = func(string, string) error { <-release; return nil }

	first, err := e.scanner.Start(context.Background(), e.account.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := e.scanner.Start(context.Background(), e.account.ID, nil)
	if !errors.Is(err, store.ErrScanActive) || second == nil || second.ID != first.ID {
		t.Fatalf("second Start = %+v, %v; want the active scan %d", second, err, first.ID)
	}
	close(release)
	e.scanner.Wait()
	assertPaths(t, e.index(), standardPaths...)
}

func TestManagedFilesAreNotIndexedTwice(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.standardTree()

	// A file uploaded through UniDisk lands in the provider root.
	managed, err := e.pool.Upload(ctx, e.account.UserID, nil, "uploaded.txt", 2, "text/plain", strings.NewReader("hi"))
	if err != nil {
		t.Fatal(err)
	}
	// S3-style: a folder that exists only because of a managed object.
	prefix := e.fake.AddFolder("", "ab12cd34")
	inPrefix := e.fake.AddFile(prefix, "report.pdf", []byte("x"))
	acctID := e.account.ID
	if _, err := e.store.CreateFile(ctx, &store.File{
		UserID: e.account.UserID, Name: "report.pdf", MimeType: "application/pdf",
		AccountID: &acctID, RemoteID: &inPrefix,
	}); err != nil {
		t.Fatal(err)
	}

	e.scan()
	idx := e.index()
	assertPaths(t, idx, standardPaths...) // no uploaded.txt, no empty ab12cd34
	got, err := e.store.FileByID(ctx, managed.ID)
	if err != nil || got.Discovered() || got.ParentID != nil {
		t.Fatalf("managed upload changed by the scan: %+v, %v", got, err)
	}

	// Still true on a rescan.
	e.scan()
	assertPaths(t, e.index(), standardPaths...)
}

func TestFolderDeletedMidScanIsSkipped(t *testing.T) {
	e := newEnv(t)
	docs, _ := e.standardTree()
	e.scan()

	e.fake.ListHook = func(folder, _ string) error {
		if folder == docs {
			return provider.ErrFolderNotFound
		}
		return nil
	}
	if sc := e.scan(); sc.Status != store.ScanCompleted {
		t.Fatalf("status = %s (%v)", sc.Status, sc.Error)
	}
	// Docs was still listed by its parent, but its contents could not be
	// confirmed, so they are swept.
	assertPaths(t, e.index(), "/a.txt", "/Docs", "/Empty")
}

func TestUntrustedNamesAndTypesAreSanitized(t *testing.T) {
	e := newEnv(t)
	long := strings.Repeat("é", 2000)
	e.fake.AddItem("", provider.RemoteItem{ID: "x1", Name: "evil\x00name\n.txt", Downloadable: true})
	e.fake.AddItem("", provider.RemoteItem{ID: "x2", Name: "bad\xffutf8.bin", Downloadable: true})
	e.fake.AddItem("", provider.RemoteItem{ID: "x3", Name: long, Downloadable: true})
	e.fake.AddItem("", provider.RemoteItem{ID: "x4", Name: "   ", Downloadable: true})
	e.fake.AddItem("", provider.RemoteItem{ID: "x5", Name: "page.html", MimeType: "text/html\"><script>", Downloadable: true})
	e.fake.AddItem("", provider.RemoteItem{ID: "x6", Name: "Doc", MimeType: "application/vnd.google-apps.document"})
	e.fake.AddItem("", provider.RemoteItem{ID: "", Name: "no id"})

	e.scan()
	idx := e.index()
	if _, ok := idx["/evilname.txt"]; !ok {
		t.Fatalf("control characters not stripped: %v", paths(idx))
	}
	if _, ok := idx["/bad�utf8.bin"]; !ok {
		t.Fatalf("invalid UTF-8 not replaced: %v", paths(idx))
	}
	if _, ok := idx["/(unnamed)"]; !ok {
		t.Fatalf("blank name not replaced: %v", paths(idx))
	}
	for p := range idx {
		if len(p) > maxNameBytes+1 {
			t.Fatalf("name not truncated: %d bytes", len(p))
		}
	}
	if m := idx["/page.html"].MimeType; m != "text/html" {
		t.Fatalf("malformed provider MIME type kept: %q", m)
	}
	if idx["/Doc"].Downloadable {
		t.Fatal("a non-downloadable item must be recorded as such")
	}
	if len(idx) != 7 { // root + 6 valid items; the id-less one is dropped
		t.Fatalf("indexed %d nodes, want 7: %v", len(idx), paths(idx))
	}
}

func TestNotSupportedAndReconnectRequired(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if err := e.store.SetAccountStatus(ctx, e.account.ID, "error"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.scanner.Start(ctx, e.account.ID, nil); !errors.Is(err, ErrNeedsReconnect) {
		t.Fatalf("Start on a broken account = %v, want ErrNeedsReconnect", err)
	}
	if e.scanner.Supported("nope") {
		t.Fatal("unknown provider reported as supported")
	}
}

// rid returns a node's provider id.
func rid(t *testing.T, f *store.File) string {
	t.Helper()
	if f == nil || f.RemoteID == nil {
		t.Fatal("node has no remote id")
	}
	return *f.RemoteID
}

func TestRepeatingPageTokenFailsTheScan(t *testing.T) {
	e := newEnv(t)
	e.fake.AddFile("", "a.txt", []byte("a"))
	e.fake.AddFile("", "b.txt", []byte("b"))
	e.fake.SetPageSize(1)
	// A buggy provider that hands back the token it was given would loop
	// forever; the scan must stop instead.
	looping := &loopingLister{Fake: e.fake}
	e.reg = provider.NewRegistry(looping)
	e.pool = pool.NewService(e.store, e.reg, mustBox(t))
	e.scanner = e.newScanner()

	sc := e.scan()
	if sc.Status != store.ScanFailed {
		t.Fatalf("status = %s, want failed", sc.Status)
	}
}

type loopingLister struct{ *providertest.Fake }

func (l *loopingLister) ListFolder(ctx context.Context, creds map[string]string, folder, token string) ([]provider.RemoteItem, string, error) {
	items, _, err := l.Fake.ListFolder(ctx, creds, folder, token)
	return items, "same-token", err
}

func mustBox(t *testing.T) *crypto.Box {
	t.Helper()
	b, err := crypto.New("test-key")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A scan started while the previous scan's worker is still exiting (its scan
// already finished in the database) must still run, not stay queued.
func TestStartWhileWorkerExitsIsNotDropped(t *testing.T) {
	e := newEnv(t)
	e.standardTree()
	hold := make(chan struct{})
	inWindow := make(chan struct{}, 1)
	var once sync.Once
	e.scanner.afterRun = func() {
		once.Do(func() { inWindow <- struct{}{}; <-hold })
	}
	first, err := e.scanner.Start(context.Background(), e.account.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	<-inWindow // first scan is completed; its worker has not exited yet
	if sc, _ := e.store.ScanByID(context.Background(), first.ID); sc.Status != store.ScanCompleted {
		t.Fatalf("first scan = %s", sc.Status)
	}
	second, err := e.scanner.Start(context.Background(), e.account.ID, nil)
	if err != nil {
		t.Fatalf("second Start: %v", err)
	}
	close(hold)
	e.scanner.Wait()
	got, _ := e.store.ScanByID(context.Background(), second.ID)
	if got.Status != store.ScanCompleted {
		t.Fatalf("scan started during worker exit ended as %q, want completed", got.Status)
	}
}

func TestDeletingAccountDuringScan(t *testing.T) {
	e := newEnv(t)
	docs, _ := e.standardTree()
	ctx := context.Background()
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	e.fake.ListHook = func(folder, _ string) error {
		if folder == docs {
			once.Do(func() { close(entered); <-release })
		}
		return nil
	}
	if _, err := e.scanner.Start(ctx, e.account.ID, nil); err != nil {
		t.Fatal(err)
	}
	<-entered
	e.scanner.Cancel(e.account.ID)
	if err := e.store.DeleteAccount(ctx, e.account.ID); err != nil {
		t.Fatal(err)
	}
	close(release)
	e.scanner.Wait()

	var n int
	if err := e.store.DB().QueryRow(`SELECT COUNT(*) FROM files WHERE origin = 'discovered'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("discovered rows after deleting the account mid-scan: %d (%v)", n, err)
	}
	if err := e.store.DB().QueryRow(`SELECT COUNT(*) FROM scans`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("scans left after deleting the account: %d (%v)", n, err)
	}
}

// Folders that only exist because of UniDisk's own uploads (S3 key prefixes)
// are hidden even when the scan fails before completing.
func TestFailedScanStillPrunesManagedOnlyFolders(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	prefix := e.fake.AddFolder("", "ab12cd34")
	key := e.fake.AddFile(prefix, "upload.bin", []byte("x"))
	acct := e.account.ID
	if _, err := e.store.CreateFile(ctx, &store.File{UserID: e.account.UserID, Name: "upload.bin",
		AccountID: &acct, RemoteID: &key}); err != nil {
		t.Fatal(err)
	}
	broken := e.fake.AddFolder("", "zz-broken")
	e.fake.AddFile("", "keep.txt", []byte("k"))
	e.fake.ListHook = func(folder, _ string) error {
		if folder == broken {
			return errors.New("HTTP 500")
		}
		return nil
	}
	if sc := e.scan(); sc.Status != store.ScanFailed {
		t.Fatalf("status = %s, want failed", sc.Status)
	}
	idx := e.index()
	if _, ok := idx["/ab12cd34"]; ok {
		t.Fatalf("managed-only prefix folder still shown after a failed scan: %v", paths(idx))
	}
	if _, ok := idx["/keep.txt"]; !ok {
		t.Fatalf("index lost entries: %v", paths(idx))
	}
}

func TestLastSyncedOnlyAfterACompletedScan(t *testing.T) {
	e := newEnv(t)
	e.standardTree()
	e.fake.ListHook = func(string, string) error { return provider.ErrReauthRequired }
	e.scan()
	if root := e.index()["/"]; root == nil || root.LastSyncedAt != nil {
		t.Fatalf("account root after a failed first scan = %+v; last_synced_at must stay empty", root)
	}
	e.fake.ListHook = nil
	if err := e.store.SetAccountStatus(context.Background(), e.account.ID, "active"); err != nil {
		t.Fatal(err)
	}
	e.scan()
	if root := e.index()["/"]; root.LastSyncedAt == nil {
		t.Fatal("last_synced_at not set by a completed scan")
	}
}

func TestFavoritesFollowIndexedFiles(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.fake.AddFile("", "kept.txt", []byte("1"))
	gone := e.fake.AddFile("", "gone.txt", []byte("2"))
	e.scan()
	for _, name := range []string{"/kept.txt", "/gone.txt"} {
		id := e.index()[name].ID
		if err := e.store.AddFavorite(ctx, store.Caller{UserID: e.account.UserID, All: true}, id); err != nil {
			t.Fatal(err)
		}
		if err := e.store.RecordUse(ctx, e.account.UserID, id, store.UsedOpened); err != nil {
			t.Fatal(err)
		}
	}
	e.fake.Remove(gone)
	e.scan()
	me := store.Caller{UserID: e.account.UserID, All: true}
	favorites, err := e.store.Favorites(ctx, me, store.Listing{})
	if err != nil || len(favorites) != 1 || favorites[0].Name != "kept.txt" {
		t.Errorf("after a rescan: %d favorites, %v", len(favorites), err)
	}
	recent, err := e.store.RecentFiles(ctx, me, 10)
	if err != nil || len(recent) != 1 || recent[0].Name != "kept.txt" {
		t.Errorf("after a rescan: %d recent, %v", len(recent), err)
	}
}
