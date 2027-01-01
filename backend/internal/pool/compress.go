package pool

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path"
	"runtime/debug"
	"strings"
	"time"

	"github.com/unidisk/unidisk/internal/provider"
	"github.com/unidisk/unidisk/internal/store"
	"github.com/unidisk/unidisk/internal/zst"
)

// Compressing what's stored (v1.10.0, UD-080). For each file: compress it into a
// temporary file, store that as a new object, read it back from the provider and
// compare it, and only then use it in place of the original, which is deleted
// at the provider an hour later. Wherever that's cut off, the file has the one or
// the other, complete; see store/compression.go for what's left over.

const (
	compressMin   = 1 << 20 // smaller files aren't worth it
	compressTries = 3       // per file
	// compressRetry is how long a file, or an account that fails, waits.
	compressRetry = time.Hour
	// compressFailing is how many files in a row may fail on an account before
	// the rest of its files wait.
	compressFailing = 3
	// compressSettle is how old content must be to be compressed unasked.
	compressSettle = time.Hour
	// pendingFor is how long a new object may take to be used: it's read back
	// meanwhile. originalFor is how long downloads that began with the original can go on.
	pendingFor  = 48 * time.Hour
	originalFor = time.Hour
	// How much is written between two looks at the free space, and how much stays
	// free besides what's needed. estimateFrom is how much is read before the
	// rest is expected to get as small.
	spaceEvery   = 64 << 20
	estimateFrom = 16 << 20
	// cleanRetry is how long an object that can't be deleted waits, so that
	// others get their turn.
	cleanRetry = 24 * time.Hour
)

var (
	errNoGain  = errors.New("it hardly gets smaller")
	errNotUsed = errors.New("the file was changed or deleted meanwhile, or nobody wants it compressed any more")
	errNoSpace = errors.New("not enough free space in the data directory to compress a file")
	// These two are about one file, and others may fit.
	errTooLarge    = errors.New("not enough free space in the data directory to compress this file")
	errAccountFull = errors.New("not enough free space on its account for the compressed file")
)

// CompressIn sets the directory for temporary files, which is UniDisk's alone.
func (s *Service) CompressIn(dir string) { s.compressDir = dir }

func (s *Service) removeCompressTemp() {
	if s.compressDir != "" {
		if err := os.RemoveAll(s.compressDir); err != nil {
			log.Printf("compress: %v", err)
		}
	}
}

// worthwhile reports whether content that takes up stored bytes when it's
// compressed saves at least a tenth.
func worthwhile(size, stored int64) bool { return stored <= size-size/10 }

// Kinds of files that are compressed already, by type and by the end of the name:
// not every upload says its type.
var (
	compressedTypes = []string{"zip", "gzip", "x-7z", "rar", "bzip", "x-xz", "zstd", "x-lz", "officedocument", "opendocument", "pdf", "java-archive", "android.package", "woff"}
	compressedExts  = " .7z .aac .apk .avif .br .bz2 .cab .deb .dmg .docx .epub .flac .gif .gz .heic .heif .jar .jpeg .jpg .jxl .lz4 .lzma .m4a .m4v .mkv .mov .mp3 .mp4 .mpeg .mpg .odp .ods .odt .oga .ogg .ogv .opus .pdf .png .pptx .rar .rpm .tbz2 .tgz .txz .webm .webp .wma .wmv .woff .woff2 .xlsx .xz .zip .zst "
)

// skipReason says why a file needn't be compressed, or "".
func skipReason(name, mimeType string, size int64) string {
	mimeType = strings.ToLower(mimeType)
	kind, sub, _ := strings.Cut(mimeType, "/")
	if ext := strings.ToLower(path.Ext(name)); ext != "" && !strings.Contains(ext, " ") && strings.Contains(compressedExts, " "+ext+" ") {
		return store.SkippedType
	}
	raw := false // pictures and sound that aren't
	for _, t := range []string{"bmp", "tiff", "svg", "wav", "aiff", "photoshop"} {
		raw = raw || strings.Contains(sub, t)
	}
	if !raw && (kind == "image" || kind == "video" || kind == "audio") {
		return store.SkippedType
	}
	for _, t := range compressedTypes {
		if strings.Contains(sub, t) {
			return store.SkippedType
		}
	}
	if size < compressMin {
		return store.SkippedSmall
	}
	return ""
}

// Compress asks for a file, or all files in a folder, to be compressed, and
// starts with it right away.
func (s *Service) Compress(ctx context.Context, nodeID int64) error {
	if err := s.store.QueueCompression(ctx, nodeID, skipReason); err != nil {
		return err
	}
	return s.CompressNow(ctx)
}

// CompressNow has the job look for files right away.
func (s *Service) CompressNow(ctx context.Context) error {
	if s.jobs == nil {
		return nil // nothing runs in the background, as in most tests
	}
	return s.jobs.Enqueue(ctx, jobCompress, "{}")
}

// CompressionBlocked reports whether files wait because there's no space for
// the temporary file.
func (s *Service) CompressionBlocked() bool { return s.compressNoSpace.Load() }

// compressing is one run of the job.
type compressing struct {
	*Service
	failures map[int64]int // per account, in a row

	// For compressing everything: where the search is, and what it found.
	after int64
	ended bool
	found []*store.ToCompress
}

// compressQueued compresses one file after the other until none is due.
func (s *Service) compressQueued(ctx context.Context) error {
	s.compressNoSpace.Store(false)
	run := &compressing{Service: s, failures: map[int64]int{}}
	for {
		c, err := s.store.NextToCompress(ctx, time.Now())
		if err != nil {
			return err
		}
		if c == nil {
			if more, err := run.pickOne(ctx); !more || err != nil {
				return err
			}
			continue
		}
		if err := run.file(ctx, c); err != nil {
			return err
		}
	}
}

// pickOne queues one more file if everything is to be compressed. It returns
// false if there's none. The setting is read each time, so turning it off ends
// this with the current file.
func (r *compressing) pickOne(ctx context.Context) (bool, error) {
	settings, err := r.store.GetSettings(ctx)
	if err != nil || !settings.CompressionAuto {
		return false, err
	}
	for {
		for len(r.found) > 0 {
			c := r.found[0]
			r.found = r.found[1:]
			if r.failures[c.AccountID] < compressFailing && skipReason(c.Name, c.MimeType, c.Size) == "" {
				return true, r.store.SetCompress(ctx, c, "", store.CompressQueued, 0, time.Unix(0, 0))
			}
		}
		if r.ended {
			return false, ctx.Err()
		}
		if r.found, r.after, err = r.store.AutoCandidates(ctx, r.after, compressMin, time.Now().Add(-compressSettle)); err != nil {
			return false, err
		}
		r.ended = r.after == 0
	}
}

// file compresses one file and records how that went. An error ends the run.
func (r *compressing) file(ctx context.Context, c *store.ToCompress) error {
	if c.Tries > compressTries { // each one ended UniDisk
		log.Printf("compress: file %d: given up", c.FileID)
		return r.store.SetCompress(ctx, c, store.CompressQueued, store.CompressFailed, c.Tries, time.Unix(0, 0))
	}
	if c.Problem {
		return r.store.SetCompress(ctx, c, store.CompressQueued, store.SkippedProblem, 0, time.Unix(0, 0))
	}
	err := r.compress(ctx, c)
	bg := context.WithoutCancel(ctx)
	state, tries, after := store.CompressQueued, c.Tries, time.Now().Add(compressRetry)
	switch {
	case err == nil:
		r.failures[c.AccountID] = 0
		return nil
	case ctx.Err() != nil: // the next start does it again; that isn't its fault
		return errors.Join(ctx.Err(), r.store.SetCompress(bg, c, store.CompressQueued, state, c.Tries-1, time.Unix(0, 0)))
	case errors.Is(err, errNoSpace):
		r.compressNoSpace.Store(true)
		return errors.Join(err, r.store.SetCompress(bg, c, store.CompressQueued, state, c.Tries-1, time.Unix(0, 0)))
	case errors.Is(err, errNotUsed): // if it's still queued, say as its folder is being deleted
		if tries >= compressTries {
			state = store.CompressFailed
		}
	case errors.Is(err, errAccountFull):
		// Originals that are deleted soon make room.
		soon, err := r.store.UnusedUntil(ctx, c.AccountID, time.Now().Add(originalFor))
		if err != nil {
			return err
		}
		if soon {
			r.failures[c.AccountID] = compressFailing // nothing more from there in this run
			tries--
			if err := r.store.PostponeCompression(ctx, c.AccountID, after); err != nil {
				return err
			}
		} else if tries >= compressTries {
			state = store.SkippedSpace
		}
	case errors.Is(err, errTooLarge):
		if tries >= compressTries {
			state = store.SkippedSpace
		}
	case errors.Is(err, errNoGain):
		r.failures[c.AccountID] = 0
		state = store.SkippedNoGain
	default:
		log.Printf("compress: file %d on account %d: %v", c.FileID, c.AccountID, err)
		r.failures[c.AccountID]++
		if r.failures[c.AccountID] >= compressFailing {
			// It may well be the account, not the files.
			tries = max(0, tries-1)
			if err := r.store.PostponeCompression(ctx, c.AccountID, after); err != nil {
				return err
			}
		} else if tries >= compressTries {
			state = store.CompressFailed
		}
	}
	return r.store.SetCompress(ctx, c, store.CompressQueued, state, tries, after)
}

// compress does all steps for one file.
func (s *Service) compress(ctx context.Context, c *store.ToCompress) (err error) {
	defer func() {
		if p := recover(); p != nil {
			log.Printf("compress: panic: %v\n%s", p, debug.Stack())
			err = fmt.Errorf("panic: %v", p)
		}
	}()
	if why := skipReason(c.Name, c.MimeType, c.Size); why != "" { // renamed since
		return s.store.SetCompress(ctx, c, store.CompressQueued, why, 0, time.Unix(0, 0))
	}
	account, err := s.store.AccountByID(ctx, c.AccountID)
	if err != nil {
		return err
	}
	original := s.content(store.Stored{AccountID: c.AccountID, RemoteID: c.RemoteID, SizeBytes: c.Size, StoredAs: c.Size}, c.MimeType)

	if s.compressDir != "" {
		if err := os.MkdirAll(s.compressDir, 0o700); err != nil {
			return err
		}
	}
	tmp, err := os.CreateTemp(s.compressDir, "unidisk-*.zst")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	defer func() { _ = tmp.Close() }()
	contentSum, storedSum, stored, err := s.compressTo(ctx, tmp, original, c, account)
	if err != nil {
		return err
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return err
	}

	p, creds, err := s.providerFor(ctx, account)
	if err != nil {
		return err
	}
	remoteID, err := p.Upload(ctx, creds, compressedName(c.Name), stored, tmp)
	if err != nil {
		return fmt.Errorf("store the compressed file: %w", err)
	}
	// From here on it's known, whatever happens.
	bg := context.WithoutCancel(ctx)
	object, err := s.store.AddPending(bg, c.AccountID, remoteID, stored, storedSum, time.Now().Add(pendingFor))
	if errors.Is(err, store.ErrInUse) {
		return err // and not deleted
	}
	if err != nil {
		undo, cancel := context.WithTimeout(bg, deleteTimeout)
		defer cancel()
		return errors.Join(err, p.Delete(undo, creds, remoteID))
	}
	s.refreshUsageOf(ctx, map[int64]bool{c.AccountID: true}) // uploads go where there's room
	used := false
	if err = s.readBack(ctx, c, object, stored, contentSum, storedSum); err == nil {
		used, err = s.store.UseCompressed(bg, c, object, contentSum, original.ETag, time.Now().Add(originalFor), s.isDeleting)
		if err == nil && !used {
			err = errNotUsed
		}
	}
	if !used {
		if uerr := s.deleteUnused(bg, object); uerr != nil {
			log.Printf("compress: %v; trying again later", uerr)
		}
	}
	return err
}

// compressedName is the name for the provider. UniDisk shows the file's own.
func compressedName(name string) string {
	const longest = 250 // bytes; more isn't possible everywhere
	return strings.ToValidUTF8(name[:min(len(name), longest-len(".zst"))], "") + ".zst"
}

// compressTo writes the compressed content to a file, and returns the checksums
// of the content and of what it wrote, and how much that is.
func (s *Service) compressTo(ctx context.Context, tmp *os.File, original *Content, c *store.ToCompress, account *store.Account) (contentSum, storedSum string, stored int64, err error) {
	if !s.roomToCompress(0) {
		return "", "", 0, errNoSpace
	}
	if !roomOn(account, 0) {
		return "", "", 0, errAccountFull
	}
	body, err := original.Open(ctx)
	if err != nil {
		return "", "", 0, fmt.Errorf("read the original: %w", err)
	}
	defer func() { _ = body.Close() }()
	if c.SHA256 != "" {
		body = &complete{body, c.Size}
	}
	in, out := sha256.New(), sha256.New()
	w, err := zst.NewWriter(io.MultiWriter(tmp, out))
	if err != nil {
		return "", "", 0, err
	}
	buf := make([]byte, zst.FrameSize)
	var read int64
	look := int64(spaceEvery) // at the space again, once so much is written
	for {
		if read == estimateFrom || w.Written() >= look {
			// Better now than after reading most of a file that doesn't fit.
			rest := int64(float64(w.Written()) / float64(read) * float64(c.Size-read))
			if !s.roomToCompress(rest) {
				return "", "", 0, errTooLarge
			}
			if !roomOn(account, w.Written()+rest) {
				return "", "", 0, errAccountFull
			}
			look = w.Written() + spaceEvery
		}
		n, rerr := io.ReadFull(body, buf)
		read += int64(n)
		if read > c.Size {
			break
		}
		in.Write(buf[:n])
		if _, err := w.Write(buf[:n]); err != nil {
			return "", "", 0, err
		}
		// The beginning mostly tells what the rest is like.
		if read == zst.FrameSize && !worthwhile(read, w.Written()) || !worthwhile(c.Size, w.Written()) {
			return "", "", 0, errNoGain
		}
		if errors.Is(rerr, io.EOF) || errors.Is(rerr, io.ErrUnexpectedEOF) && read == c.Size {
			break
		}
		if rerr != nil {
			return "", "", 0, fmt.Errorf("read the original: %w", rerr)
		}
	}
	contentSum = hex.EncodeToString(in.Sum(nil))
	if read != c.Size || c.SHA256 != "" && contentSum != c.SHA256 {
		return "", "", 0, fmt.Errorf("the original isn't as it was stored: %w", provider.ErrContentChanged)
	}
	if err := w.Close(); err != nil {
		return "", "", 0, err
	}
	if !worthwhile(c.Size, w.Written()) {
		return "", "", 0, errNoGain
	}
	if !roomOn(account, w.Written()) {
		return "", "", 0, errAccountFull
	}
	return contentSum, hex.EncodeToString(out.Sum(nil)), w.Written(), nil
}

// roomOn reports whether an account has room for so much more, as far as that's
// known: the original stays there for a while.
func roomOn(a *store.Account, size int64) bool {
	return a.QuotaBytes <= 0 || a.QuotaBytes-a.UsedBytes >= size+spaceEvery
}

// roomToCompress reports whether there's space for so much more, besides what
// uploads were promised.
func (s *Service) roomToCompress(more int64) bool {
	dir := s.compressDir
	if dir == "" {
		dir = os.TempDir()
	}
	free, ok := s.compressFree(dir)
	if !ok {
		return true
	}
	if s.spool.dir != "" {
		_ = s.spool.each(func(_ string, info fs.FileInfo) { free -= unwritten(info) })
	}
	return free-more > keepFree+spaceEvery
}

// readBack reads what was stored from the provider, the way downloads do, and
// compares it.
func (s *Service) readBack(ctx context.Context, c *store.ToCompress, object *store.Unused, stored int64, contentSum, storedSum string) error {
	account, err := s.store.AccountByID(ctx, object.AccountID)
	if err != nil {
		return err
	}
	p, creds, err := s.providerFor(ctx, account)
	if err != nil {
		return err
	}
	body, err := p.Download(ctx, creds, object.RemoteID)
	if err != nil {
		return fmt.Errorf("read the compressed file back: %w", err)
	}
	body = &complete{body, stored}
	raw := &countingReader{r: body, sum: sha256.New()}
	r, err := zst.NewReader(struct {
		io.Reader
		io.Closer
	}{raw, body}, c.Size)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	sum := sha256.New()
	if _, err := io.Copy(sum, r); err != nil {
		return fmt.Errorf("read the compressed file back: %w", err)
	}
	if hex.EncodeToString(sum.Sum(nil)) != contentSum || raw.n != stored || hex.EncodeToString(raw.sum.Sum(nil)) != storedSum {
		return errors.New("the compressed file read back isn't what was stored")
	}
	return nil
}

// deleteUnused deletes an object at its provider, unless it's in use after all.
func (s *Service) deleteUnused(ctx context.Context, u *store.Unused) error {
	account, err := s.store.AccountByID(ctx, u.AccountID)
	if errors.Is(err, store.ErrNotFound) {
		return nil // disconnected just now, and the object forgotten with it
	}
	if err != nil {
		return err
	}
	p, creds, err := s.providerFor(ctx, account)
	if err != nil {
		return err
	}
	if mine, err := s.store.ClaimUnused(ctx, u); err != nil || !mine {
		return err
	}
	if err := deleteObject(ctx, p, creds, u.RemoteID); err != nil {
		return fmt.Errorf("delete object %d on account %d: %w", u.ID, u.AccountID, err)
	}
	return s.store.ForgetUnused(ctx, u)
}

// cleanObjects deletes objects that no file needs any more: originals of
// compressed files, and compressed ones that a crash left.
func (s *Service) cleanObjects(ctx context.Context, now time.Time) error {
	failures := map[int64]int{}
	freed := map[int64]bool{}
	defer func() { s.refreshUsageOf(ctx, freed) }()
	var after int64
	for {
		objects, err := s.store.UnusedObjects(ctx, now, after, 100)
		if err != nil || len(objects) == 0 {
			return err
		}
		for _, u := range objects {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			after = u.ID
			if failures[u.AccountID] >= deleteMaxFailures {
				continue
			}
			if err := s.deleteUnused(context.WithoutCancel(ctx), u); err != nil {
				failures[u.AccountID]++
				log.Printf("clean up: %v", err)
				if err := s.store.PostponeUnused(context.WithoutCancel(ctx), u, now.Add(cleanRetry)); err != nil {
					return err
				}
				continue
			}
			failures[u.AccountID] = 0
			freed[u.AccountID] = true
		}
	}
}

// refreshUsageOf reads how full accounts are now. Those whose usage is counted
// from the files need no reading.
func (s *Service) refreshUsageOf(ctx context.Context, accounts map[int64]bool) {
	for id := range accounts {
		account, err := s.store.AccountByID(ctx, id)
		if err != nil {
			continue
		}
		p, creds, err := s.providerFor(ctx, account)
		if _, counted := p.(provider.FileCountedUsage); err != nil || counted {
			continue
		}
		usageCtx, cancel := context.WithTimeout(ctx, statTimeout)
		s.refreshUsage(usageCtx, account, p, creds)
		cancel()
	}
}
