package pool

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/unidisk/unidisk/internal/provider"
)

// ErrNoSessions is returned when a file can't be sent in chunks, but may still
// be in one request: its provider doesn't take any, and there's no room to
// collect them here.
var ErrNoSessions = errors.New("this file can't be uploaded in parts")

// spool collects the chunks of uploads to providers that only take a file as a
// whole, on UniDisk's own disk, up to max bytes for all of them.
type spool struct {
	dir string
	max int64
	mu  sync.Mutex
}

// UseSpool sets where such chunks are collected, and how much space they may
// take up; 0 turns it off.
func (s *Service) UseSpool(dir string, limit int64) { s.spool.dir, s.spool.max = dir, limit }

// spooled makes any provider a provider.ChunkUploader. The state is the name
// for the upload.
type spooled struct {
	provider.Provider
	spool *spool
	id    string
}

// keepFree is how much of the disk the spool leaves for everything else.
const keepFree = 512 << 20

func (s *spool) path(id string) string { return filepath.Join(s.dir, filepath.Base(id)) }

func (u spooled) StartUpload(_ context.Context, _ map[string]string, name string, size, chunk int64) (string, int64, error) {
	return name, chunk, u.spool.reserve(u.id, size)
}

// reserve makes a file of the size to come, which later uploads count. Files for
// upload requests get half of the space at most: anybody with a link can take
// it, and people who are signed in shouldn't have to wait for them.
func (s *spool) reserve(id string, size int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	limit, forRequest := s.max, strings.HasPrefix(id, requestPrefix)
	if forRequest {
		limit /= 2
	}
	if size > limit {
		return ErrNoSessions
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	taken, requests, toCome := size, size, size
	err := s.each(func(other string, info fs.FileInfo) {
		taken += info.Size()
		if strings.HasPrefix(other, requestPrefix) {
			requests += info.Size()
		}
		toCome += unwritten(info)
	})
	if err != nil {
		return err
	}
	if taken > s.max || forRequest && requests > limit {
		return ErrNoSessions
	}
	// The database is on the same disk.
	if free, ok := diskFree(s.dir); ok && toCome > free-keepFree {
		return ErrNoSessions
	}
	f, err := os.OpenFile(s.path(id), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	return errors.Join(f.Truncate(size), f.Close())
}

func (u spooled) SendChunk(ctx context.Context, creds map[string]string, name string, offset, size int64, chunk []byte) (string, string, error) {
	f, err := os.OpenFile(u.spool.path(u.id), os.O_RDWR, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return "", "", provider.UploadGone(err)
	}
	if err != nil {
		return "", "", err
	}
	defer func() { _ = f.Close() }()
	if _, err := f.WriteAt(chunk, offset); err != nil {
		return "", "", fmt.Errorf("collect upload: %w", err)
	}
	// The database is about to say that it's there, also after a power cut.
	if err := f.Sync(); err != nil {
		return "", "", fmt.Errorf("collect upload: %w", err)
	}
	if offset+int64(len(chunk)) < size {
		return name, "", f.Close()
	}
	if _, err := f.Seek(0, 0); err != nil {
		return "", "", err
	}
	id, err := u.Upload(ctx, creds, name, size, f)
	return "", id, err
}

func (u spooled) AbortUpload(context.Context, map[string]string, string) error {
	return u.spool.remove(u.id)
}

func (s *spool) remove(id string) error {
	err := os.Remove(s.path(id))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func (s *spool) each(do func(id string, info fs.FileInfo)) error {
	entries, err := os.ReadDir(s.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() {
			do(e.Name(), info)
		}
	}
	return nil
}

// clean removes what no upload needs any more. New files are left alone: their
// upload is recorded right after they are made.
func (s *spool) clean(needed func(id string) (bool, error), now time.Time) error {
	if s.dir == "" {
		return nil
	}
	var first error
	err := s.each(func(id string, info fs.FileInfo) {
		if now.Sub(info.ModTime()) < time.Hour {
			return
		}
		keep, err := needed(id)
		if err == nil && !keep {
			err = s.remove(id)
		}
		if err != nil && first == nil {
			first = err
		}
	})
	return errors.Join(err, first)
}
