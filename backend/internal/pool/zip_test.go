package pool

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/unidisk/unidisk/internal/store"
)

// zipNow makes zipping try again without waiting.
func zipNow(t *testing.T) {
	old := zipBackoff
	zipBackoff = func(int) time.Duration { return 0 }
	t.Cleanup(func() { zipBackoff = old })
}

func TestWriteZip(t *testing.T) {
	zipNow(t)
	svc, st, fake, _, c := trashFixture(t, 0)
	ctx := context.Background()
	accounts, err := st.ListAccounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	add := func(parent *int64, name string, content []byte) (id int64, remote string) {
		t.Helper()
		f := &store.File{UserID: c.UserID, ParentID: parent, Name: name, IsDir: content == nil}
		if content != nil {
			remote = fake.AddFile("", name, content)
			f.AccountID, f.RemoteID, f.SizeBytes = &accounts[0].ID, &remote, int64(len(content))
		}
		f, err := st.CreateFile(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		return f.ID, remote
	}
	big := bytes.Repeat([]byte("0123456789abcdef"), zipSmall/8) // twice zipSmall
	top, _ := add(nil, "a: folder", nil)
	sub, _ := add(&top, "sub", nil)
	want := map[string]string{"a_ folder/": "", "a_ folder/sub/": "", "a_ folder/empty folder/": ""}
	add(&top, "empty folder", nil)
	for name, path := range map[string]string{
		"../../etc/passwd": ".._.._etc_passwd", `C:\x`: "C__x", "..": "_", "empty": "empty",
		"résumé 📄.txt": "résumé 📄.txt", "new\nline": "new_line", "SKIPPED.txt": "SKIPPED.txt",
		"Acme Inc.": "Acme Inc_", "spaces  ": "spaces_", "aux.txt": "_aux.txt", "Com1": "_Com1", "auxiliary.txt": "auxiliary.txt",
	} {
		content := []byte("content of " + name)
		if name == "empty" {
			content = []byte{}
		}
		add(&sub, name, content)
		want["a_ folder/sub/"+path] = string(content)
	}
	add(&top, "ERRORS.txt", []byte("mine"))
	want["a_ folder/ERRORS.txt"] = "mine"
	add(&top, "big", big)
	want["a_ folder/big"] = string(big)
	add(&top, "x?", []byte("1"))
	add(&top, "x*", []byte("2"))
	add(&top, "X_", []byte("3")) // the same file for Windows
	_, cut := add(&top, "cut", big)
	want["a_ folder/cut"] = string(big)
	_, gone := add(&top, "gone", []byte("gone"))
	_, half := add(&top, "half", big)
	fake.Remove(gone)
	// Found by a scan, and changed since.
	grown := func(name string, was, is int) (remote string) {
		id, remote := add(&top, name, make([]byte, was))
		fake.Edit(remote, bytes.Repeat([]byte("g"), is))
		if _, err := st.DB().Exec(`UPDATE files SET origin = 'discovered' WHERE id = ?`, id); err != nil {
			t.Fatal(err)
		}
		return remote
	}
	grown("grown", 10, 3*zipSmall) // more than is held in memory
	want["a_ folder/grown"] = strings.Repeat("g", 3*zipSmall)
	grownCut := grown("grown and cut", 10, 3*zipSmall)
	doc, _ := add(&top, "doc", []byte{})
	if _, err := st.DB().Exec(`UPDATE files SET downloadable = 0 WHERE id = ?`, doc); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	cuts := 0
	fake.ReadHook = func(id string, body io.Reader) io.Reader {
		mu.Lock()
		defer mu.Unlock()
		switch id {
		case cut: // breaks off twice, a bit further each time
			if cuts++; cuts < 3 {
				return io.MultiReader(io.LimitReader(body, 100_000), iotest.ErrReader(errors.New("broke off")))
			}
		case grownCut:
			return io.MultiReader(io.LimitReader(body, 2*zipSmall+5), iotest.ErrReader(errors.New("broke off")))
		case half:
			return io.MultiReader(io.LimitReader(body, 10), iotest.ErrReader(errors.New("broke off")))
		}
		return body
	}

	items, err := st.Tree(ctx, top, 100)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := svc.WriteZip(ctx, &out, "a: folder", items, nil); err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		if err != nil {
			t.Fatalf("%s: %v", f.Name, err)
		}
		if _, twice := got[f.Name]; twice {
			t.Errorf("%q is there twice", f.Name)
		}
		got[f.Name] = string(b)
	}
	// Three with the same name: each is there once.
	same := []string{got["a_ folder/X_"] + got["a_ folder/x_"], got["a_ folder/x_ (2)"] + got["a_ folder/X_ (2)"], got["a_ folder/x_ (3)"] + got["a_ folder/X_ (3)"]}
	slices.Sort(same)
	if !slices.Equal(same, []string{"1", "2", "3"}) {
		t.Errorf("same names: %q", same)
	}
	if s := got["a_ folder/SKIPPED.txt"]; !strings.Contains(s, "a_ folder/doc\r\n") {
		t.Errorf("skipped: %q", s)
	}
	if s := got["a_ folder/ERRORS (2).txt"]; !strings.Contains(s, "a_ folder/gone\r\n") || !strings.Contains(s, "a_ folder/half\r\n") || !strings.Contains(s, "a_ folder/grown and cut\r\n") || strings.Contains(s, "/cut") {
		t.Errorf("errors: %q", s)
	}
	for path, content := range want {
		if have, ok := got[path]; !ok || have != content {
			t.Errorf("%q: there %v, %d bytes, want %d", path, ok, len(have), len(content))
		}
	}
	if n := len(want) + 3 + 2 + 2; len(got) != n { // the same names, the lists, and the broken two
		t.Errorf("%d entries, want %d: %q", len(got), n, slices.Sorted(maps.Keys(got)))
	}

	// A client that leaves ends it.
	left := errors.New("left")
	if err := svc.WriteZip(ctx, writerFunc(func([]byte) (int, error) { return 0, left }), "x", items, nil); !errors.Is(err, left) {
		t.Errorf("a broken connection: %v", err)
	}
	gonectx, cancel := context.WithCancel(ctx)
	cancel()
	if err := svc.WriteZip(gonectx, io.Discard, "x", items, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}

	oldAsk := askAgain
	askAgain = 0
	t.Cleanup(func() { askAgain = oldAsk })
	if err := svc.WriteZip(ctx, io.Discard, "x", items, func() error { return left }); !errors.Is(err, left) {
		t.Errorf("no longer allowed: %v", err)
	}

	// Too many items, at any depth. What's in the bin doesn't count.
	if _, err := st.Tree(ctx, top, len(items)); err != nil {
		t.Errorf("exactly as many: %v", err)
	}
	if _, err := st.Tree(ctx, top, len(items)-1); !errors.Is(err, store.ErrTooManyItems) {
		t.Errorf("one too many: %v", err)
	}
	if err := svc.Trash(ctx, sub, c.UserID); err != nil {
		t.Fatal(err)
	}
	if rest, err := st.Tree(ctx, top, 100); err != nil || len(rest) != len(items)-13 {
		t.Errorf("without what's in the bin: %d of %d (%v)", len(rest), len(items), err)
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// The files arrive in order, however long each takes.
func TestZipOrder(t *testing.T) {
	svc, st, fake, _, c := trashFixture(t, 0)
	ctx := context.Background()
	accounts, _ := st.ListAccounts(ctx)
	top, err := st.CreateFile(ctx, &store.File{UserID: c.UserID, Name: "f", IsDir: true})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 50 {
		name := fmt.Sprintf("%02d", i)
		remote := fake.AddFile("", name, []byte(name))
		if _, err := st.CreateFile(ctx, &store.File{UserID: c.UserID, ParentID: &top.ID, Name: name, SizeBytes: 2, AccountID: &accounts[0].ID, RemoteID: &remote}); err != nil {
			t.Fatal(err)
		}
	}
	items, err := st.Tree(ctx, top.ID, 50)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := svc.WriteZip(ctx, &out, "f", items, nil); err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()))
	if err != nil {
		t.Fatal(err)
	}
	for i, f := range z.File[1:] {
		r, _ := f.Open()
		b, err := io.ReadAll(r)
		if want := fmt.Sprintf("%02d", i); err != nil || f.Name != "f/"+want || string(b) != want {
			t.Errorf("entry %d is %s with %q (%v)", i, f.Name, b, err)
		}
	}
}

// A storage that's down isn't waited for with every file.
func TestZipGivesUpWaiting(t *testing.T) {
	svc, st, _, _, c := trashFixture(t, 0)
	ctx := context.Background()
	accounts, _ := st.ListAccounts(ctx)
	top, err := st.CreateFile(ctx, &store.File{UserID: c.UserID, Name: "f", IsDir: true})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 200 {
		remote := fmt.Sprintf("missing-%d", i)
		if _, err := st.CreateFile(ctx, &store.File{UserID: c.UserID, ParentID: &top.ID, Name: remote, SizeBytes: 2, AccountID: &accounts[0].ID, RemoteID: &remote}); err != nil {
			t.Fatal(err)
		}
	}
	old, waits := zipBackoff, atomic.Int32{}
	zipBackoff = func(int) time.Duration { waits.Add(1); return time.Millisecond }
	t.Cleanup(func() { zipBackoff = old })
	items, err := st.Tree(ctx, top.ID, 200)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.WriteZip(ctx, io.Discard, "f", items, nil); err != nil {
		t.Fatal(err)
	}
	if n := waits.Load(); n < fileTries || n > 3*zipFailing {
		t.Errorf("waited %d times for 200 files", n)
	}
}

func TestTreeOfALoop(t *testing.T) {
	_, st, _, _, c := trashFixture(t, 0)
	ctx := context.Background()
	folder := func(parent *int64, name string) int64 {
		t.Helper()
		f, err := st.CreateFile(ctx, &store.File{UserID: c.UserID, ParentID: parent, Name: name, IsDir: true})
		if err != nil {
			t.Fatal(err)
		}
		return f.ID
	}
	a := folder(nil, "a")
	b := folder(&a, "b")
	if _, err := st.DB().Exec(`UPDATE files SET parent_id = ? WHERE id = ?`, b, a); err != nil {
		t.Fatal(err)
	}
	if items, err := st.Tree(ctx, a, 1000); err != nil || len(items) != 1 {
		t.Errorf("%d items (%v), want b only", len(items), err)
	}
	deep := folder(nil, "deep")
	for at, i := deep, 0; i < 201; i++ {
		at = folder(&at, "x")
	}
	if _, err := st.Tree(ctx, deep, 1000); !errors.Is(err, store.ErrTooDeep) {
		t.Errorf("very deep: %v", err)
	}
}

func TestNames(t *testing.T) {
	names := store.Names{}
	start := time.Now()
	for i := range 50_000 {
		want := "a.txt"
		if i > 0 {
			want = fmt.Sprintf("a (%d).txt", i+1)
		}
		if got := names.Take("a.txt", false); got != want {
			t.Fatalf("number %d is %q, want %q", i, got, want)
		}
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %v", d)
	}
	names = store.Names{}
	names.Take("a (2)", true)
	if a, b := names.Take("a", true), names.Take("A", true); a != "a" || b != "A (3)" {
		t.Errorf("%q and %q", a, b)
	}
	if long := names.Take(strings.Repeat("ü", 300)+".jpeg", false); len(long) > 255 || !strings.HasSuffix(long, "ü.jpeg") {
		t.Errorf("%d bytes: %q", len(long), long)
	}
}

// A file is compressed, and its original deleted, while it's being downloaded in
// an archive, and the connection breaks off.
func TestZipCompressedMeanwhile(t *testing.T) {
	f := newCompressFixture(t)
	ctx := context.Background()
	old := zipBackoff
	zipBackoff = func(int) time.Duration { return 0 }
	t.Cleanup(func() { zipBackoff = old })
	b := text(3 << 20)
	top, err := f.st.CreateFile(ctx, &store.File{UserID: f.me.UserID, Name: "f", IsDir: true})
	must(t, err)
	file, err := f.Upload(ctx, f.me.UserID, &top.ID, "a.log", int64(len(b)), "text/plain", bytes.NewReader(b))
	must(t, err)
	items, err := f.st.Tree(ctx, top.ID, 10)
	must(t, err)
	original, hooked := *file.RemoteID, false
	f.fake.ReadHook = func(id string, body io.Reader) io.Reader {
		if id != original {
			return body
		}
		if hooked {
			return body // for the compression
		}
		hooked = true
		return io.MultiReader(io.LimitReader(body, 2_500_000), readerFunc(func([]byte) (int, error) {
			must(t, f.Compress(ctx, file.ID))
			f.run()
			f.clean(100 * time.Hour)
			return 0, errors.New("broke off")
		}))
	}
	var out bytes.Buffer
	must(t, f.WriteZip(ctx, &out, "x", items, nil))
	z, err := zip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()))
	must(t, err)
	r, err := z.File[len(z.File)-1].Open()
	must(t, err)
	got, err := io.ReadAll(r)
	if err != nil || !bytes.Equal(got, b) || f.state(file.ID) != "compressed" {
		t.Errorf("%s: %d bytes, %v, %q", z.File[len(z.File)-1].Name, len(got), err, f.state(file.ID))
	}
}

type readerFunc func([]byte) (int, error)

func (r readerFunc) Read(p []byte) (int, error) { return r(p) }
