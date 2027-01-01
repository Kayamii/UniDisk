// Package pool orchestrates the unified storage pool: it routes new files to a
// provider account, streams bytes through to providers without buffering, and
// keeps the metadata store in sync. The pool is shared across all users; RBAC
// in the API layer governs who may upload/download/delete.
package pool

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/unidisk/unidisk/internal/crypto"
	"github.com/unidisk/unidisk/internal/jobs"
	"github.com/unidisk/unidisk/internal/provider"
	"github.com/unidisk/unidisk/internal/store"
	"github.com/unidisk/unidisk/internal/zst"
)

// Service ties the metadata store and provider registry together. It routes
// uploads round-robin across pool accounts under the fill threshold.
type Service struct {
	store    *store.Store
	registry *provider.Registry
	crypto   *crypto.Box

	// rrMu guards the round-robin cursor: the id of the account that received
	// the previous upload. In-memory and best-effort — resetting on restart
	// only restarts the rotation, which is harmless.
	rrMu     sync.Mutex
	rrCursor int64

	// credLocks holds one *sync.Mutex per account id. It serializes token
	// refreshes so two concurrent operations never spend the same single-use
	// refresh token (the loser would invalidate the account).
	credLocks sync.Map

	// deleting holds the ids of nodes being deleted right now, and
	// deletingVersions those of older versions of files.
	deleting         sync.Map
	deletingVersions sync.Map

	// reviewing holds the ids of received files being accepted or rejected.
	reviewing sync.Map

	// uploading holds the ids of upload sessions that are being worked on, and
	// uploads waits for them.
	uploading sync.Map
	uploads   sync.WaitGroup
	spool     *spool

	compressDir     string                         // see CompressIn
	compressFree    func(dir string) (int64, bool) // diskFree, except in tests
	compressNoSpace atomic.Bool                    // the last run ended for lack of it
	jobs            *jobs.Runner                   // see UseJobs
	unreachable     atomic.Value                   // []int64; see CheckingAgain
}

// refreshTimeout bounds a token refresh, which holds the account's lock.
const refreshTimeout = 30 * time.Second

// ErrReadOnly is returned for operations that would change a discovered
// node: it mirrors an object UniDisk did not create, and indexing must never
// modify or delete provider content.
var ErrReadOnly = errors.New("discovered items are read-only")

// ErrNotDownloadable is returned when the provider object has no byte
// content to stream (e.g. a native Google Doc).
var ErrNotDownloadable = errors.New("this item cannot be downloaded from its provider")

// NewService builds the pool service.
func NewService(s *store.Store, r *provider.Registry, box *crypto.Box) *Service {
	return &Service{store: s, registry: r, crypto: box, spool: &spool{}, compressFree: diskFree}
}

func (s *Service) decryptCreds(a *store.Account) (map[string]string, error) {
	decrypted, err := s.crypto.Decrypt(a.CredentialsJSON)
	if err != nil {
		return nil, fmt.Errorf("decrypt credentials: %w", err)
	}
	creds, err := provider.DecodeCreds(decrypted)
	if err != nil {
		return nil, fmt.Errorf("decode credentials: %w", err)
	}
	return creds, nil
}

// providerFor resolves the provider implementation and ready-to-use
// credentials for an account. For providers with rotating OAuth tokens it
// refreshes the access token when needed and persists the result before
// returning, so a rotated refresh token is never lost.
func (s *Service) providerFor(ctx context.Context, a *store.Account) (provider.Provider, map[string]string, error) {
	p, err := s.registry.Get(a.Provider)
	if err != nil {
		return nil, nil, err
	}
	refresher, ok := p.(provider.TokenRefresher)
	if !ok {
		creds, err := s.decryptCreds(a)
		return p, creds, err
	}

	mu, _ := s.credLocks.LoadOrStore(a.ID, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()

	// Re-read under the lock: another operation may have just rotated the
	// token, making the copy in a stale.
	current, err := s.store.AccountByID(ctx, a.ID)
	if err != nil {
		return nil, nil, err
	}
	creds, err := s.decryptCreds(current)
	if err != nil {
		return nil, nil, err
	}
	refreshCtx, cancel := context.WithTimeout(ctx, refreshTimeout)
	defer cancel()
	fresh, changed, err := refresher.FreshCredentials(refreshCtx, creds)
	if err != nil {
		if errors.Is(err, provider.ErrReauthRequired) {
			// Surface it in the dashboard; a transient failure does not.
			if serr := s.store.SetAccountStatus(ctx, a.ID, "error"); serr != nil {
				log.Printf("account %d: could not record error status: %v", a.ID, serr)
			}
		}
		return nil, nil, fmt.Errorf("account %d: %w", a.ID, err)
	}
	if changed {
		// Saved even if the caller has left: the old token may be spent.
		if err := s.saveCreds(context.WithoutCancel(ctx), a.ID, fresh); err != nil {
			// The old refresh token may already be spent, so failing loudly is
			// better than proceeding with credentials we could not keep.
			return nil, nil, fmt.Errorf("account %d: persist refreshed credentials: %w", a.ID, err)
		}
	}
	return p, fresh, nil
}

// ProviderFor is providerFor for callers outside the package (the discovery
// scanner): it returns the provider and fresh, persisted credentials.
func (s *Service) ProviderFor(ctx context.Context, a *store.Account) (provider.Provider, map[string]string, error) {
	return s.providerFor(ctx, a)
}

func (s *Service) saveCreds(ctx context.Context, accountID int64, creds map[string]string) error {
	encoded, err := provider.EncodeCreds(creds)
	if err != nil {
		return err
	}
	encrypted, err := s.crypto.Encrypt(encoded)
	if err != nil {
		return err
	}
	return s.store.UpdateAccountCredentials(ctx, accountID, encrypted)
}

// Upload streams r into the pool as a new file. createdBy records the
// uploading user.
func (s *Service) Upload(ctx context.Context, createdBy int64, parentID *int64, name string, size int64, mimeType string, r io.Reader) (*store.File, error) {
	return s.upload(ctx, name, size, mimeType, r, func(c store.FileContent) (*store.File, error) {
		return s.createUploaded(ctx, createdBy, parentID, name, c)
	})
}

// pick chooses the account for a new file of this size.
func (s *Service) pick(ctx context.Context, size int64) (*store.Account, error) {
	accounts, err := s.store.ListAccounts(ctx)
	if err != nil {
		return nil, err
	}
	settings, err := s.store.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	s.rrMu.Lock()
	defer s.rrMu.Unlock()
	target, err := Route(accounts, settings.FillThresholdPct, size, s.rrCursor)
	if err == nil {
		s.rrCursor = target.ID
	}
	return target, err
}

func (s *Service) createUploaded(ctx context.Context, createdBy int64, parentID *int64, name string, c store.FileContent) (*store.File, error) {
	return s.store.CreateUploaded(ctx, &store.File{
		UserID:    createdBy,
		ParentID:  parentID,
		Name:      name,
		SizeBytes: c.SizeBytes,
		MimeType:  c.MimeType,
		AccountID: &c.AccountID,
		RemoteID:  &c.RemoteID,
		SHA256:    c.SHA256,
	}, c.UploadID)
}

// upload streams r into the pool: it routes to an account, pushes the bytes to
// that provider, and calls record with where they are. If that fails, they're
// deleted again. The reader is consumed streaming — no full-body buffering.
func (s *Service) upload(ctx context.Context, name string, size int64, mimeType string, r io.Reader,
	record func(store.FileContent) (*store.File, error)) (*store.File, error) {
	target, err := s.pick(ctx, size)
	if err != nil {
		return nil, err
	}

	p, creds, err := s.providerFor(ctx, target)
	if err != nil {
		return nil, err
	}

	// Count what actually streamed through: without a Content-Length the
	// size is unknown (-1) until the upload is done.
	counted := &countingReader{r: r, sum: sha256.New()}
	remoteID, err := p.Upload(ctx, creds, name, size, counted)
	if err != nil {
		return nil, fmt.Errorf("provider upload: %w", err)
	}
	if size < 0 {
		size = counted.n
	}

	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	f, err := record(store.FileContent{AccountID: target.ID, RemoteID: remoteID, SizeBytes: max0(size), MimeType: mimeType,
		SHA256: hex.EncodeToString(counted.sum.Sum(nil))})
	if err != nil {
		// Roll back the orphaned remote object so we don't leak storage, also
		// if the client has left.
		undo, cancel := context.WithTimeout(context.WithoutCancel(ctx), deleteTimeout)
		defer cancel()
		_ = p.Delete(undo, creds, remoteID)
		return nil, fmt.Errorf("record file metadata: %w", err)
	}

	s.refreshUsageSoon(target, p, creds)
	return f, nil
}

// Content is what a file, or an older version of it, consists of: an object at
// a provider.
type Content struct {
	Size     int64
	MimeType string
	// ETag is a strong HTTP entity tag for uploaded content, as replacing it in
	// UniDisk makes a new object. Should someone change that object at the
	// provider, OpenRange notices if the size is another one. Content found by a
	// scan is expected to change there, so it has a weak tag.
	ETag string

	at   store.Stored
	pool *Service
}

// FileContent returns the current content of a file.
func (s *Service) FileContent(ctx context.Context, f *store.File) (*Content, error) {
	if f.IsDir {
		return nil, errors.New("cannot download a folder")
	}
	if !f.Downloadable {
		return nil, ErrNotDownloadable
	}
	c, err := s.stored(ctx, f.ID, 0, f.MimeType)
	if errors.Is(err, store.ErrNotFound) {
		return nil, errors.New("file has no backing storage")
	}
	if err != nil {
		return nil, err
	}
	if f.Discovered() {
		c.ETag = "W/" + c.ETag
		if f.ProviderModifiedAt != nil {
			c.ETag = fmt.Sprintf(`%s-%x"`, strings.TrimSuffix(c.ETag, `"`), f.ProviderModifiedAt.Unix())
		}
	}
	return c, nil
}

// stored finds what holds the content of a file, or of an older version of it.
// Whatever reads those gets it here. Only files that wait for review have no
// representation yet; see ReceivedContent.
func (s *Service) stored(ctx context.Context, fileID, version int64, mimeType string) (*Content, error) {
	at, err := s.store.StoredContent(ctx, fileID, version)
	if err != nil {
		return nil, err
	}
	return s.content(at, mimeType), nil
}

func (s *Service) content(at store.Stored, mimeType string) *Content {
	c := &Content{Size: at.SizeBytes, MimeType: mimeType, ETag: at.ETag, at: at, pool: s}
	if c.ETag == "" {
		id := sha256.Sum256(fmt.Appendf(nil, "%d %d %s", at.AccountID, at.SizeBytes, at.RemoteID))
		c.ETag = fmt.Sprintf(`"%x"`, id[:12])
	}
	return c
}

// Open streams the whole content. The caller closes it.
func (c *Content) Open(ctx context.Context) (io.ReadCloser, error) {
	p, creds, err := c.provider(ctx)
	if err != nil {
		return nil, err
	}
	body, err := p.Download(ctx, creds, c.at.RemoteID)
	if err != nil || !c.at.Zstd {
		return body, err
	}
	return zst.NewReader(&complete{body, c.at.StoredAs}, c.Size) // each frame has a checksum; for a part of one, OpenRange can't check it
}

// complete reads an object of a known size. An error once all of it was read is
// just the end: some S3 servers send a checksum for objects uploaded in parts
// that isn't the one of the whole, and the S3 library then says that it's wrong.
// Only for those who can tell by themselves whether the content is right.
type complete struct {
	io.ReadCloser
	left int64
}

func (c *complete) Read(p []byte) (int, error) {
	n, err := c.ReadCloser.Read(p)
	if c.left -= int64(n); c.left == 0 && err != nil {
		err = io.EOF
	}
	return n, err
}

// OpenRange streams length bytes from offset on, which must be within Size.
// The caller closes it.
func (c *Content) OpenRange(ctx context.Context, offset, length int64) (io.ReadCloser, error) {
	p, creds, err := c.provider(ctx)
	if err != nil {
		return nil, err
	}
	rr, ok := p.(provider.RangeReader)
	if !ok {
		return nil, fmt.Errorf("%s can't send parts of files", p.Name())
	}
	if !c.at.Zstd {
		return rr.DownloadRange(ctx, creds, c.at.RemoteID, offset, length, c.Size)
	}
	// First the table that says where the parts are, then those needed.
	n := zst.TableSize(c.Size)
	if n > c.at.StoredAs {
		return nil, zst.ErrCorrupt
	}
	end, err := rr.DownloadRange(ctx, creds, c.at.RemoteID, c.at.StoredAs-n, n, c.at.StoredAs)
	if err != nil {
		return nil, err
	}
	table, err := zst.ReadTable(end, c.Size, c.at.StoredAs)
	_ = end.Close()
	if err != nil {
		return nil, err
	}
	from, n := table.Frames(offset, length)
	body, err := rr.DownloadRange(ctx, creds, c.at.RemoteID, from, n, c.at.StoredAs)
	if err != nil {
		return nil, err
	}
	return zst.NewRangeReader(body, offset, length)
}

func (c *Content) provider(ctx context.Context) (provider.Provider, map[string]string, error) {
	acct, err := c.pool.store.AccountByID(ctx, c.at.AccountID)
	if err != nil {
		return nil, nil, err
	}
	return c.pool.providerFor(ctx, acct)
}

// refreshUsageSoon lets the dashboard reflect a new upload. It runs in the
// background, so a slow or rate-limited Usage() call doesn't add latency to the
// answer, with a context of its own, because the request's ends with it.
func (s *Service) refreshUsageSoon(a *store.Account, p provider.Provider, creds map[string]string) {
	go func() {
		bg, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		s.refreshUsage(bg, a, p, creds)
	}()
}

func (s *Service) refreshUsage(ctx context.Context, a *store.Account, p provider.Provider, creds map[string]string) {
	u, err := p.Usage(ctx, creds)
	if err != nil {
		return
	}
	_ = s.store.UpdateAccountUsage(ctx, a.ID, u.QuotaBytes, u.UsedBytes)
}

func max0(n int64) int64 {
	if n < 0 {
		return 0
	}
	return n
}

// countingReader counts the bytes read through it and adds up their checksum.
type countingReader struct {
	r   io.Reader
	n   int64
	sum hash.Hash
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	c.sum.Write(p[:n])
	return n, err
}
