package pool

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/unidisk/unidisk/internal/provider"
	"github.com/unidisk/unidisk/internal/store"
)

// send sends data from offset on in chunks of 10 bytes, up to n of them.
func send(svc *Service, c store.Caller, u *store.UploadSession, data []byte, offset, n int) error {
	for ; n > 0 && offset < len(data); n-- {
		end := min(offset+int(u.ChunkSize), len(data))
		if err := svc.SendChunk(context.Background(), c, u.ID, int64(offset), data[offset:end], true, func() {}); err != nil {
			return err
		}
		offset = end
	}
	return nil
}

func random(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

func start(t *testing.T, svc *Service, c store.Caller, u store.UploadSession) *store.UploadSession {
	t.Helper()
	u.UserID = c.UserID
	if u.MimeType == "" {
		u.MimeType = "text/plain"
	}
	if err := svc.StartUpload(context.Background(), &u); err != nil {
		t.Fatal(err)
	}
	return &u
}

func session(t *testing.T, svc *Service, u *store.UploadSession) *store.UploadSession {
	t.Helper()
	now, _, err := svc.UploadSession(context.Background(), u.UserID, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	return now
}

func TestUploadInChunks(t *testing.T) {
	svc, st, fake, _, c := trashFixture(t, 0)
	fake.ChunkSize = 10
	ctx := context.Background()
	data := random(35)
	u := start(t, svc, c, store.UploadSession{Name: "a.txt", SizeBytes: 35})
	if strings.Contains(u.State, "session") {
		t.Error("the provider's state isn't encrypted")
	}

	if err := send(svc, c, u, data, 0, 2); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		offset int64
		chunk  []byte
		want   error
	}{
		{10, data[10:20], ErrUploadOffset}, {30, data[30:], ErrUploadOffset},
		{20, data[20:25], ErrUploadChunk}, {20, data[20:35], ErrUploadChunk}, {20, nil, ErrUploadChunk},
	} {
		if err := svc.SendChunk(ctx, c, u.ID, tc.offset, tc.chunk, true, func() {}); !errors.Is(err, tc.want) {
			t.Errorf("%d bytes at %d: %v, want %v", len(tc.chunk), tc.offset, err, tc.want)
		}
	}
	// It goes on after a restart, and after answers from the provider that
	// got lost, also the last one.
	svc = NewService(st, svc.registry, svc.crypto)
	lost := errors.New("lost")
	fake.AfterSend = func(int64) error { return lost }
	if err := send(svc, c, u, data, 20, 1); !errors.Is(err, lost) {
		t.Fatal(err)
	}
	if now := session(t, svc, u); now.Offset != 20 || now.Status != store.UploadActive {
		t.Fatalf("after a lost answer: %+v", now)
	}
	fake.AfterSend = nil
	if err := send(svc, c, u, data, 20, 9); err != nil {
		t.Fatal(err)
	}
	now := session(t, svc, u)
	if now.Status != store.UploadCompleted || now.Offset != 35 || now.State != "" || now.Replaced {
		t.Fatalf("at the end: %+v", now)
	}
	f, err := st.FileByID(ctx, *now.FileID)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if f.Name != "a.txt" || f.SizeBytes != 35 || f.SHA256 != hex.EncodeToString(sum[:]) || !bytes.Equal(fake.Content(*f.RemoteID), data) {
		t.Errorf("the file is %+v", f)
	}
	if err := send(svc, c, u, data, 30, 1); !errors.Is(err, store.ErrUploadOver) {
		t.Errorf("a chunk after the end: %v", err)
	}
	if err := svc.CancelUpload(ctx, c.UserID, u.ID); !errors.Is(err, store.ErrUploadOver) {
		t.Errorf("cancel after the end: %v", err)
	}
	if fake.Sessions() != 0 || len(fake.Aborts()) != 0 || len(fake.Deletes()) != 0 {
		t.Errorf("left at the provider: %d, aborted %v, deleted %v", fake.Sessions(), fake.Aborts(), fake.Deletes())
	}
	if _, err := svc.store.UploadByID(ctx, c.UserID+1, u.ID, time.Now()); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("someone else's session: %v", err)
	}
}

// The same content sent in one request has the same checksum.
func TestUploadChecksum(t *testing.T) {
	svc, _, _, _, c := trashFixture(t, 0)
	f, err := svc.Upload(context.Background(), c.UserID, nil, "a", -1, "", strings.NewReader("abc"))
	if err != nil {
		t.Fatal(err)
	}
	if f.SHA256 != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Errorf("checksum %q", f.SHA256)
	}
}

func TestUploadInChunksOverANameTakenMeanwhile(t *testing.T) {
	svc, st, fake, _, c := trashFixture(t, 0)
	fake.ChunkSize = 10
	ctx := context.Background()
	folder, err := st.CreateFile(ctx, &store.File{UserID: c.UserID, Name: "folder", IsDir: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		mode, status, name string
		replaced           bool
	}{
		{"", store.UploadFailed, "", false},
		{"version", store.UploadCompleted, "version.txt", true},
		{"rename", store.UploadCompleted, "rename (2).txt", false},
	} {
		u := start(t, svc, c, store.UploadSession{Name: tc.mode + ".txt", ParentID: &folder.ID, SizeBytes: 15, OnConflict: tc.mode})
		data := random(15)
		if err := send(svc, c, u, data, 0, 1); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Upload(ctx, c.UserID, &folder.ID, tc.mode+".txt", 1, "", strings.NewReader("1")); err != nil {
			t.Fatal(err)
		}
		err := send(svc, c, u, data, 10, 1)
		if (tc.status == store.UploadFailed) != errors.Is(err, store.ErrNameTaken) || tc.status == store.UploadCompleted && err != nil {
			t.Fatalf("%q: %v", tc.mode, err)
		}
		now := session(t, svc, u)
		if now.Status != tc.status || now.Replaced != tc.replaced || now.State != "" {
			t.Fatalf("%q: %+v", tc.mode, now)
		}
		if tc.status == store.UploadFailed {
			if now.Error != store.ErrNameTaken.Error() || len(fake.Deletes()) != 1 {
				t.Errorf("failed with %q, deleted %v", now.Error, fake.Deletes())
			}
			continue
		}
		f, err := st.FileByID(ctx, *now.FileID)
		if err != nil || f.Name != tc.name || f.SizeBytes != 15 {
			t.Errorf("%q: %+v, %v", tc.mode, f, err)
		}
	}
}

// The answer to the last chunk gets lost, and the file is gone from where it was
// when the client sends the chunk again: its content stays.
func TestLastChunkAgain(t *testing.T) {
	svc, st, fake, _, c := trashFixture(t, 0)
	fake.ChunkSize = 10
	ctx := context.Background()
	u := start(t, svc, c, store.UploadSession{Name: "a.txt", SizeBytes: 5})
	if err := send(svc, c, u, []byte("12345"), 0, 1); err != nil {
		t.Fatal(err)
	}
	id := *session(t, svc, u).FileID
	if _, err := svc.Replace(ctx, c, mustFile(t, st, id), 1, "", strings.NewReader("2")); err != nil {
		t.Fatal(err)
	}
	if err := send(svc, c, u, []byte("12345"), 0, 1); !errors.Is(err, store.ErrUploadOver) {
		t.Errorf("the last chunk again: %v", err)
	}
	if err := svc.CancelUpload(ctx, c.UserID, u.ID); !errors.Is(err, store.ErrUploadOver) {
		t.Errorf("cancel after the end: %v", err)
	}
	if n := len(fake.Deletes()); n != 0 {
		t.Errorf("%d objects deleted", n)
	}
	if all, err := st.ListRootOwnedBy(ctx, c.UserID, store.Listing{Type: store.TypeAny, Sort: store.SortName}); err != nil || len(all) != 1 {
		t.Errorf("%d files, %v; want one", len(all), err)
	}

	// The file and the end of the session are one step: none without the other.
	u = start(t, svc, c, store.UploadSession{Name: "b.txt", SizeBytes: 5})
	if err := svc.CancelUpload(ctx, c.UserID, u.ID); err != nil {
		t.Fatal(err)
	}
	content := store.FileContent{AccountID: u.AccountID, RemoteID: "r", SizeBytes: 5, UploadID: u.ID}
	for _, replace := range []*int64{nil, &id} {
		u.ReplaceID = replace
		if err := svc.recordUpload(ctx, c, u, content, true); !errors.Is(err, store.ErrUploadOver) {
			t.Errorf("replace %v: recorded for a cancelled upload: %v", replace != nil, err)
		}
	}
	if all, err := st.ListRootOwnedBy(ctx, c.UserID, store.Listing{Type: store.TypeAny, Sort: store.SortName}); err != nil || len(all) != 1 || all[0].SizeBytes != 1 {
		t.Errorf("a cancelled upload left something: %+v, %v", all, err)
	}
}

func mustFile(t *testing.T, st *store.Store, id int64) *store.File {
	t.Helper()
	f, err := st.FileByID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestUploadsThatEnd(t *testing.T) {
	svc, _, fake, _, c := trashFixture(t, 0)
	fake.ChunkSize = 10
	ctx := context.Background()
	data := random(25)
	begin := func(name string) *store.UploadSession {
		u := start(t, svc, c, store.UploadSession{Name: name, SizeBytes: 25})
		if err := send(svc, c, u, data, 0, 1); err != nil {
			t.Fatal(err)
		}
		return u
	}
	missing := func(what string, u *store.UploadSession, aborts int) {
		t.Helper()
		if _, _, err := svc.UploadSession(ctx, c.UserID, u.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s: %v, want ErrNotFound", what, err)
		}
		if len(fake.Aborts()) != aborts || fake.Sessions() != 0 {
			t.Errorf("%s: aborted %v, %d left", what, fake.Aborts(), fake.Sessions())
		}
	}

	u := begin("cancelled")
	if err := svc.CancelUpload(ctx, c.UserID, u.ID); err != nil {
		t.Fatal(err)
	}
	missing("cancelled", u, 1)

	// Cancelled while a chunk is stored, the last one or another.
	for i, offset := range []int{10, 20} {
		u = begin("cancelled meanwhile")
		if err := send(svc, c, u, data, 10, i); err != nil {
			t.Fatal(err)
		}
		fake.SendHook = func(int64) error { return svc.CancelUpload(ctx, c.UserID, u.ID) }
		err := send(svc, c, u, data, offset, 1)
		fake.SendHook = nil
		if !errors.Is(err, store.ErrUploadOver) {
			t.Errorf("chunk of a cancelled upload: %v", err)
		}
		missing("cancelled during a chunk", u, 2+i)
	}
	if len(fake.Uploads()) != 1 || len(fake.Deletes()) != 1 {
		t.Errorf("finished %v, deleted %v: want the one that was cancelled during its last chunk", fake.Uploads(), fake.Deletes())
	}

	// Nobody continues it. The expiry moves with every chunk.
	u = begin("expired")
	if d := time.Until(session(t, svc, u).ExpiresAt); d < 23*time.Hour || d > 24*time.Hour {
		t.Errorf("expires in %v", d)
	}
	must(t, svc.cleanUploads(ctx, time.Now().Add(23*time.Hour)))
	if fake.Sessions() != 1 {
		t.Fatal("given up too early")
	}
	must(t, svc.cleanUploads(ctx, time.Now().Add(25*time.Hour)))
	missing("expired", u, 4)

	// The provider drops it.
	u = begin("dropped")
	fake.SendHook = func(int64) error { return provider.UploadGone(errors.New("404 secret details")) }
	if err := send(svc, c, u, data, 10, 1); !errors.Is(err, provider.ErrUploadGone) {
		t.Fatal(err)
	}
	fake.SendHook = nil
	if now := session(t, svc, u); now.Status != store.UploadFailed || now.Error == "" || strings.Contains(now.Error, "secret") {
		t.Errorf("dropped by the provider: %+v", now)
	}

	// Its account is disconnected.
	u = begin("disconnected")
	aborts := len(fake.Aborts())
	svc.AbortUploadsTo(ctx, u.AccountID)
	if now := session(t, svc, u); now.Status != store.UploadFailed || len(fake.Aborts()) != aborts+1 {
		t.Errorf("disconnected: %+v, aborted %v", now, fake.Aborts())
	}
	// What failed is told for a while, and then forgotten.
	for _, tc := range []struct {
		in   time.Duration
		kept bool
	}{{store.UploadHistory - time.Hour, true}, {store.UploadHistory + time.Hour, false}} {
		must(t, svc.cleanUploads(ctx, time.Now().Add(tc.in)))
		if _, err := svc.store.UploadByID(ctx, c.UserID, u.ID, time.Now()); (err == nil) != tc.kept {
			t.Errorf("a failed upload after %v: %v, want kept %v", tc.in, err, tc.kept)
		}
		if holds, err := svc.store.UploadHoldsParts(ctx, u.ID); err != nil || holds {
			t.Errorf("a failed upload after %v holds parts (%v)", tc.in, err)
		}
	}
}

func TestSlowChunk(t *testing.T) {
	svc, _, fake, _, c := trashFixture(t, 0)
	fake.ChunkSize = 10
	old := answerWithin
	answerWithin = 20 * time.Millisecond
	t.Cleanup(func() { answerWithin = old })
	u := start(t, svc, c, store.UploadSession{Name: "a", SizeBytes: 5})
	release := make(chan struct{})
	fake.SendHook = func(int64) error { <-release; return nil }
	for range 2 { // the client tries again, and it's still busy
		if err := send(svc, c, u, []byte("12345"), 0, 1); !errors.Is(err, ErrUploadBusy) {
			t.Fatalf("%v, want ErrUploadBusy", err)
		}
	}
	if _, busy, err := svc.UploadSession(context.Background(), c.UserID, u.ID); err != nil || !busy {
		t.Errorf("busy %v, %v", busy, err)
	}
	close(release)
	svc.WaitForUploads(context.Background())
	if now := session(t, svc, u); now.Status != store.UploadCompleted {
		t.Errorf("%+v", now)
	}
	if n := len(fake.Uploads()); n != 1 {
		t.Errorf("%d uploads", n)
	}
}

// Storing a chunk fails after its client was told to ask again: it hears why.
// And however long the last one takes, the upload doesn't expire meanwhile.
func TestSlowChunkFails(t *testing.T) {
	svc, st, fake, _, c := trashFixture(t, 0)
	fake.ChunkSize = 10
	ctx := context.Background()
	old := answerWithin
	answerWithin = 20 * time.Millisecond
	t.Cleanup(func() { answerWithin = old })
	u := start(t, svc, c, store.UploadSession{Name: "a", SizeBytes: 5})
	if err := st.AdvanceUpload(ctx, u.ID, 0, u.State, time.Now(), time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	release := make(chan error)
	fake.SendHook = func(int64) error { return <-release }
	if err := send(svc, c, u, []byte("12345"), 0, 1); !errors.Is(err, ErrUploadBusy) {
		t.Fatalf("%v, want ErrUploadBusy", err)
	}
	must(t, svc.cleanUploads(ctx, time.Now().Add(time.Hour)))
	release <- errors.New("secret detail")
	svc.WaitForUploads(ctx)
	now, busy, err := svc.UploadSession(ctx, c.UserID, u.ID)
	if err != nil || busy || now.Status != store.UploadActive || now.Offset != 0 || now.Error == "" || strings.Contains(now.Error, "secret") {
		t.Fatalf("%+v, busy %v, %v", now, busy, err)
	}
	if time.Until(now.ExpiresAt) < finishTimeout {
		t.Errorf("expires at %v, before the last chunk had to be stored", now.ExpiresAt)
	}
	fake.SendHook = nil
	if err := send(svc, c, u, []byte("12345"), 0, 1); err != nil {
		t.Fatal(err)
	}
	if now := session(t, svc, u); now.Status != store.UploadCompleted || now.Error != "" {
		t.Errorf("%+v", now)
	}
}

// wholeFiles is a provider that takes no chunks.
type wholeFiles struct{ provider.Provider }

func TestSpooledUpload(t *testing.T) {
	svc, st, fake, _, c := trashFixture(t, 0)
	svc.registry = provider.NewRegistry(wholeFiles{fake})
	ctx, dir := context.Background(), filepath.Join(t.TempDir(), "uploads")
	mb := func(n int64) store.UploadSession {
		return store.UploadSession{UserID: c.UserID, Name: "a.txt", MimeType: "text/plain", SizeBytes: n << 20}
	}
	try := func(n int64) error { u := mb(n); return svc.StartUpload(ctx, &u) }
	if err := try(1); !errors.Is(err, ErrNoSessions) {
		t.Errorf("without a spool: %v", err)
	}
	svc.UseSpool(dir, 30<<20)
	if err := try(31); !errors.Is(err, ErrNoSessions) {
		t.Errorf("larger than the spool: %v", err)
	}
	u := start(t, svc, c, mb(20))
	if err := try(11); !errors.Is(err, ErrNoSessions) {
		t.Errorf("no room next to the first: %v", err)
	}
	data := random(20 << 20)
	if err := send(svc, c, u, data, 0, 2); err != nil {
		t.Fatal(err)
	}
	if n := len(fake.Uploads()); n != 0 {
		t.Fatalf("%d uploads before the end", n)
	}
	if err := send(svc, c, u, data, 16<<20, 1); err != nil {
		t.Fatal(err)
	}
	f, err := st.FileByID(ctx, *session(t, svc, u).FileID)
	if err != nil || !bytes.Equal(fake.Content(*f.RemoteID), data) {
		t.Errorf("stored something else (%v)", err)
	}
	left := func() int {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		return len(entries)
	}
	if n := left(); n != 0 {
		t.Errorf("%d files left in the spool", n)
	}
	// Upload requests get half of it, and lose what nobody sends to in an hour.
	q, err := st.CreateUploadRequest(ctx, &store.UploadRequest{Token: "t", CreatedBy: c.UserID, Title: "x", MaxFiles: 5, MaxFileBytes: 1 << 30})
	if err != nil {
		t.Fatal(err)
	}
	asked := func(n int64) store.UploadSession { s := mb(n); s.RequestID = &q.ID; return s }
	big, more := asked(16), asked(6)
	if err := svc.StartUpload(ctx, &big); !errors.Is(err, ErrNoSessions) {
		t.Errorf("more than half for a request: %v", err)
	}
	first := start(t, svc, c, asked(10))
	if err := svc.StartUpload(ctx, &more); !errors.Is(err, ErrNoSessions) {
		t.Errorf("more than half for all requests: %v", err)
	}
	if wait := first.ExpiresAt.Sub(first.CreatedAt); wait != time.Hour {
		t.Errorf("kept for %v without a part", wait)
	}
	must(t, svc.cleanUploads(ctx, time.Now().Add(61*time.Minute)))
	if n := left(); n != 0 {
		t.Errorf("%d files left for a request", n)
	}
	// Cancelled; and one whose session is gone with its account.
	u = start(t, svc, c, mb(20))
	if err := svc.CancelUpload(ctx, c.UserID, u.ID); err != nil || left() != 0 {
		t.Errorf("cancelled: %v, %d files left", err, left())
	}
	start(t, svc, c, mb(20))
	if err := st.DeleteAccount(ctx, u.AccountID); err != nil {
		t.Fatal(err)
	}
	must(t, svc.cleanUploads(ctx, time.Now()))
	if left() != 1 {
		t.Error("cleaned up something new")
	}
	must(t, svc.cleanUploads(ctx, time.Now().Add(2*time.Hour)))
	if left() != 0 {
		t.Error("a file without an upload is kept")
	}
}
