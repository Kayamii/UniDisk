package discovery

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/unidisk/unidisk/internal/provider"
	"github.com/unidisk/unidisk/internal/store"
)

func changes(sc *store.Scan) string {
	return fmt.Sprintf("%d new, %d changed, %d removed", sc.ItemsAdded, sc.ItemsUpdated, sc.ItemsRemoved)
}

func TestScanCountsWhatChanged(t *testing.T) {
	e := newEnv(t)
	docs, deep := e.standardTree()
	edited := e.fake.AddFile("", "edited.txt", []byte("1"))
	gone := e.fake.AddFile(docs, "gone.txt", []byte("x"))
	moved := e.fake.AddFile("", "moved.txt", []byte("x"))
	expect := func(what, want string) {
		t.Helper()
		if got := changes(e.scan()); got != want {
			t.Errorf("%s: %s, want %s", what, got, want)
		}
	}
	expect("first scan", "11 new, 0 changed, 0 removed")
	expect("nothing happened", "0 new, 0 changed, 0 removed")

	e.fake.AddFile("", "n1.txt", nil)
	e.fake.AddFile(deep, "n2.txt", nil)
	e.fake.Edit(edited, []byte("22"))
	e.fake.Remove(gone)
	expect("two added, one edited, one deleted", "2 new, 1 changed, 1 removed")

	e.fake.Move(moved, docs)
	e.fake.Rename(deep, "Deeply")
	expect("a file moved, a folder renamed", "0 new, 2 changed, 0 removed")

	// Deep holds c.md, n2.txt and Deeper with d.bin.
	e.fake.Remove(deep)
	expect("a folder deleted with what's in it", "0 new, 0 changed, 5 removed")
}

// A folder that only holds UniDisk's own uploads (as on S3) is added and
// dropped by every scan; that isn't news.
func TestFoldersOfManagedFilesAreNotCountedAsNew(t *testing.T) {
	e := newEnv(t)
	prefix := e.fake.AddFolder("", "ab12")
	id := e.fake.AddFile(prefix, "upload.txt", []byte("x"))
	if _, err := e.store.CreateFile(context.Background(), &store.File{
		UserID: e.account.UserID, Name: "upload.txt", AccountID: &e.account.ID, RemoteID: &id}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if got := changes(e.scan()); got != "0 new, 0 changed, 0 removed" {
			t.Errorf("scan of UniDisk's own upload: %s", got)
		}
	}
}

// Google Drive can list one file in several folders. It's indexed in the first,
// and isn't a change every time.
func TestFileInSeveralFoldersIsNotAChange(t *testing.T) {
	e := newEnv(t)
	a, b := e.fake.AddFolder("", "A"), e.fake.AddFolder("", "B")
	shared := provider.RemoteItem{ID: "shared", Name: "shared.txt", Size: 1, Downloadable: true}
	e.fake.AddItem(a, shared)
	e.fake.AddItem(b, shared)
	for _, want := range []string{"3 new, 0 changed, 0 removed", "0 new, 0 changed, 0 removed"} {
		if got := changes(e.scan()); got != want {
			t.Errorf("%s, want %s", got, want)
		}
		assertPaths(t, e.index(), "/A", "/A/shared.txt", "/B")
	}
}

// Stopping leaves no empty folders for uploads the scan hadn't come to.
func TestStopLeavesNoFoldersOfManagedFiles(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	first := e.fake.AddFolder("", "first")
	for _, dir := range []string{"ab12cd34", "other"} {
		e.fake.AddItem("", provider.RemoteItem{ID: dir + "/", Name: dir, IsDir: true})
	}
	key := "ab12cd34/upload.txt"
	if _, err := e.store.CreateFile(ctx, &store.File{
		UserID: e.account.UserID, Name: "upload.txt", AccountID: &e.account.ID, RemoteID: &key}); err != nil {
		t.Fatal(err)
	}
	at, release := make(chan struct{}), make(chan struct{})
	e.fake.ListHook = func(folder, _ string) error {
		if folder == first {
			close(at)
			<-release
		}
		return nil
	}
	if _, err := e.scanner.Start(ctx, e.account.ID, nil); err != nil {
		t.Fatal(err)
	}
	<-at
	sc, err := e.scanner.Stop(ctx, e.account.ID)
	close(release)
	e.scanner.Wait()
	if err != nil || sc.ItemsAdded != 2 {
		t.Errorf("stop: %+v, %v; want 2 new", sc, err)
	}
	assertPaths(t, e.index(), "/first", "/other")
}

// Resume launches every active scan again, running or not; Stop must still
// interrupt the one that runs.
func TestStopAfterResumeInterruptsTheWorker(t *testing.T) {
	e := newEnv(t)
	e.standardTree()
	ctx := context.Background()
	for range maxConcurrentScans {
		e.scanner.sem <- struct{}{} // so the worker waits until it's interrupted
	}
	if _, err := e.scanner.Start(ctx, e.account.ID, nil); err != nil {
		t.Fatal(err)
	}
	if err := e.scanner.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := e.scanner.Stop(ctx, e.account.ID); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { e.scanner.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Error("the worker still runs")
	}
	for range maxConcurrentScans {
		<-e.scanner.sem
	}
	<-done
}

func TestStopKeepsTheIndex(t *testing.T) {
	e := newEnv(t)
	docs, _ := e.standardTree()
	e.scan()
	ctx := context.Background()

	// Stop while Docs is being listed. The root was listed already, so
	// everything below Docs is still unseen by this scan.
	at, release := make(chan struct{}), make(chan struct{})
	e.fake.ListHook = func(folder, _ string) error {
		if folder == docs {
			close(at)
			<-release
		}
		return nil
	}
	started, err := e.scanner.Start(ctx, e.account.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	<-at
	calls := e.fake.ListCalls()
	stopped, err := e.scanner.Stop(ctx, e.account.ID)
	if err != nil || stopped.ID != started.ID || stopped.Status != store.ScanCancelled || stopped.FinishedAt == nil {
		t.Fatalf("stop: %+v, %v", stopped, err)
	}
	close(release)
	e.scanner.Wait()
	e.fake.ListHook = nil
	if n := e.fake.ListCalls(); n != calls {
		t.Errorf("%d more listing calls after the stop", n-calls)
	}
	assertPaths(t, e.index(), standardPaths...)

	// The worker can't record anything any more, least of all that the scan is
	// complete, which would remove what it hadn't seen.
	page := store.ScanPage{ScanID: started.ID, Account: e.account, Items: []store.DiscoveredItem{{RemoteID: "late", Name: "late.txt"}}}
	if _, err := e.store.CommitScanPage(ctx, page); !errors.Is(err, store.ErrScanEnded) {
		t.Errorf("recording a page of a stopped scan: %v, want ErrScanEnded", err)
	}
	if err := e.store.FinishScan(ctx, started.ID, e.account.ID); !errors.Is(err, store.ErrScanEnded) {
		t.Errorf("finishing a stopped scan: %v, want ErrScanEnded", err)
	}
	if err := e.store.FailScan(ctx, started.ID, e.account.ID, "x"); !errors.Is(err, store.ErrScanEnded) {
		t.Errorf("failing a stopped scan: %v, want ErrScanEnded", err)
	}
	assertPaths(t, e.index(), standardPaths...)

	if _, err := e.scanner.Stop(ctx, e.account.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("stopping again: %v, want ErrNotFound", err)
	}
	if sc := e.scan(); sc.Status != store.ScanCompleted {
		t.Errorf("next scan: %s", sc.Status)
	}
}

func TestStopAScanThatIsWaiting(t *testing.T) {
	e := newEnv(t)
	e.standardTree()
	for range maxConcurrentScans {
		e.scanner.sem <- struct{}{} // others are scanning
	}
	ctx := context.Background()
	if _, err := e.scanner.Start(ctx, e.account.ID, nil); err != nil {
		t.Fatal(err)
	}
	if sc, err := e.scanner.Stop(ctx, e.account.ID); err != nil || sc.Status != store.ScanCancelled {
		t.Fatalf("stop: %+v, %v", sc, err)
	}
	for range maxConcurrentScans {
		<-e.scanner.sem
	}
	e.scanner.Wait()
	if n := e.fake.ListCalls(); n != 0 {
		t.Errorf("%d listing calls for a scan stopped before it began", n)
	}
}

func TestSchedule(t *testing.T) {
	e := newEnv(t)
	e.standardTree()
	ctx := context.Background()
	// due runs the schedule as of a moment and says whether it scanned.
	last := int64(0)
	due := func(now time.Time) bool {
		t.Helper()
		e.scanner.startDue(ctx, now)
		e.scanner.Wait()
		scans, err := e.store.LatestScans(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(scans) == 0 || scans[0].ID == last {
			return false
		}
		last = scans[0].ID
		return true
	}
	now := time.Now()
	if due(now.Add(1000 * time.Hour)) {
		t.Fatal("scanned an account without an interval")
	}
	hour := 60
	if err := e.store.SetSyncInterval(ctx, e.account.ID, &hour); err != nil {
		t.Fatal(err)
	}
	if !due(now.Add(time.Minute)) {
		t.Fatal("an account that was never scanned isn't due")
	}
	sc, err := e.store.ScanByID(ctx, last)
	if err != nil || sc.Status != store.ScanCompleted || sc.RequestedBy != nil {
		t.Fatalf("scheduled scan: %+v, %v", sc, err)
	}
	if due(sc.FinishedAt.Add(time.Hour - time.Second)) {
		t.Error("scanned before the hour was over")
	}
	if !due(sc.FinishedAt.Add(time.Hour)) {
		t.Error("not scanned after an hour")
	}

	// A failure waits its turn too.
	e.fake.ListHook = func(string, string) error { return errors.New("down") }
	if !due(time.Now().Add(2 * time.Hour)) {
		t.Fatal("not due")
	}
	e.fake.ListHook = nil
	if sc, _ := e.store.ScanByID(ctx, last); sc.Status != store.ScanFailed {
		t.Fatalf("status %s, want failed", sc.Status)
	}
	if due(time.Now().Add(time.Minute)) {
		t.Error("tried a failed account again at once")
	}

	if err := e.store.SetAccountStatus(ctx, e.account.ID, "error"); err != nil {
		t.Fatal(err)
	}
	if due(time.Now().Add(1000 * time.Hour)) {
		t.Error("scanned an account that needs to be reconnected")
	}
	if err := e.store.SetAccountStatus(ctx, e.account.ID, "active"); err != nil {
		t.Fatal(err)
	}
	if err := e.store.SetSyncInterval(ctx, e.account.ID, nil); err != nil {
		t.Fatal(err)
	}
	if due(time.Now().Add(1000 * time.Hour)) {
		t.Error("scanned after the interval was turned off")
	}
}

func TestScheduleStopsOnShutdown(t *testing.T) {
	e := newEnv(t)
	e.scanner.RunSchedule()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	e.scanner.Shutdown(ctx)
	if ctx.Err() != nil {
		t.Fatal("the schedule kept running")
	}
}
