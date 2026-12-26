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
func (s *Service) Replace(ctx context.Context, by int64, f *store.File, size int64, mimeType string, r io.Reader) (*store.File, error) {
	return s.upload(ctx, f.Name, size, mimeType, r, func(c store.FileContent) (*store.File, error) {
		return s.store.ReplaceContent(ctx, f.ID, by, c, time.Now(), s.isDeleting)
	})
}

// RestoreVersion brings an older version of a file back; see
// store.RestoreVersion.
func (s *Service) RestoreVersion(ctx context.Context, fileID, version int64) (*store.File, error) {
	return s.store.RestoreVersion(ctx, fileID, version, time.Now(), s.isDeleting, func(id int64) bool {
		_, busy := s.deletingVersions.Load(id)
		return busy
	})
}

// DownloadVersion opens an older version of a file. The caller closes it.
func (s *Service) DownloadVersion(ctx context.Context, fileID, version int64) (*store.Version, io.ReadCloser, error) {
	v, err := s.store.VersionByID(ctx, fileID, version)
	if err != nil {
		return nil, nil, err
	}
	rc, err := s.open(ctx, v.AccountID, v.RemoteID)
	return v, rc, err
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
	return s.deleteVersions(ctx, []store.StoredObject{{FileID: fileID, AccountID: v.AccountID, RemoteID: v.RemoteID, VersionID: v.ID}})
}

// deleteVersions deletes versions from their providers and then from UniDisk.
// What a provider won't delete is kept and counted in the *DeleteError. It
// stops between two batches when ctx ends.
func (s *Service) deleteVersions(ctx context.Context, versions []store.StoredObject) error {
	run := s.newDeletion()
	defer run.refreshUsage()
	sum := &DeleteError{Total: len(versions)}
	for len(versions) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		batch := versions[:min(deleteBatch, len(versions))]
		versions = versions[len(batch):]
		failed, err := run.versions(context.WithoutCancel(ctx), batch)
		if err != nil {
			return err
		}
		sum.Failed += failed
	}
	if sum.Failed > 0 {
		return sum
	}
	return nil
}

func (d *deletion) versions(ctx context.Context, batch []store.StoredObject) (failed int, err error) {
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
		return 0, err
	}
	mine := make([]store.StoredObject, 0, len(ids))
	for _, v := range batch {
		if left[v.VersionID] {
			mine = append(mine, v)
			delete(left, v.VersionID)
		}
	}
	deleted := d.batch(ctx, mine)
	return len(mine) - len(deleted), d.store.Forget(ctx, deleted)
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
	err = s.deleteVersions(ctx, versions)
	var failed *DeleteError
	switch {
	case errors.As(err, &failed):
		log.Printf("file versions: %d of %d older versions could not be deleted from their provider; trying again in an hour", failed.Failed, failed.Total)
	case err != nil:
		if ctx.Err() == nil {
			log.Printf("file versions: %v; trying again in an hour", err)
		}
	default:
		log.Printf("file versions: deleted %d older versions", len(versions))
	}
}
