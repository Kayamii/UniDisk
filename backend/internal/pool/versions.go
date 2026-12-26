package pool

import (
	"context"
	"errors"
	"io"
	"log"
	"time"

	"github.com/unidisk/unidisk/internal/store"
)

// Older versions of files; see store/versions.go. Each is an object of its own
// at a provider, like the file it was, so this works the same on all of them.

// Replace streams new content into a file. What it had becomes a version.
func (s *Service) Replace(ctx context.Context, by store.Caller, f *store.File, size int64, mimeType string, r io.Reader) (*store.File, error) {
	return s.upload(ctx, f.Name, size, mimeType, r, func(c store.FileContent) (*store.File, error) {
		return s.store.ReplaceContent(ctx, by, f.ID, c, time.Now(), s.isDeleting)
	})
}

// UploadOver is Upload for a name that may be taken, also only once the bytes
// are sent. With replace, they become that file's new content (replaced is
// true then), else the file gets a free name.
func (s *Service) UploadOver(ctx context.Context, by store.Caller, parentID *int64, name string, size int64, mimeType string, replace bool, r io.Reader) (f *store.File, replaced bool, err error) {
	f, err = s.upload(ctx, name, size, mimeType, r, func(c store.FileContent) (f *store.File, err error) {
		f, replaced, err = s.recordOver(ctx, by, parentID, name, replace, c)
		return f, err
	})
	return f, replaced, err
}

func (s *Service) recordOver(ctx context.Context, by store.Caller, parentID *int64, name string, replace bool, c store.FileContent) (f *store.File, replaced bool, err error) {
	for {
		try := name
		taken, err := s.store.NameConflicts(ctx, by.UserID, parentID, []string{name})
		if err != nil {
			return nil, false, err
		}
		if len(taken) > 0 && replace && !taken[0].IsDir {
			f, err := s.store.ReplaceContent(ctx, by, taken[0].ID, c, time.Now(), s.isDeleting)
			if errors.Is(err, store.ErrNotFound) {
				continue // deleted just now
			}
			return f, err == nil, err
		}
		if !replace {
			if try, err = s.store.FreeName(ctx, by.UserID, parentID, name); err != nil {
				return nil, false, err
			}
		}
		f, err := s.createUploaded(ctx, by.UserID, parentID, try, c)
		// Taken since the look above: look again, unless it's by a folder.
		if errors.Is(err, store.ErrNameTaken) && (!replace || len(taken) == 0) {
			continue
		}
		return f, false, err
	}
}

// RestoreVersion brings an older version of a file back; see
// store.RestoreVersion.
func (s *Service) RestoreVersion(ctx context.Context, by store.Caller, fileID, version int64) (*store.File, error) {
	return s.store.RestoreVersion(ctx, by, fileID, version, time.Now(), s.isDeleting, func(id int64) bool {
		_, busy := s.deletingVersions.Load(id)
		return busy
	})
}

// VersionContent returns what an older version of a file contained.
func (s *Service) VersionContent(ctx context.Context, fileID, version int64) (*Content, error) {
	v, err := s.store.VersionByID(ctx, fileID, version)
	if err != nil {
		return nil, err
	}
	return s.content(v.AccountID, v.RemoteID, v.SizeBytes, v.MimeType), nil
}

// DeleteVersion deletes an older version of a file for good.
func (s *Service) DeleteVersion(ctx context.Context, fileID, version int64) error {
	v, err := s.store.VersionByID(ctx, fileID, version)
	if err != nil {
		return err
	}
	if _, busy := s.deletingVersions.Load(version); busy {
		return ErrDeleting
	}
	deleted, err := s.deleteVersions(ctx, []store.StoredObject{{FileID: fileID, AccountID: v.AccountID, RemoteID: v.RemoteID, VersionID: v.ID}})
	if err == nil && deleted == 0 {
		return store.ErrNotFound // restored, or deleted by someone else, just now
	}
	return err
}

// deleteVersions deletes versions from their providers and then from UniDisk,
// and returns how many; those restored or being deleted meanwhile are left out.
// What a provider won't delete is kept and counted in the *DeleteError. It
// stops between two batches when ctx ends.
func (s *Service) deleteVersions(ctx context.Context, versions []store.StoredObject) (deleted int, err error) {
	run := s.newDeletion()
	defer run.refreshUsage()
	sum := &DeleteError{Total: len(versions)}
	for len(versions) > 0 {
		if err := ctx.Err(); err != nil {
			return deleted, err
		}
		batch := versions[:min(deleteBatch, len(versions))]
		versions = versions[len(batch):]
		done, failed, err := run.versions(context.WithoutCancel(ctx), batch)
		if err != nil {
			return deleted, err
		}
		deleted += done
		sum.Failed += failed
	}
	if sum.Failed > 0 {
		return deleted, sum
	}
	return deleted, nil
}

func (d *deletion) versions(ctx context.Context, batch []store.StoredObject) (done, failed int, err error) {
	var ids []int64
	for _, v := range batch {
		if _, busy := d.deletingVersions.LoadOrStore(v.VersionID, true); !busy {
			defer d.deletingVersions.Delete(v.VersionID)
			ids = append(ids, v.VersionID)
		}
	}
	// Only now that nobody can bring them back: one that was is the file's
	// current content.
	left, err := d.store.VersionsLeft(ctx, ids)
	if err != nil {
		return 0, 0, err
	}
	mine := make([]store.StoredObject, 0, len(ids))
	for _, v := range batch {
		if left[v.VersionID] {
			mine = append(mine, v)
			delete(left, v.VersionID)
		}
	}
	deleted := d.batch(ctx, mine)
	return len(deleted), len(mine) - len(deleted), d.store.Forget(ctx, deleted)
}

// pruneVersions deletes the versions that the settings say not to keep.
func (s *Service) pruneVersions(ctx context.Context, now time.Time) {
	versions, err := s.store.ExcessVersions(ctx, now)
	if err != nil {
		log.Printf("file versions: list what not to keep: %v", err)
		return
	}
	if len(versions) == 0 {
		return
	}
	deleted, err := s.deleteVersions(ctx, versions)
	var failed *DeleteError
	switch {
	case errors.As(err, &failed):
		log.Printf("file versions: %d of %d older versions could not be deleted from their provider; trying again in an hour", failed.Failed, failed.Total)
	case err != nil:
		if ctx.Err() == nil {
			log.Printf("file versions: %v; trying again in an hour", err)
		}
	default:
		log.Printf("file versions: deleted %d older versions", deleted)
	}
}
