package provider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
)

// RangeReader is implemented by providers that can send part of an object.
type RangeReader interface {
	Provider
	// DownloadRange opens a streaming reader for length bytes from offset on,
	// both within an object that had size bytes when UniDisk last knew.
	// ErrContentChanged says that its size is another one by now. The caller
	// closes the reader.
	DownloadRange(ctx context.Context, creds map[string]string, remoteID string, offset, length, size int64) (io.ReadCloser, error)
}

// ErrContentChanged is returned when an object was changed outside UniDisk, so
// that a part of it might not belong to the content UniDisk knows.
var ErrContentChanged = errors.New("the file was changed at its storage provider")

// RangeHeader is the Range header asking for length bytes from offset on.
func RangeHeader(offset, length int64) string {
	return fmt.Sprintf("bytes=%d-%d", offset, offset+length-1)
}

// RangeBody returns the length bytes from offset on, out of the answer to a
// request with that RangeHeader. The answer may also hold the whole object:
// servers are free to ignore the header. It must have size bytes in all, as far
// as the answer says.
func RangeBody(resp *http.Response, offset, length, size int64) (io.ReadCloser, error) {
	switch resp.StatusCode {
	case http.StatusPartialContent:
		var from, to int64
		var total string
		if _, err := fmt.Sscanf(resp.Header.Get("Content-Range"), "bytes %d-%d/%s", &from, &to, &total); err != nil || from != offset {
			_ = resp.Body.Close()
			return nil, fmt.Errorf("unexpected content range %q", resp.Header.Get("Content-Range"))
		}
		if to < offset+length-1 || (total != "*" && total != strconv.FormatInt(size, 10)) {
			_ = resp.Body.Close()
			return nil, ErrContentChanged
		}
	case http.StatusRequestedRangeNotSatisfiable:
		_ = resp.Body.Close()
		return nil, ErrContentChanged
	case http.StatusOK:
		if resp.ContentLength > 0 && resp.ContentLength != size {
			_ = resp.Body.Close()
			return nil, ErrContentChanged
		}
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
