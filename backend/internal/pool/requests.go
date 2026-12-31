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

// startWithin is how soon the first part of a file has to come. Until then it
// holds a place, and room in the spool, for nothing.
const startWithin = time.Hour

// requestPrefix marks the ids of uploads for requests, for the spool.
const requestPrefix = "request-"

// resume finds an upload that a client began before, but may not know of: the
// answer got lost.
func (s *Service) resume(ctx context.Context, u *store.UploadSession, now time.Time) (bool, error) {
	if u.ClientKey == "" {
		return false, nil
	}
	begun, err := s.store.UploadByKey(ctx, *u.RequestID, u.ClientKey, now)
	if errors.Is(err, store.ErrNotFound) || err == nil && (begun.Name != u.Name || begun.SizeBytes != u.SizeBytes) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	*u = *begun
	return true, nil
}

// CloseRequest closes an upload request for good, and frees what unfinished
// files take up.
func (s *Service) CloseRequest(ctx context.Context, id int64) error {
	if err := s.store.RevokeUploadRequest(ctx, id); err != nil {
		return err
	}
	ctx = context.WithoutCancel(ctx)
	uploads, err := s.store.UploadsFor(ctx, id)
	if err != nil {
		log.Printf("upload request %d: list its uploads: %v", id, err) // clean_uploads does it
		return nil
	}
	s.uploads.Add(1)
	go func() {
		defer s.uploads.Done()
		ctx, cancel := context.WithTimeout(ctx, chunkTimeout)
		defer cancel()
		for _, u := range uploads {
			if ctx.Err() != nil {
				return
			}
			s.abortCancelled(ctx, u)
		}
	}()
	return nil
}

// roomFor checks whether a request still takes a file, before a provider hears
// of it. CreateUpload makes sure of it.
func (s *Service) roomFor(ctx context.Context, u *store.UploadSession, now time.Time) error {
	places, unfinished, err := s.store.RequestPlaces(ctx, *u.RequestID, u.Visitor, now)
	switch {
	case err != nil:
		return err
	case unfinished >= store.MaxUnfinishedPerVisitor:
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
		objects = append(objects, store.StoredObject{FileID: r.ID, AccountID: r.AccountID, RemoteID: r.RemoteID, Received: true})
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
	return s.content(store.Stored{AccountID: r.AccountID, RemoteID: r.RemoteID, SizeBytes: r.SizeBytes, StoredAs: r.SizeBytes}, r.MimeType)
}
