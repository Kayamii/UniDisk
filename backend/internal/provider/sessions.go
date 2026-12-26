package provider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"
)

// ChunkUploader is optionally implemented by providers that take a file in
// chunks over several requests, in order. UniDisk keeps the state between two
// of them, so an upload can go on after a dropped connection or a restart.
type ChunkUploader interface {
	Provider
	// StartUpload begins an upload of size bytes. Every chunk has to be
	// chunkSize long, which is chunk or what the provider wants instead, except
	// for the last one. The state is secret: it can be enough to write to the
	// account.
	StartUpload(ctx context.Context, creds map[string]string, name string, size, chunk int64) (state string, chunkSize int64, err error)
	// SendChunk stores the chunk at offset and returns the state for the next
	// one, or the object's id after the last one. If it fails, or its answer
	// gets lost, the same chunk can be sent again with the same state.
	// ErrUploadGone says that the upload can't go on.
	SendChunk(ctx context.Context, creds map[string]string, state string, offset, size int64, chunk []byte) (next, remoteID string, err error)
	// AbortUpload gives up an upload and frees what it takes up. One that no
	// longer exists is not an error.
	AbortUpload(ctx context.Context, creds map[string]string, state string) error
}

// ErrUploadGone is returned for an upload that its provider no longer knows,
// for example because it took too long.
var ErrUploadGone = errors.New("the storage provider no longer has this upload")

// ErrTooLarge is returned by StartUpload for a size that it can't take.
var ErrTooLarge = errors.New("the file is too large for this storage provider")

// UploadGone wraps err in ErrUploadGone.
func UploadGone(err error) error { return fmt.Errorf("%w: %w", ErrUploadGone, err) }

// SendAll uploads r, which has size bytes, in chunks. It holds one in memory.
func SendAll(ctx context.Context, u ChunkUploader, creds map[string]string, name string, size, chunk int64, r io.Reader) (remoteID string, err error) {
	state, chunk, err := u.StartUpload(ctx, creds, name, size, chunk)
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil { // so that it doesn't take up space until it expires
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			defer cancel()
			_ = u.AbortUpload(ctx, creds, state)
		}
	}()
	buf := make([]byte, min(chunk, size))
	for offset := int64(0); offset < size; {
		part := buf[:min(chunk, size-offset)]
		if _, err := io.ReadFull(r, part); err != nil {
			return "", fmt.Errorf("read upload body at byte %d of %d: %w", offset, size, err)
		}
		next, id, err := u.SendChunk(ctx, creds, state, offset, size, part)
		offset += int64(len(part))
		if err != nil {
			if offset == size && ctx.Err() == nil {
				LogPossibleOrphan(u.Name(), name, err)
			}
			return "", err
		}
		state, remoteID = next, id
	}
	if remoteID == "" {
		return "", fmt.Errorf("%s returned no id for the uploaded file", u.Name())
	}
	return remoteID, nil
}

// RoundUp returns the lowest multiple of unit that is at least n.
func RoundUp(n, unit int64) int64 { return (n + unit - 1) / unit * unit }
