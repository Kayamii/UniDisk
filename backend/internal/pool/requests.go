package pool

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/unidisk/unidisk/internal/store"
)

// Files sent for upload requests; see store/requests.go. They come in through
// upload sessions like any large file.

// maxUnfinished is how many unfinished uploads one visitor can have for a
// request, so that they can't take all its places without sending anything.
const maxUnfinished = 10

// roomFor checks whether a request still takes a file, before a provider hears
// of it. CreateUpload makes sure of it.
func (s *Service) roomFor(ctx context.Context, u *store.UploadSession, now time.Time) error {
	places, unfinished, err := s.store.RequestPlaces(ctx, *u.RequestID, u.Visitor, now)
	switch {
	case err != nil:
		return err
	case unfinished >= maxUnfinished:
		return ErrTooManyUploads
	case places == 0:
		return store.ErrRequestFull
	}
	return nil
}

// recordReceived keeps a finished upload for review, or adds it to the folder.
func (s *Service) recordReceived(ctx context.Context, by store.Caller, u *store.UploadSession, c store.FileContent) error {
	q, err := s.store.UploadRequestByID(ctx, *u.RequestID)
	if err != nil {
		return err
	}
	r := &store.ReceivedFile{RequestID: q.ID, Name: u.Name, SizeBytes: c.SizeBytes, MimeType: c.MimeType, SHA256: c.SHA256,
		Waiting: q.RequireReview, Sender: u.Sender, AccountID: c.AccountID, RemoteID: c.RemoteID}
	if r.Waiting {
		return s.store.ReceiveFile(ctx, r, c.UploadID)
	}
	if u.ParentID == nil {
		return store.ErrFolderNotFound // never to somebody's top level unasked
	}
	if _, _, err := s.recordOver(ctx, by, u.ParentID, u.Name, false, c); err != nil {
		return err
	}
	if err := s.store.NoteReceived(ctx, r); err != nil {
		log.Printf("upload request %d: %v", q.ID, err) // only its history
	}
	return nil
}

// AcceptReceived adds a file that waits for review to the folder of its request,
// or to the caller's top level if that folder is gone. The caller has to be
// allowed to add to the folder.
func (s *Service) AcceptReceived(ctx context.Context, by store.Caller, q *store.UploadRequest, id int64) (*store.File, error) {
	if _, busy := s.reviewing.LoadOrStore(id, true); busy {
		return nil, store.ErrNotFound
	}
	defer s.reviewing.Delete(id)
	r, err := s.store.WaitingFile(ctx, q.ID, id)
	if err != nil {
		return nil, err
	}
	for {
		name, err := s.store.FreeName(ctx, by.UserID, q.FolderID, r.Name)
		if err != nil {
			return nil, err
		}
		f, err := s.store.AcceptReceived(ctx, r, by.UserID, q.FolderID, name)
		if !errors.Is(err, store.ErrNameTaken) {
			return f, err
		}
	}
}

// RejectReceived deletes files that wait for review, from their provider and
// then from UniDisk. failed is how many a provider didn't delete: those still
// wait. Those that were reviewed meanwhile are left out.
func (s *Service) RejectReceived(ctx context.Context, requestID int64, ids []int64) (rejected, failed int, err error) {
	ctx = context.WithoutCancel(ctx) // finish what was started
	run := s.newDeletion()
	defer run.refreshUsage()
	var objects []store.StoredObject
	for _, id := range ids {
		if _, busy := s.reviewing.LoadOrStore(id, true); busy {
			continue
		}
		defer s.reviewing.Delete(id)
		r, err := s.store.WaitingFile(ctx, requestID, id)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return 0, 0, err
		}
		objects = append(objects, store.StoredObject{FileID: r.ID, AccountID: r.AccountID, RemoteID: r.RemoteID})
	}
	for len(objects) > 0 {
		batch := objects[:min(deleteBatch, len(objects))]
		objects = objects[len(batch):]
		deleted := run.batch(ctx, batch)
		for _, o := range deleted {
			if err := s.store.ForgetReceived(ctx, o.FileID); err != nil {
				return rejected, failed, err
			}
			rejected++
		}
		failed += len(batch) - len(deleted)
	}
	return rejected, failed, nil
}

// ReceivedContent returns what a file that waits for review contains.
func (s *Service) ReceivedContent(r *store.ReceivedFile) *Content {
	return s.content(r.AccountID, r.RemoteID, r.SizeBytes, r.MimeType)
}
