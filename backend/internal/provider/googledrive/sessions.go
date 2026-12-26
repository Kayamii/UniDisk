package googledrive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/unidisk/unidisk/internal/provider"
	"golang.org/x/oauth2"
)

// Resumable uploads. The Drive library has them too, but only for one reader
// that it reads to the end; UniDisk's chunks come in requests of their own.

const uploadStart = "https://www.googleapis.com/upload/drive/v3/files?uploadType=resumable&fields=id"

// chunkUnit is what chunks have to be a multiple of; tests make it smaller.
var chunkUnit int64 = 256 << 10

func (p *Provider) uploadClient(ctx context.Context, creds map[string]string) (*http.Client, error) {
	cfg := p.oauthConfig(creds, "")
	if cfg.ClientID == "" || cfg.ClientSecret == "" || creds["refresh_token"] == "" {
		return nil, fmt.Errorf("missing google drive credentials")
	}
	c := *cfg.Client(ctx, &oauth2.Token{RefreshToken: creds["refresh_token"]})
	// 308 means "go on" here, not a redirect.
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c, nil
}

// StartUpload implements provider.ChunkUploader. The state is the session's
// address.
func (p *Provider) StartUpload(ctx context.Context, creds map[string]string, name string, size, chunk int64) (string, int64, error) {
	c, err := p.uploadClient(ctx, creds)
	if err != nil {
		return "", 0, err
	}
	meta, _ := json.Marshal(map[string]string{"name": name})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, uploadStart, bytes.NewReader(meta))
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Content-Type", "application/json; charset=UTF-8")
	req.Header.Set("X-Upload-Content-Length", strconv.FormatInt(size, 10))
	resp, err := c.Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("start google drive upload: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		return "", 0, fmt.Errorf("start google drive upload: %w", provider.ResponseError(resp))
	}
	// The address gets the account's bearer token: only accept Google's own.
	session := resp.Header.Get("Location")
	if u, err := url.Parse(session); err != nil || u.Scheme != "https" || !strings.HasSuffix(u.Host, ".googleapis.com") {
		return "", 0, fmt.Errorf("google drive returned an invalid upload address")
	}
	return session, provider.RoundUp(chunk, chunkUnit), nil
}

// SendChunk implements provider.ChunkUploader. Drive may keep only the first
// part of a chunk, so the rest is sent again from where it says it is.
func (p *Provider) SendChunk(ctx context.Context, creds map[string]string, session string, offset, size int64, chunk []byte) (string, string, error) {
	c, err := p.uploadClient(ctx, creds)
	if err != nil {
		return "", "", err
	}
	end := offset + int64(len(chunk))
	at := offset // what Drive has so far
	var id string
	// take notes how far Drive says it is, and tells whether the chunk is stored.
	take := func(next int64, done string) (bool, error) {
		if done != "" {
			id = done
			return true, nil
		}
		if next < offset || next > end {
			return false, fmt.Errorf("the upload is at byte %d, not %d", next, offset)
		}
		at = next
		return next == end && end < size, nil
	}
	send := func() error {
		for {
			next, done, err := putChunk(ctx, c, session, fmt.Sprintf("bytes %d-%d/%d", at, end-1, size), chunk[at-offset:])
			if err != nil {
				return err
			}
			before := at
			if stored, err := take(next, done); stored || err != nil {
				return err
			}
			if at <= before {
				return &provider.StatusError{Code: http.StatusServiceUnavailable, Status: "no progress"} // ask again later
			}
		}
	}
	ask := func() (bool, error) {
		next, done, err := putChunk(ctx, c, session, fmt.Sprintf("bytes */%d", size), nil)
		if err != nil {
			return false, err
		}
		return take(next, done)
	}
	err = provider.RetryChunk(ctx, send, ask)
	// A chunk whose earlier answer got lost isn't expected again.
	var se *provider.StatusError
	if errors.As(err, &se) && (se.Code == http.StatusBadRequest || se.Code == http.StatusRequestedRangeNotSatisfiable) {
		if stored, aerr := ask(); aerr == nil && stored {
			err = nil
		}
	}
	if err != nil {
		if errors.As(err, &se) && (se.Code == http.StatusNotFound || se.Code == http.StatusGone) {
			err = provider.UploadGone(err)
		}
		return "", "", fmt.Errorf("upload to google drive at byte %d of %d: %w", offset, size, err)
	}
	return session, id, nil
}

// putChunk sends one request of a session. It returns how many bytes Drive has
// now, or the file's id if that's all of them.
func putChunk(ctx context.Context, c *http.Client, session, contentRange string, chunk []byte) (int64, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, session, bytes.NewReader(chunk))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Content-Range", contentRange)
	resp, err := c.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusPermanentRedirect:
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		got := resp.Header.Get("Range") // "bytes=0-42"; none: nothing yet
		if got == "" {
			return 0, "", nil
		}
		last, err := strconv.ParseInt(strings.TrimPrefix(got, "bytes=0-"), 10, 64)
		if err != nil {
			return 0, "", fmt.Errorf("unexpected range %q", got)
		}
		return last + 1, "", nil
	case resp.StatusCode/100 != 2:
		return 0, "", provider.ResponseError(resp)
	}
	var f struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&f); err != nil {
		return 0, "", err
	}
	if f.ID == "" {
		return 0, "", errors.New("google drive returned no file id")
	}
	return 0, f.ID, nil
}

// AbortUpload implements provider.ChunkUploader. Drive answers 499 for an
// upload it has cancelled; one that's left alone is gone after a week.
func (p *Provider) AbortUpload(ctx context.Context, creds map[string]string, session string) error {
	c, err := p.uploadClient(ctx, creds)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, session, nil)
	if err != nil {
		return err
	}
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("abort google drive upload: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK, http.StatusNoContent, http.StatusNotFound, http.StatusGone, 499:
		return nil
	}
	return fmt.Errorf("abort google drive upload: %w", provider.ResponseError(resp))
}
