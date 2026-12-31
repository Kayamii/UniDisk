package pool

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"strings"
	"sync/atomic"
	"time"

	"github.com/unidisk/unidisk/internal/provider"
	"github.com/unidisk/unidisk/internal/store"
)

// Folders as ZIP archives, made while they're sent: nothing is kept on the disk,
// and only small files are held in memory, a few at a time.

const (
	// Files up to zipSmall are fetched ahead, zipAhead at a time: with many small
	// files, nearly all of the time is waiting for providers to answer.
	zipSmall = 1 << 20
	zipAhead = 8
)

// askAgain is how often WriteZip asks whether it may go on.
var askAgain = time.Minute

// WriteZip sends the items of a folder as a ZIP archive, with all of them in one
// folder. Files aren't compressed, as most kinds are already.
//
// The answer is on its way by the time a file turns out not to be there. So
// what's missing is listed in the archive: in SKIPPED.txt what can't be
// downloaded at all, in ERRORS.txt what failed. An error is only returned if
// the archive can't be finished; it's broken then, and must not look complete.
//
// mayGoOn, if not nil, is asked now and then as this can take hours: an error
// ends it.
func (s *Service) WriteZip(ctx context.Context, w io.Writer, folder string, items []*store.TreeItem, mayGoOn func() error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel() // what's fetched ahead
	z := &zipper{pool: s, ctx: ctx, w: zip.NewWriter(w), items: items, ahead: make([]chan small, len(items))}
	top := store.PlainName(folder, true)
	if _, err := z.w.Create(top + "/"); err != nil {
		return err
	}
	// The path in the archive of the folder at each depth, and the names it has.
	type dir struct {
		path  string
		names store.Names
	}
	at := []*dir{{top + "/", store.Names{}}}
	place := func(depth int, name string, isDir bool) string {
		d := at[depth-1]
		return d.path + d.names.Take(name, isDir)
	}
	var skipped, failed []string
	asked := time.Now()
	for i, item := range items {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if mayGoOn != nil && time.Since(asked) > askAgain {
			if err := mayGoOn(); err != nil {
				return err
			}
			asked = time.Now()
		}
		at = at[:item.Depth]
		path := place(item.Depth, item.Name, item.IsDir)
		if item.IsDir {
			at = append(at, &dir{path + "/", store.Names{}})
			if _, err := z.w.CreateHeader(&zip.FileHeader{Name: path + "/", Modified: item.UpdatedAt}); err != nil {
				return err
			}
			continue
		}
		read, err := z.add(i, path)
		switch {
		case err != nil:
			return err
		case errors.Is(read, ErrNotDownloadable):
			skipped = append(skipped, path)
		case read != nil:
			log.Printf("zip of %q: %q: %v", folder, item.Name, read)
			failed = append(failed, path)
		}
	}
	for _, list := range []struct {
		name, what string
		paths      []string
	}{
		{"SKIPPED.txt", "These items have no content that can be downloaded, like documents that only exist in Google Drive:", skipped},
		{"ERRORS.txt", "These files are missing or incomplete here, as their storage provider returned an error. Try them again one by one:", failed},
	} {
		if len(list.paths) == 0 {
			continue
		}
		f, err := z.w.Create(place(1, list.name, false))
		if err == nil {
			_, err = fmt.Fprintf(f, "%s\r\n\r\n%s\r\n", list.what, strings.Join(list.paths, "\r\n"))
		}
		if err != nil {
			return err
		}
	}
	return z.w.Close()
}

type zipper struct {
	pool  *Service
	ctx   context.Context
	w     *zip.Writer
	items []*store.TreeItem
	ahead []chan small // for each item; nil if it isn't fetched ahead
	next  int          // the first item not looked at for that

	failing atomic.Int32 // how many files in a row couldn't be read
}

// small is a file fetched as a whole.
type small struct {
	content []byte
	read    error // why it's not there
	err     error // errGrown, or that nobody waits for it any more
}

var errGrown = errors.New("not small any more")

// capWriter takes a limited number of bytes: a file may have changed since the
// last scan.
type capWriter struct {
	b    *bytes.Buffer
	room int
}

func (c *capWriter) Write(p []byte) (int, error) {
	if c.room -= len(p); c.room < 0 {
		return 0, errGrown
	}
	return c.b.Write(p)
}

// fetchAhead starts fetching the small files among the next few.
func (z *zipper) fetchAhead(from int) {
	for z.next = max(z.next, from); z.next < len(z.items) && z.next < from+zipAhead; z.next++ {
		item := z.items[z.next]
		if item.IsDir || item.SizeBytes > zipSmall {
			continue
		}
		got := make(chan small, 1)
		z.ahead[z.next] = got
		go func() {
			var b bytes.Buffer
			read, err := z.copyFile(&capWriter{&b, 2 * zipSmall}, &item.File)
			got <- small{b.Bytes(), read, err}
		}()
	}
}

// add writes a file into the archive. read says why it's not, or not all, there;
// err that the archive can't go on.
func (z *zipper) add(i int, path string) (read, err error) {
	z.fetchAhead(i)
	item := z.items[i]
	h := &zip.FileHeader{Name: path, Method: zip.Store, Modified: item.UpdatedAt}
	if item.ProviderModifiedAt != nil {
		h.Modified = *item.ProviderModifiedAt
	}
	if z.ahead[i] != nil {
		got := <-z.ahead[i]
		z.ahead[i] = nil
		switch {
		case z.ctx.Err() != nil:
			return nil, z.ctx.Err()
		case got.read != nil:
			return got.read, nil
		case got.err == nil:
			f, err := z.w.CreateHeader(h)
			if err == nil {
				_, err = f.Write(got.content)
			}
			return nil, err
		}
		// It has grown: as a large one.
	}
	// The entry is only made once there's something to write.
	f := &lateWriter{create: func() (io.Writer, error) { return z.w.CreateHeader(h) }}
	if read, err = z.copyFile(f, &item.File); read == nil && err == nil && f.w == nil {
		_, err = f.create() // it's empty by now
	}
	return read, err
}

type lateWriter struct {
	create func() (io.Writer, error)
	w      io.Writer
}

func (l *lateWriter) Write(p []byte) (_ int, err error) {
	if l.w == nil {
		if l.w, err = l.create(); err != nil {
			return 0, err
		}
	}
	return l.w.Write(p)
}

const (
	// fileTries is how often reading a file is tried.
	fileTries = 3
	// After so many files in a row that couldn't be read, each one is tried only
	// once: their storage isn't coming back, and waiting would take hours.
	zipFailing = 24
)

// zipBackoff is how long to wait before trying again.
var zipBackoff = provider.ChunkBackoff

// copyFile writes a file's content to w. If the provider fails on the way, it
// goes on from there. read is why the content isn't all there; err is w's, or
// that ctx ended.
func (z *zipper) copyFile(w io.Writer, f *store.File) (read, err error) {
	ctx := z.ctx
	c, read := z.pool.FileContent(ctx, f)
	if read != nil {
		return read, nil // it can't be downloaded at all
	}
	defer func() {
		if read == nil {
			z.failing.Store(0)
		} else {
			z.failing.Add(1)
		}
	}()
	out := &errWriter{w: w}
	var done int64
	for try := 1; try <= fileTries; try++ {
		if try > 1 {
			if z.failing.Load() >= zipFailing {
				break
			}
			select {
			case <-time.After(zipBackoff(try - 1)):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			// The same content may be in another object by now, compressed.
			if now, err := z.pool.FileContent(ctx, f); err == nil && now.ETag == c.ETag {
				c = now
			}
		}
		var body io.ReadCloser
		switch {
		case done == 0:
			body, read = c.Open(ctx)
		case done == c.Size:
			return nil, nil // it only failed to end
		case done > c.Size:
			return read, nil // it has grown since the last scan, by who knows how much
		default:
			body, read = c.OpenRange(ctx, done, c.Size-done)
		}
		if read == nil {
			var n int64
			n, read = io.Copy(out, body)
			_ = body.Close()
			done += n
			if read == nil && done < c.Size && !f.Discovered() {
				read = io.ErrUnexpectedEOF
			}
		}
		if ctx.Err() != nil || out.err != nil {
			return nil, errors.Join(ctx.Err(), out.err)
		}
		if read == nil {
			return nil, nil
		}
		if errors.Is(read, provider.ErrContentChanged) || errors.Is(read, provider.ErrReauthRequired) {
			break // trying again won't help
		}
	}
	return read, nil
}

// errWriter remembers that it's the writer that failed.
type errWriter struct {
	w   io.Writer
	err error
}

func (e *errWriter) Write(p []byte) (int, error) {
	n, err := e.w.Write(p)
	if err != nil {
		e.err = err
	}
	return n, err
}
