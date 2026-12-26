package pool

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"log"
	"time"

	"github.com/unidisk/unidisk/internal/provider"
	"github.com/unidisk/unidisk/internal/store"
)

// Uploads in chunks; see store/uploads.go. A chunk is held in memory until its
// provider has it, and only then the session moves on. So whatever goes wrong,
// a client can ask how far it got and continue from there.

// maxOpenUploads bounds the sessions one user can have at a time.
const maxOpenUploads = 100

// How long passing on a chunk may take, also after the client has left. The
// last one can take longer: the provider puts the file together then, or it's
// all sent from the spool.
const (
	chunkTimeout  = 15 * time.Minute
	finishTimeout = 2 * time.Hour
)

// answerWithin is how long a client waits for a chunk to be passed on. After
// that it's told to ask again later, as proxies give up on long requests.
var answerWithin = 25 * time.Second

var (
	// ErrTooManyUploads is returned to a user with too many sessions.
	ErrTooManyUploads = errors.New("too many unfinished uploads")
	// ErrUploadBusy is returned while an earlier chunk is still being stored.
	ErrUploadBusy = errors.New("this upload is still storing an earlier part")
	// ErrUploadOffset is returned for a chunk that isn't the next one.
	ErrUploadOffset = errors.New("this isn't the next part of the upload")
	// ErrUploadChunk is returned for a chunk of the wrong length.
	ErrUploadChunk = errors.New("every part except the last must have the size of a chunk")
)

// uploadState is what's stored, encrypted, between two chunks.
type uploadState struct {
	Provider string `json:"provider"`
	SHA256   []byte `json:"sha256"` // of the bytes so far, not finished
}

func (s *Service) sealState(state string, sum hash.Hash) (string, error) {
	b, err := sum.(encoding.BinaryMarshaler).MarshalBinary()
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(uploadState{Provider: state, SHA256: b})
	if err != nil {
		return "", err
	}
	return s.crypto.Encrypt(string(raw))
}

func (s *Service) openState(sealed string) (string, hash.Hash, error) {
	raw, err := s.crypto.Decrypt(sealed)
	if err != nil {
		return "", nil, fmt.Errorf("decrypt upload state: %w", err)
	}
	var st uploadState
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return "", nil, fmt.Errorf("decode upload state: %w", err)
	}
	sum := sha256.New()
	return st.Provider, sum, sum.(encoding.BinaryUnmarshaler).UnmarshalBinary(st.SHA256)
}

func (s *Service) chunkUploader(p provider.Provider, id string) provider.ChunkUploader {
	if u, ok := p.(provider.ChunkUploader); ok {
		return u
	}
	return spooled{Provider: p, spool: s.spool, id: id}
}

// StartUpload begins an upload in chunks. u says what is sent and where it
// goes; the account, chunk size and times are chosen here.
func (s *Service) StartUpload(ctx context.Context, u *store.UploadSession) error {
	now := time.Now()
	if u.RequestID != nil {
		if found, err := s.resume(ctx, u, now); found || err != nil {
			return err
		}
		if err := s.roomFor(ctx, u, now); err != nil {
			return err
		}
	} else if n, err := s.store.ActiveUploads(ctx, u.UserID, now); err != nil {
		return err
	} else if n >= maxOpenUploads {
		return ErrTooManyUploads
	}
	set, err := s.store.GetSettings(ctx)
	if err != nil {
		return err
	}
	target, err := s.pick(ctx, u.SizeBytes)
	if err != nil {
		return err
	}
	p, creds, err := s.providerFor(ctx, target)
	if err != nil {
		return err
	}
	u.ID = rand.Text()
	if u.RequestID != nil {
		u.ID = requestPrefix + u.ID
	}
	up := s.chunkUploader(p, u.ID)
	state, chunk, err := up.StartUpload(ctx, creds, u.Name, u.SizeBytes, int64(set.UploadChunkMB)<<20)
	if errors.Is(err, provider.ErrTooLarge) {
		return ErrNoSessions
	}
	if err != nil {
		return fmt.Errorf("start upload: %w", err)
	}
	u.AccountID, u.ChunkSize, u.Status = target.ID, chunk, store.UploadActive
	u.CreatedAt, u.ExpiresAt = now, now.Add(time.Duration(set.UploadTTLHours)*time.Hour)
	if u.RequestID != nil {
		u.ExpiresAt = now.Add(startWithin)
	}
	if u.State, err = s.sealState(state, sha256.New()); err == nil {
		err = s.store.CreateUpload(ctx, u)
	}
	if err != nil {
		undo, cancel := context.WithTimeout(context.WithoutCancel(ctx), deleteTimeout)
		defer cancel()
		_ = up.AbortUpload(undo, creds, state)
		if u.RequestID != nil {
			// Others may have begun meanwhile, or this client itself.
			if found, rerr := s.resume(undo, u, now); found || rerr != nil {
				return rerr
			}
			if errors.Is(err, store.ErrRequestFull) {
				if why := s.roomFor(undo, u, now); why != nil {
					return why
				}
			}
		}
	}
	return err
}

// UploadSession returns a user's upload, and whether it's storing a chunk.
func (s *Service) UploadSession(ctx context.Context, userID int64, id string) (*store.UploadSession, bool, error) {
	// Asked first: else a chunk stored in between would seem not to be.
	busy := s.UploadBusy(id)
	u, err := s.store.UploadByID(ctx, userID, id, time.Now())
	return u, busy, err
}

// UploadBusy reports whether a chunk of an upload is being stored.
func (s *Service) UploadBusy(id string) bool {
	_, busy := s.uploading.Load(id)
	return busy
}

// SendChunk passes the chunk at offset on to the provider, and after the last
// one records the file. It goes on if ctx ends. If it takes long, it returns
// ErrUploadBusy meanwhile. note says whether to list the file as recently used.
// finished is called once the chunk isn't needed any more, which can be later.
func (s *Service) SendChunk(ctx context.Context, by store.Caller, id string, offset int64, chunk []byte, note bool, finished func()) error {
	if _, busy := s.uploading.LoadOrStore(id, true); busy {
		finished()
		return ErrUploadBusy
	}
	s.uploads.Add(1)
	done := make(chan error, 1)
	go func() {
		defer s.uploads.Done()
		err := s.storeChunk(context.WithoutCancel(ctx), by, id, offset, chunk, note)
		if err != nil && offered(err) {
			// Also for a client that has left or doesn't wait any longer.
			log.Printf("upload %s: part at byte %d: %v", id, offset, err)
			if err := s.store.NoteUploadError(context.WithoutCancel(ctx), id, UploadProblem(err)); err != nil && !errors.Is(err, store.ErrUploadOver) {
				log.Printf("upload %s: %v", id, err)
			}
		}
		s.uploading.Delete(id)
		finished()
		done <- err
	}()
	wait := time.NewTimer(answerWithin)
	defer wait.Stop()
	select {
	case err := <-done:
		return err
	case <-wait.C:
		return ErrUploadBusy
	case <-ctx.Done():
		return ctx.Err()
	}
}

// offered reports whether err is about storing a chunk, not about a chunk that
// wasn't even tried.
func offered(err error) bool {
	for _, not := range []error{store.ErrNotFound, store.ErrUploadOver, ErrUploadOffset, ErrUploadChunk} {
		if errors.Is(err, not) {
			return false
		}
	}
	return true
}

func (s *Service) storeChunk(ctx context.Context, by store.Caller, id string, offset int64, chunk []byte, note bool) error {
	u, err := s.store.UploadByID(ctx, by.UserID, id, time.Now())
	if err != nil {
		return err
	}
	end := offset + int64(len(chunk))
	switch {
	case u.Status != store.UploadActive:
		return store.ErrUploadOver
	case offset != u.Offset:
		return ErrUploadOffset
	case len(chunk) == 0, end > u.SizeBytes, int64(len(chunk)) != u.ChunkSize && end != u.SizeBytes, int64(len(chunk)) > u.ChunkSize:
		return ErrUploadChunk
	}
	last := end == u.SizeBytes
	limit := chunkTimeout
	if last {
		limit = finishTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()

	if err := s.store.KeepUpload(ctx, id, time.Now().Add(limit+time.Minute)); err != nil {
		return err
	}
	state, sum, err := s.openState(u.State)
	if err != nil {
		return err
	}
	acct, err := s.store.AccountByID(ctx, u.AccountID)
	if err != nil {
		return err
	}
	p, creds, err := s.providerFor(ctx, acct)
	if err != nil {
		return err
	}
	next, remoteID, err := s.chunkUploader(p, id).SendChunk(ctx, creds, state, offset, u.SizeBytes, chunk)
	if err != nil && last {
		provider.LogPossibleOrphan(p.Name(), u.Name, err)
	}
	if errors.Is(err, provider.ErrUploadGone) {
		s.failUpload(ctx, u, err)
		return err
	}
	if err != nil {
		return fmt.Errorf("provider upload: %w", err)
	}
	sum.Write(chunk)
	if !last {
		if u.State, err = s.sealState(next, sum); err != nil {
			return err
		}
		now := time.Now()
		set, err := s.store.GetSettings(ctx)
		if err != nil {
			return err
		}
		expires := now.Add(time.Duration(set.UploadTTLHours) * time.Hour)
		if latest := u.CreatedAt.Add(store.MaxUploadAge); expires.After(latest) {
			expires = latest
		}
		err = s.store.AdvanceUpload(ctx, id, end, u.State, now, expires)
		if errors.Is(err, store.ErrUploadOver) { // cancelled meanwhile
			s.abortUpload(ctx, u)
		}
		return err
	}
	if remoteID == "" {
		return fmt.Errorf("%s returned no id for the uploaded file", p.Name())
	}
	c := store.FileContent{AccountID: u.AccountID, RemoteID: remoteID, SizeBytes: u.SizeBytes, MimeType: u.MimeType,
		SHA256: hex.EncodeToString(sum.Sum(nil)), UploadID: id}
	if err := s.recordUpload(ctx, by, u, c, note); err != nil {
		// As in upload: don't leak the object.
		undo, cancel := context.WithTimeout(context.WithoutCancel(ctx), deleteTimeout)
		defer cancel()
		_ = p.Delete(undo, creds, remoteID)
		s.failUpload(ctx, u, err)
		return fmt.Errorf("record file metadata: %w", err)
	}
	if err := s.spool.remove(id); err != nil {
		log.Printf("upload %s: %v", id, err) // the hourly cleanup tries again
	}
	s.refreshUsageSoon(acct, p, creds)
	return nil
}

// recordUpload adds the file of a finished upload, which completes the session,
// and shares it as planned. After an error, the object isn't used.
func (s *Service) recordUpload(ctx context.Context, by store.Caller, u *store.UploadSession, c store.FileContent, note bool) error {
	if u.RequestID != nil {
		return s.recordReceived(ctx, by, u, c)
	}
	var f *store.File
	var err error
	replaced := u.ReplaceID != nil
	switch {
	case replaced:
		f, err = s.store.ReplaceContent(ctx, by, *u.ReplaceID, c, time.Now(), s.isDeleting)
	case u.OnConflict == "version" || u.OnConflict == "rename":
		f, replaced, err = s.recordOver(ctx, by, u.ParentID, u.Name, u.OnConflict == "version", c)
	default:
		f, err = s.createUploaded(ctx, by.UserID, u.ParentID, u.Name, c)
	}
	if err != nil {
		return err
	}
	if len(u.Shares) > 0 && !replaced {
		if err := s.store.ChangeShares(ctx, []int64{f.ID}, u.Shares, nil, false, by.UserID); err != nil {
			log.Printf("sharing new item %d: %v (it stays private)", f.ID, err)
		}
	}
	if note {
		if err := s.store.RecordUse(ctx, by.UserID, f.ID, store.UsedUploaded); err != nil {
			log.Printf("recent files: %v", err)
		}
	}
	return nil
}

// UploadProblem says why an upload failed, for its user. What a provider
// answered can hold request details, so that stays in the log.
func UploadProblem(err error) string {
	switch {
	case errors.Is(err, ErrNoCapacity):
		return "no storage account has enough free space"
	case errors.Is(err, store.ErrNameTaken): // taken during the upload
		return store.ErrNameTaken.Error()
	case errors.Is(err, store.ErrFolderNotFound): // deleted during the upload
		return "the folder was deleted during the upload"
	case errors.Is(err, store.ErrNotFound), errors.Is(err, store.ErrBeingDeleted): // the file to replace
		return "the file was deleted during the upload"
	case errors.Is(err, store.ErrCantChange): // no longer shared to edit
		return "this folder is no longer shared with you to edit"
	case errors.Is(err, provider.ErrUploadGone):
		return "the storage provider dropped this upload; please start it again"
	}
	return "upload failed: the storage provider returned an error"
}

// failUpload ends a session that can't go on, and frees what it takes up.
func (s *Service) failUpload(ctx context.Context, u *store.UploadSession, why error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), deleteTimeout)
	defer cancel()
	err := s.store.FailUpload(ctx, u.ID, UploadProblem(why), time.Now())
	if err != nil && !errors.Is(err, store.ErrUploadOver) {
		log.Printf("upload %s: %v", u.ID, err)
		return
	}
	s.abortUpload(ctx, u)
}

// CancelUpload gives up an upload. If a chunk is being stored just now, the
// provider hears of it once that's done.
func (s *Service) CancelUpload(ctx context.Context, userID int64, id string) error {
	ctx = context.WithoutCancel(ctx)
	u, err := s.store.UploadByID(ctx, userID, id, time.Now())
	if err != nil {
		return err
	}
	if err := s.store.CancelUpload(ctx, id, time.Now()); err != nil {
		return err
	}
	s.abortCancelled(ctx, u)
	return nil
}

// abortCancelled aborts an upload unless a chunk of it is being stored:
// storeChunk does it then.
func (s *Service) abortCancelled(ctx context.Context, u *store.UploadSession) {
	if _, busy := s.uploading.LoadOrStore(u.ID, true); busy {
		return
	}
	defer s.uploading.Delete(u.ID)
	ctx, cancel := context.WithTimeout(ctx, deleteTimeout)
	defer cancel()
	s.abortUpload(ctx, u)
}

// abortUpload frees what an ended upload takes up at its provider. If that
// fails, the hourly cleanup tries again.
func (s *Service) abortUpload(ctx context.Context, u *store.UploadSession) bool {
	err := func() error {
		state, _, err := s.openState(u.State)
		if err != nil {
			return err
		}
		acct, err := s.store.AccountByID(ctx, u.AccountID)
		if err != nil {
			return err
		}
		p, creds, err := s.providerFor(ctx, acct)
		if err != nil {
			return err
		}
		if err := s.chunkUploader(p, u.ID).AbortUpload(ctx, creds, state); err != nil {
			return err
		}
		return s.store.UploadAborted(ctx, u.ID)
	}()
	if err != nil {
		log.Printf("upload %s: could not abort it at the provider: %v; trying again within the hour", u.ID, err)
	}
	return err == nil
}

// AbortUploadsTo gives up the uploads to an account that's about to be
// disconnected, as long as UniDisk can still sign in there.
func (s *Service) AbortUploadsTo(ctx context.Context, accountID int64) {
	uploads, err := s.store.UploadsTo(ctx, accountID)
	if err != nil {
		log.Printf("account %d: list its uploads: %v", accountID, err)
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	for _, u := range uploads {
		if ctx.Err() != nil {
			return
		}
		if u.Status == store.UploadActive {
			if err := s.store.FailUpload(ctx, u.ID, "the storage account was disconnected; please start it again", time.Now()); err != nil {
				continue // it just ended
			}
		}
		s.abortCancelled(ctx, u)
	}
}

// cleanUploads gives up uploads that nobody continued in time.
func (s *Service) cleanUploads(ctx context.Context, now time.Time) {
	expired, err := s.store.ExpiredUploads(ctx, now)
	if err != nil {
		log.Printf("uploads: list expired ones: %v", err)
		return
	}
	for _, u := range expired {
		if _, busy := s.uploading.Load(u.ID); busy {
			continue
		}
		if err := s.store.ExpireUpload(ctx, u.ID, now); err != nil && !errors.Is(err, store.ErrUploadOver) {
			log.Printf("upload %s: %v", u.ID, err)
		}
	}
	left, err := s.store.UploadsToAbort(ctx)
	if err != nil {
		log.Printf("uploads: list those to abort: %v", err)
		return
	}
	for _, u := range left {
		if ctx.Err() != nil {
			return
		}
		s.abortCancelled(ctx, u)
	}
	if len(expired) > 0 {
		log.Printf("uploads: gave up %d that weren't continued", len(expired))
	}
	if err := s.store.ForgetUploads(ctx, now); err != nil {
		log.Printf("uploads: forget old ones: %v", err)
	}
	err = s.spool.clean(func(id string) (bool, error) { return s.store.UploadHoldsParts(ctx, id) }, now)
	if err != nil {
		log.Printf("uploads: clean up the spool: %v", err)
	}
}

// WaitForUploads waits for the chunks being stored, until ctx ends.
func (s *Service) WaitForUploads(ctx context.Context) {
	done := make(chan struct{})
	go func() { s.uploads.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
	}
}
