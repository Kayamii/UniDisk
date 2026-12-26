package provider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// RangeReader is implemented by providers that can send part of an object.
type RangeReader interface {
	Provider
	// DownloadRange opens a streaming reader for length bytes from offset on,
	// both within the object as UniDisk knows it. ErrContentChanged says that
	// the object is smaller by now. The caller closes the reader.
	DownloadRange(ctx context.Context, creds map[string]string, remoteID string, offset, length int64) (io.ReadCloser, error)
}

// ErrContentChanged is returned when an object no longer has the part asked
// for, because it was changed outside UniDisk.
var ErrContentChanged = errors.New("the file was changed at its storage provider")

// RangeHeader is the Range header asking for length bytes from offset on.
func RangeHeader(offset, length int64) string {
	return fmt.Sprintf("bytes=%d-%d", offset, offset+length-1)
}

// RangeBody returns the length bytes from offset on, out of the answer to a
// request with that RangeHeader. The answer may also hold the whole object:
// servers are free to ignore the header.
func RangeBody(resp *http.Response, offset, length int64) (io.ReadCloser, error) {
	switch resp.StatusCode {
	case http.StatusPartialContent:
		var from, to int64
		if _, err := fmt.Sscanf(strings.TrimSpace(resp.Header.Get("Content-Range")), "bytes %d-%d/", &from, &to); err != nil || from != offset {
			_ = resp.Body.Close()
			return nil, fmt.Errorf("unexpected content range %q", resp.Header.Get("Content-Range"))
		}
		if to < offset+length-1 {
			_ = resp.Body.Close()
			return nil, ErrContentChanged
		}
	case http.StatusRequestedRangeNotSatisfiable:
		_ = resp.Body.Close()
		return nil, ErrContentChanged
	case http.StatusOK:
		if _, err := io.CopyN(io.Discard, resp.Body, offset); err != nil {
			_ = resp.Body.Close()
			if errors.Is(err, io.EOF) {
				return nil, ErrContentChanged
			}
			return nil, err
		}
	default:
		_ = resp.Body.Close()
		return nil, fmt.Errorf("unexpected answer to a range request: %s", resp.Status)
	}
	return struct {
		io.Reader
		io.Closer
	}{io.LimitReader(resp.Body, length), resp.Body}, nil
}
