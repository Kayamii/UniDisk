package pool

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/unidisk/unidisk/internal/provider"
	"github.com/unidisk/unidisk/internal/provider/providertest"
	"github.com/unidisk/unidisk/internal/store"
)

// text is content that gets much smaller, noise content that doesn't.
func text(size int) []byte {
	var b bytes.Buffer
	for i := 0; b.Len() < size; i++ {
		fmt.Fprintf(&b, "line %d of the log says nothing new\n", i)
	}
	return b.Bytes()[:size]
}

func noise(size int) []byte {
	b := make([]byte, size)
	x := uint64(88172645463325252)
	for i := range b {
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
		b[i] = byte(x)
	}
	return b
}

type compressFixture struct {
	*Service
	t    *testing.T
	st   *store.Store
	fake *providertest.Fake
	me   store.Caller
}

func newCompressFixture(t *testing.T) *compressFixture {
	svc, st, fake, _, c := trashFixture(t, 0)
	svc.CompressIn(t.TempDir())
	return &compressFixture{svc, t, st, fake, c}
}

func (f *compressFixture) upload(name string, b []byte) *store.File {
	f.t.Helper()
	file, err := f.Upload(context.Background(), f.me.UserID, nil, name, int64(len(b)), "text/plain", bytes.NewReader(b))
	if err != nil {
		f.t.Fatal(err)
	}
	return file
}

func (f *compressFixture) file(id int64) *store.File {
	f.t.Helper()
	file, err := f.st.AnyFileByID(context.Background(), id)
	if err != nil {
		f.t.Fatal(err)
	}
	return file
}

// run compresses what's queued.
func (f *compressFixture) run() {
	f.t.Helper()
	must(f.t, f.compressQueued(context.Background()))
	left, err := os.ReadDir(f.compressDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) || len(left) > 0 {
		f.t.Errorf("temporary files left: %v, %v", left, err)
	}
	must(f.t, f.st.CheckObjects(context.Background()))
}

func (f *compressFixture) clean(after time.Duration) {
	f.t.Helper()
	must(f.t, f.cleanObjects(context.Background(), time.Now().Add(after)))
}

func (f *compressFixture) state(id int64) string {
	f.t.Helper()
	c, err := f.st.CompressionOf(context.Background(), id, time.Now())
	if err != nil {
		f.t.Fatal(err)
	}
	if c.Files > 0 {
		return "compressed"
	}
	if c.Failing > 0 {
		return "waiting"
	}
	if c.Queued > 0 {
		return "queued"
	}
	for why := range c.Skipped {
		return why
	}
	return ""
}

func (f *compressFixture) reads(what string, id int64, want []byte) *Content {
	f.t.Helper()
	ctx := context.Background()
	c, err := f.FileContent(ctx, f.file(id))
	if err != nil {
		f.t.Fatalf("%s: %v", what, err)
	}
	body, err := c.Open(ctx)
	if err != nil {
		f.t.Fatalf("%s: %v", what, err)
	}
	got, err := io.ReadAll(body)
	_ = body.Close()
	if err != nil || !bytes.Equal(got, want) || c.Size != int64(len(want)) {
		f.t.Errorf("%s: read %d bytes (size %d), %v; want the %d of the original", what, len(got), c.Size, err, len(want))
	}
	return c
}

func TestCompress(t *testing.T) {
	f := newCompressFixture(t)
	ctx := context.Background()
	b := text(3<<20 + 12345)
	file := f.upload("app.log", b)
	was := f.reads("before", file.ID, b)
	must(t, f.Compress(ctx, file.ID))
	if s := f.state(file.ID); s != "queued" {
		t.Errorf("asked for: %q", s)
	}
	f.run()

	now := f.reads("after", file.ID, b)
	if now.ETag != was.ETag {
		t.Error("the ETag changed, but not the content")
	}
	if !now.at.Zstd || now.at.StoredAs >= int64(len(b))/5 || len(f.fake.Content(now.at.RemoteID)) != int(now.at.StoredAs) {
		t.Errorf("stored as %+v", now.at)
	}
	got := f.file(file.ID)
	if *got.RemoteID != now.at.RemoteID || got.SizeBytes != file.SizeBytes || got.SHA256 != file.SHA256 || !got.UpdatedAt.Equal(file.UpdatedAt) {
		t.Errorf("the file is now %+v, was %+v", got, file)
	}
	used, err := f.st.FileBytesByAccount(ctx, []int64{*file.AccountID})
	if err != nil || used[*file.AccountID] != now.at.StoredAs+int64(len(b)) {
		t.Errorf("used %v, %v", used, err)
	}
	for _, part := range [][2]int64{{0, 10}, {1<<20 - 5, 10}, {3 << 20, 12345}, {0, int64(len(b))}, {2_000_000, 1}} {
		body, err := now.OpenRange(ctx, part[0], part[1])
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(body)
		if err != nil || !bytes.Equal(got, b[part[0]:part[0]+part[1]]) {
			t.Errorf("part %v: %d bytes, %v", part, len(got), err)
		}
	}

	// Downloads that began before can go on for a while.
	f.clean(originalFor - time.Minute)
	if len(f.fake.Deletes()) != 0 {
		t.Fatalf("deleted %v too early", f.fake.Deletes())
	}
	must(t, f.st.KeepAllObjects(ctx)) // a restart meanwhile
	f.clean(originalFor + time.Minute)
	if d := f.fake.Deletes(); len(d) != 1 || d[0] != *file.RemoteID {
		t.Fatalf("deleted %v, want the original", d)
	}
	f.clean(100 * time.Hour)
	must(t, f.st.CheckObjects(ctx))
	f.reads("without the original", file.ID, b)
	// Asking again changes nothing.
	must(t, f.Compress(ctx, file.ID))
	f.run()
	if len(f.fake.Uploads()) != 2 {
		t.Errorf("uploads: %v", f.fake.Uploads())
	}
	verify(t, f.Service, time.Now(), false)
	verify(t, f.Service, time.Now().Add(40*24*time.Hour), false)
	if p := problems(t, f.st); p != "" {
		t.Errorf("checks say %q", p)
	}

	// As a version, restored, in an archive, and deleted for good.
	if _, err := f.Replace(ctx, f.me, f.file(file.ID), 3, "text/plain", strings.NewReader("new")); err != nil {
		t.Fatal(err)
	}
	f.reads("replaced", file.ID, []byte("new"))
	versions, err := f.st.Versions(ctx, file.ID)
	if err != nil || len(versions) != 1 {
		t.Fatal(versions, err)
	}
	old, err := f.VersionContent(ctx, file.ID, versions[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	body, err := old.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(body); err != nil || !bytes.Equal(got, b) || old.ETag != was.ETag {
		t.Errorf("older version: %d bytes, %v", len(got), err)
	}
	if _, err := f.RestoreVersion(ctx, f.me, file.ID, versions[0].ID); err != nil {
		t.Fatal(err)
	}
	f.reads("restored", file.ID, b)
	var archive bytes.Buffer
	must(t, f.WriteZip(ctx, &archive, "x", []*store.TreeItem{{File: *f.file(file.ID), Depth: 1}}, nil))
	if z, err := zip.NewReader(bytes.NewReader(archive.Bytes()), int64(archive.Len())); err != nil {
		t.Error(err)
	} else if last := z.File[len(z.File)-1]; last.UncompressedSize64 != uint64(len(b)) {
		t.Errorf("archive: %s has %d bytes", last.Name, last.UncompressedSize64)
	}
	must(t, f.Delete(ctx, file.ID))
	if len(f.fake.Tree()) != 0 {
		t.Errorf("left at the provider: %v", f.fake.Tree())
	}
}

func TestCompressSkips(t *testing.T) {
	f := newCompressFixture(t)
	ctx := context.Background()
	want := map[*store.File]string{
		f.upload("noise.bin", noise(2<<20)): store.SkippedNoGain,
		// It starts well, but the rest is what counts.
		f.upload("mixed.bin", append(text(2<<20), noise(30<<20)...)): store.SkippedNoGain,
		f.upload("small.txt", text(1000)):                            store.SkippedSmall,
		f.upload("Photo.JPG", text(2<<20)):                           store.SkippedType,
	}
	for file := range want {
		must(t, f.Compress(ctx, file.ID))
	}
	uploads := len(f.fake.Uploads())
	f.run()
	for file, why := range want {
		if got := f.state(file.ID); got != why {
			t.Errorf("%s: %q, want %q", file.Name, got, why)
		}
	}
	if len(f.fake.Uploads()) != uploads || len(f.fake.Deletes()) != 0 {
		t.Errorf("uploaded %d, deleted %v", len(f.fake.Uploads())-uploads, f.fake.Deletes())
	}
}

func TestSkipReason(t *testing.T) {
	for _, c := range []struct{ name, mime, want string }{
		{"a.log", "text/plain", ""}, {"dump.sql", "application/octet-stream", ""}, {"a", "", ""},
		{"a.bmp", "image/bmp", ""}, {"a.tif", "image/tiff", ""}, {"a.svg", "image/svg+xml", ""}, {"a.wav", "audio/x-wav", ""},
		{"a", "image/webp", "type"}, {"a.mkv", "application/octet-stream", "type"}, {"a.tar.gz", "", "type"}, {"a", "application/pdf", "type"},
		{"a", "application/vnd.openxmlformats-officedocument.wordprocessingml.document", "type"}, {"a. ", "text/plain", ""},
	} {
		if got := skipReason(c.name, c.mime, 10<<20); got != c.want {
			t.Errorf("%q, %q: %q, want %q", c.name, c.mime, got, c.want)
		}
	}
}

// Whatever happens while a file is being compressed, its content stays, and
// nothing is left at the provider in the end.
func TestCompressMeanwhile(t *testing.T) {
	ctx := context.Background()
	b := text(2 << 20)
	for name, c := range map[string]struct {
		meanwhile func(f *compressFixture, id int64)
		want      []byte // nil: the file is gone
	}{
		"replaced": {func(f *compressFixture, id int64) {
			if _, err := f.st.ReplaceContent(ctx, f.me, id, store.FileContent{AccountID: *f.file(id).AccountID, RemoteID: f.fake.AddFile("", "x", []byte("new")), SizeBytes: 3}, time.Now(), f.isDeleting); err != nil {
				f.t.Error(err)
			}
		}, []byte("new")},
		"deleted":  {func(f *compressFixture, id int64) { must(f.t, f.Delete(ctx, id)) }, nil},
		"in bin":   {func(f *compressFixture, id int64) { must(f.t, f.Trash(ctx, id, f.me.UserID)) }, b},
		"stopped":  {func(f *compressFixture, id int64) { must(f.t, f.st.StopCompression(ctx, id)) }, b},
		"deleting": {func(f *compressFixture, id int64) { f.deleting.Store(id, true) }, b},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCompressFixture(t)
			file := f.upload("a.log", b)
			must(t, f.Compress(ctx, file.ID))
			f.fake.UploadHook = func() { f.fake.UploadHook = nil; c.meanwhile(f, file.ID) }
			f.run()
			f.deleting.Delete(file.ID)
			f.clean(100 * time.Hour)
			if c.want == nil {
				if len(f.fake.Tree()) != 0 {
					t.Errorf("left: %v", f.fake.Tree())
				}
				return
			}
			for _, name := range f.fake.Tree() {
				if strings.HasSuffix(name, ".zst") {
					t.Errorf("the compressed file is left")
				}
			}
			if s := f.state(file.ID); s == "compressed" {
				t.Error("compressed")
			}
			f.reads(name, file.ID, c.want)
		})
	}
}

// UniDisk is cut off at each step, as far as the database shows it.
func TestCompressCutOff(t *testing.T) {
	ctx := context.Background()
	b := text(2 << 20)
	for _, step := range []string{"reading", "storing", "reading back"} {
		t.Run(step, func(t *testing.T) {
			f := newCompressFixture(t)
			file := f.upload("a.log", b)
			must(t, f.Compress(ctx, file.ID))
			cut, cancel := context.WithCancel(ctx)
			reads := 0
			f.fake.ReadHook = func(_ string, r io.Reader) io.Reader {
				if reads++; step == "reading" || reads == 2 && step == "reading back" {
					cancel()
					return errReader{context.Canceled}
				}
				return r
			}
			f.fake.UploadHook = func() {
				if step == "storing" {
					cancel()
				}
			}
			err := f.compressQueued(cut)
			f.fake.ReadHook, f.fake.UploadHook = nil, nil
			if step != "storing" && !errors.Is(err, context.Canceled) {
				t.Errorf("ended with %v", err)
			}
			must(t, f.st.CheckObjects(ctx))
			f.reads("cut off", file.ID, b)
			f.run()
			f.clean(100 * time.Hour)
			f.reads("gone on", file.ID, b)
			if s := f.state(file.ID); s != "compressed" || len(f.fake.Tree()) != 1 {
				t.Errorf("%q, at the provider: %v", s, f.fake.Tree())
			}
		})
	}
}

type errReader struct{ err error }

func (r errReader) Read([]byte) (int, error) { return 0, r.err }

// A crash right after the upload leaves an object that only the database knows.
func TestCompressLeftOver(t *testing.T) {
	f := newCompressFixture(t)
	ctx := context.Background()
	file := f.upload("a.log", text(2<<20))
	id := f.fake.AddFile("", "a.log.zst", []byte("x"))
	u, err := f.st.AddPending(ctx, *file.AccountID, id, 1, "", time.Now().Add(pendingFor))
	must(t, err)
	must(t, f.st.CheckObjects(ctx))
	must(t, f.st.KeepAllObjects(ctx))
	f.clean(pendingFor - time.Hour)
	if len(f.fake.Deletes()) != 0 {
		t.Fatal("deleted while it could still be in use")
	}
	f.fake.DeleteHook = func(string) error { return &provider.StatusError{Code: 403} }
	f.clean(pendingFor + time.Hour) // the provider refuses; the next day tries again
	f.fake.DeleteHook = nil
	f.clean(pendingFor + time.Hour + cleanRetry)
	if d := f.fake.Deletes(); len(d) != 1 || d[0] != id {
		t.Errorf("deleted %v", d)
	}
	if _, err := f.st.AddPending(ctx, *file.AccountID, *file.RemoteID, 1, "", time.Now()); !errors.Is(err, store.ErrInUse) {
		t.Errorf("an object in use: %v", err)
	}
	if mine, err := f.st.ClaimUnused(ctx, u); err != nil || mine {
		t.Errorf("claimed twice: %v, %v", mine, err)
	}
}

// What comes back from the provider isn't what was sent: the original stays.
func TestCompressReadBackDiffers(t *testing.T) {
	f := newCompressFixture(t)
	ctx := context.Background()
	b := text(2 << 20)
	file := f.upload("a.log", b)
	f.fake.ReadHook = func(id string, r io.Reader) io.Reader {
		if id == *file.RemoteID {
			return r
		}
		all, _ := io.ReadAll(r)
		all = bytes.Clone(all)
		all[len(all)-20] ^= 1 // in the table, which reading it whole doesn't need
		return bytes.NewReader(all)
	}
	must(t, f.Compress(ctx, file.ID))
	for try := 1; try <= compressTries; try++ {
		f.run()
		want := "waiting"
		if try == compressTries {
			want = store.CompressFailed
		}
		if s := f.state(file.ID); s != want {
			t.Errorf("after try %d: %q, want %q", try, s, want)
		}
		_, err := f.st.DB().Exec(`UPDATE representations SET compress_after = 0`)
		must(t, err)
	}
	f.reads("after failures", file.ID, b)
	if d := f.fake.Deletes(); len(d) != compressTries || len(f.fake.Tree()) != 1 {
		t.Errorf("deleted %v, left %v", d, f.fake.Tree())
	}
	f.fake.ReadHook = nil
	must(t, f.Compress(ctx, file.ID)) // asking again starts over
	f.run()
	if s := f.state(file.ID); s != "compressed" {
		t.Errorf("tried again: %q", s)
	}
}

func TestCompressChangedOriginal(t *testing.T) {
	f := newCompressFixture(t)
	file := f.upload("a.log", text(2<<20))
	changed := text(2 << 20)
	changed[5] = 'X'
	f.fake.Edit(*file.RemoteID, changed)
	must(t, f.Compress(context.Background(), file.ID))
	f.run()
	if s := f.state(file.ID); s != "waiting" || len(f.fake.Uploads()) != 1 || len(f.fake.Deletes()) != 0 {
		t.Errorf("%q, uploads %v, deletes %v", s, f.fake.Uploads(), f.fake.Deletes())
	}
}

// A provider that's down doesn't cost every file its tries.
func TestCompressProviderDown(t *testing.T) {
	f := newCompressFixture(t)
	ctx := context.Background()
	var files []*store.File
	for i := range compressFailing + 4 {
		files = append(files, f.upload(fmt.Sprint(i, ".log"), text(1<<20)))
		must(t, f.Compress(ctx, files[i].ID))
	}
	reads := 0
	f.fake.ReadHook = func(string, io.Reader) io.Reader { reads++; return errReader{errors.New("down")} }
	f.run()
	if reads != compressFailing {
		t.Errorf("%d tries, want %d", reads, compressFailing)
	}
	c, err := f.st.AllCompression(ctx, time.Now())
	if err != nil || c.Queued != int64(len(files)) || c.Failing != c.Queued {
		t.Errorf("%+v, %v", c, err)
	}
}

func TestCompressEverything(t *testing.T) {
	f := newCompressFixture(t)
	ctx := context.Background()
	old, fresh, photo := f.upload("old.log", text(2<<20)), f.upload("new.log", text(2<<20)), f.upload("a.jpg", text(2<<20))
	_, err := f.st.DB().Exec(`UPDATE objects SET created_at = created_at - 7200 WHERE remote_id <> ?`, *fresh.RemoteID)
	must(t, err)
	f.run()
	if f.state(old.ID) != "" {
		t.Fatal("compressed although that's off")
	}
	on := true
	must(t, f.st.ChangeSettings(ctx, store.SettingsChange{CompressionAuto: &on}))
	f.run()
	if a, b, c := f.state(old.ID), f.state(fresh.ID), f.state(photo.ID); a != "compressed" || b != "" || c != "" {
		t.Errorf("old %q, new %q, photo %q", a, b, c)
	}
	c, err := f.st.AllCompression(ctx, time.Now())
	if err != nil || c.Files != 1 || c.OriginalBytes != 2<<20 || c.StoredBytes <= 0 || c.StoredBytes > 1<<20 || c.Queued != 0 {
		t.Errorf("%+v, %v", c, err)
	}
}

// Two files that UniDisk 1.0.0 recorded for one object.
func TestCompressSharedObject(t *testing.T) {
	f := newCompressFixture(t)
	ctx := context.Background()
	b := text(2 << 20)
	one := f.upload("one.log", b)
	two, err := f.st.CreateFile(ctx, &store.File{UserID: f.me.UserID, Name: "two.log", SizeBytes: int64(len(b)), AccountID: one.AccountID, RemoteID: one.RemoteID})
	must(t, err)
	must(t, f.Compress(ctx, one.ID))
	f.run()
	f.clean(100 * time.Hour)
	if len(f.fake.Deletes()) != 0 {
		t.Fatalf("deleted %v, which the other file needs", f.fake.Deletes())
	}
	f.reads("compressed", one.ID, b)
	f.reads("the other", two.ID, b)
	must(t, f.Compress(ctx, two.ID))
	f.run()
	f.clean(100 * time.Hour)
	if len(f.fake.Deletes()) != 1 {
		t.Errorf("deleted %v", f.fake.Deletes())
	}
	f.reads("compressed too", two.ID, b)
}

// Some S3 servers' checksums of objects uploaded in parts are wrong, which the S3
// library reports once everything was read.
func TestCompressWrongChecksumAtTheEnd(t *testing.T) {
	f := newCompressFixture(t)
	ctx := context.Background()
	b := text(2 << 20)
	file, unknown := f.upload("a.log", b), f.upload("b.log", b)
	_, err := f.st.DB().Exec(`UPDATE representations SET original_sha256 = '' WHERE file_id = ?`, unknown.ID)
	must(t, err)
	f.fake.ReadHook = func(_ string, r io.Reader) io.Reader {
		return io.MultiReader(r, errReader{errors.New("checksum did not match")})
	}
	must(t, f.Compress(ctx, file.ID))
	must(t, f.Compress(ctx, unknown.ID))
	f.run()
	if s := f.state(file.ID); s != "compressed" {
		t.Errorf("%q", s)
	}
	f.reads("compressed", file.ID, b)
	if s := f.state(unknown.ID); s != "waiting" { // it may really be damaged
		t.Errorf("without a checksum of our own: %q", s)
	}
}

// again has everything that waits be due.
func (f *compressFixture) again() {
	f.t.Helper()
	_, err := f.st.DB().Exec(`UPDATE representations SET compress_after = 0`)
	must(f.t, err)
}

// A file that doesn't fit on the disk is found out early, given up after some
// tries, and doesn't keep the others waiting.
func TestCompressTooLargeForDisk(t *testing.T) {
	f := newCompressFixture(t)
	ctx := context.Background()
	var b []byte // that gets half as large
	for range 40 {
		b = append(append(b, noise(1<<19)...), text(1<<19)...)
	}
	large, small := f.upload("dump.sql", b), f.upload("a.log", text(2<<20))
	must(t, f.Compress(ctx, large.ID))
	must(t, f.Compress(ctx, small.ID))

	// No space at all: nothing is even read, and nobody loses a try.
	free, reads := int64(keepFree), 0
	f.compressFree = func(string) (int64, bool) { return free, true }
	f.fake.ReadHook = func(_ string, r io.Reader) io.Reader { reads++; return r }
	for range compressTries + 1 {
		if err := f.compressQueued(ctx); !errors.Is(err, errNoSpace) {
			t.Fatalf("ended with %v", err)
		}
	}
	if reads != 0 || f.state(large.ID) != "queued" || !f.CompressionBlocked() {
		t.Errorf("%d reads, %q, blocked: %v", reads, f.state(large.ID), f.CompressionBlocked())
	}

	free = keepFree + spaceEvery + 1<<20 // for the small one
	var read int64
	f.fake.ReadHook = func(id string, r io.Reader) io.Reader {
		if id == *large.RemoteID {
			return &countInto{r, &read}
		}
		return r
	}
	for try := 1; try <= compressTries; try++ {
		f.run()
		want := "waiting"
		if try == compressTries {
			want = store.SkippedSpace
		}
		if s := f.state(large.ID); s != want {
			t.Errorf("after try %d: %q, want %q", try, s, want)
		}
		if s := f.state(small.ID); s != "compressed" {
			t.Errorf("the other after try %d: %q", try, s)
		}
		f.again()
	}
	if read > compressTries*(estimateFrom+1<<20) {
		t.Errorf("read %d bytes to find out", read)
	}
	free = 1 << 40
	must(t, f.Compress(ctx, large.ID)) // asking again
	f.run()
	if s := f.state(large.ID); s != "compressed" {
		t.Errorf("with space: %q", s)
	}
}

type countInto struct {
	io.Reader
	n *int64
}

func (r *countInto) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	*r.n += int64(n)
	return n, err
}

// On a full account, files wait as long as originals are about to go, and only
// then does it cost them a try.
func TestCompressAccountFull(t *testing.T) {
	f := newCompressFixture(t)
	ctx := context.Background()
	first, second := f.upload("1.log", text(2<<20)), f.upload("2.log", text(2<<20))
	full := func(yes bool) {
		used := int64(0)
		if yes {
			used = 1 << 30
		}
		must(t, f.st.UpdateAccountUsage(ctx, *first.AccountID, 1<<30, used))
	}
	must(t, f.Compress(ctx, first.ID))
	full(false)
	f.run()
	must(t, f.Compress(ctx, second.ID))
	uploads := len(f.fake.Uploads())
	for range compressTries + 2 { // the original of the first is still there
		full(true)
		f.run()
		f.again()
	}
	if s := f.state(second.ID); s != "queued" || len(f.fake.Uploads()) != uploads {
		t.Errorf("%q, %d uploads", s, len(f.fake.Uploads())-uploads)
	}
	f.clean(originalFor + time.Hour)
	for range compressTries {
		full(true)
		f.run()
		f.again()
	}
	if s := f.state(second.ID); s != store.SkippedSpace {
		t.Errorf("nothing to wait for: %q", s)
	}
	full(false)
	must(t, f.Compress(ctx, second.ID))
	f.run()
	if s := f.state(second.ID); s != "compressed" {
		t.Errorf("with room: %q", s)
	}
}

// Content that's known to be wrong isn't taken for the file's.
func TestCompressProblem(t *testing.T) {
	f := newCompressFixture(t)
	ctx := context.Background()
	before, after, during := f.upload("a.log", text(2<<20)), f.upload("b.log", text(2<<20)), f.upload("c.log", text(2<<20))
	flag := func(file *store.File) {
		_, err := f.st.DB().Exec(`UPDATE objects SET status = 'changed' WHERE remote_id = ?`, *file.RemoteID)
		must(t, err)
	}
	_, err := f.st.DB().Exec(`UPDATE representations SET original_sha256 = ''`) // as before 1.7.0
	must(t, err)
	flag(before)
	for _, file := range []*store.File{before, after, during} {
		must(t, f.Compress(ctx, file.ID))
	}
	if s := f.state(before.ID); s != store.SkippedProblem {
		t.Errorf("flagged before: %q", s)
	}
	flag(after)
	f.fake.UploadHook = func() { flag(during) }
	f.run()
	f.fake.UploadHook = nil
	if s := f.state(after.ID); s != store.SkippedProblem {
		t.Errorf("flagged while it was queued: %q", s)
	}
	if s := f.state(during.ID); s != "waiting" {
		t.Errorf("flagged while it was compressed: %q", s)
	}
	f.again()
	f.run()
	if s := f.state(during.ID); s != store.SkippedProblem {
		t.Errorf("tried again: %q", s)
	}
	for _, id := range f.fake.Deletes() {
		if id == *during.RemoteID {
			t.Error("the original was deleted")
		}
	}
}

// Objects that can't be deleted don't keep the rest from being cleaned up.
func TestCleanObjectsStuck(t *testing.T) {
	f := newCompressFixture(t)
	ctx := context.Background()
	account := *f.upload("a.log", text(10)).AccountID
	stuck := map[string]bool{}
	for i := range deleteMaxFailures + 3 {
		id := f.fake.AddFile("", fmt.Sprint(i, ".zst"), []byte("x"))
		stuck[id] = i < deleteMaxFailures
		_, err := f.st.AddPending(ctx, account, id, 1, "", time.Now())
		must(t, err)
	}
	f.fake.DeleteHook = func(id string) error {
		if stuck[id] {
			return &provider.StatusError{Code: 403}
		}
		return nil
	}
	f.clean(time.Minute)
	f.clean(time.Hour)
	if left := len(f.fake.Tree()); left != 1+deleteMaxFailures {
		t.Errorf("%d objects left, want the %d stuck ones and the file", left, deleteMaxFailures)
	}
}

// Stop also counts for content that has become an older version since.
func TestCompressStopOldVersion(t *testing.T) {
	f := newCompressFixture(t)
	ctx := context.Background()
	b := text(2 << 20)
	file := f.upload("a.log", b)
	must(t, f.Compress(ctx, file.ID))
	_, err := f.st.ReplaceContent(ctx, f.me, file.ID, store.FileContent{AccountID: *file.AccountID, RemoteID: f.fake.AddFile("", "x", []byte("new")), SizeBytes: 3}, time.Now(), f.isDeleting)
	must(t, err)
	must(t, f.st.StopCompression(ctx, file.ID))
	var queued int
	must(t, f.st.DB().QueryRow(`SELECT COUNT(*) FROM representations WHERE compress = 'queued'`).Scan(&queued))
	if queued != 0 {
		t.Errorf("%d still queued", queued)
	}
}
