package provider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/oauth2"
)

// Helpers for chunked ("upload session") uploads. Providers whose
// single-request upload has a size limit (OneDrive, Dropbox, Box) switch to
// their session API above a threshold, holding at most one chunk in memory.

// ReadChunk fills buf from r. It returns the number of bytes read and
// whether r is exhausted (fewer than len(buf) bytes were available, or r
// ended exactly at the buffer's end and a further read returned nothing).
// eof=false means buf is full and more data may follow.
func ReadChunk(r io.Reader, buf []byte) (n int, eof bool, err error) {
	n, err = io.ReadFull(r, buf)
	switch {
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return n, true, nil
	case err != nil:
		return n, false, err
	}
	return n, false, nil
}

// ChunkAttempts is how many times one chunk is sent before giving up.
const ChunkAttempts = 4

// ChunkBackoff is the delay before retry attempt n (1-based). Tests
// replace it to run instantly.
var ChunkBackoff = func(n int) time.Duration { return time.Duration(n*n) * time.Second }

// Retryable reports whether a chunk request that failed with err is worth
// repeating: network errors, HTTP 429 and 5xx. Anything else (4xx: bad
// credentials, quota, conflicts) fails at once.
func Retryable(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var se *StatusError
	if errors.As(err, &se) {
		return se.Code == http.StatusTooManyRequests || se.Code >= 500
	}
	var ne net.Error
	return errors.As(err, &ne) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF)
}

// RetryChunk runs send until it succeeds, fails with a non-retryable error,
// or ChunkAttempts is reached. before is called ahead of every retry (not
// the first attempt) so the caller can ask the provider how far it got; it
// may return done=true when the chunk turns out to be stored already.
func RetryChunk(ctx context.Context, send func() error, before func() (done bool, err error)) error {
	var err error
	for attempt := 1; attempt <= ChunkAttempts; attempt++ {
		if attempt > 1 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(ChunkBackoff(attempt - 1)):
			}
			if before != nil {
				done, berr := before()
				if berr != nil {
					return fmt.Errorf("%w (and checking upload progress failed: %v)", err, berr)
				}
				if done {
					return nil
				}
			}
		}
		if err = send(); err == nil || !Retryable(err) {
			return err
		}
	}
	return err
}

// PlainClient is an HTTP client without credentials, for pre-authenticated
// upload URLs (sending the account's bearer token there would leak it).
// It honours a client injected with oauth2.HTTPClient, as tests do.
func PlainClient(ctx context.Context) *http.Client {
	if c, ok := ctx.Value(oauth2.HTTPClient).(*http.Client); ok && c != nil {
		return c
	}
	return http.DefaultClient
}

// ResponseError reads a non-2xx response into a *StatusError (body capped).
func ResponseError(resp *http.Response) *StatusError {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	se := &StatusError{Code: resp.StatusCode, Status: resp.Status, Body: string(body)}
	if secs, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && secs > 0 {
		se.RetryAfter = time.Duration(secs) * time.Second
	}
	return se
}

// ASCIIJSON escapes every non-ASCII character (and DEL, 0x7F) in a JSON
// document as \uXXXX, for APIs that carry JSON in an HTTP header
// (Dropbox-API-Arg), where only printable ASCII is allowed.
func ASCIIJSON(b []byte) string {
	var sb strings.Builder
	for len(b) > 0 {
		r, size := utf8.DecodeRune(b)
		b = b[size:]
		switch {
		case r < 0x7F:
			sb.WriteRune(r)
		case r > 0xFFFF:
			r -= 0x10000
			fmt.Fprintf(&sb, `\u%04x\u%04x`, 0xD800+(r>>10), 0xDC00+(r&0x3FF))
		default:
			fmt.Fprintf(&sb, `\u%04x`, r)
		}
	}
	return sb.String()
}

// LogPossibleOrphan records that the final request of a chunked upload
// failed in a way that leaves it unknown whether the provider stored the
// file (e.g. its response was lost). The upload is reported as failed; the
// file may still exist in the account without a UniDisk entry. It is not
// looked up by name, because a name conflict may have renamed it and the
// lookup could pick an unrelated file.
func LogPossibleOrphan(providerName, fileName string, err error) {
	log.Printf("%s: the final request for %q failed (%v); the provider may still have stored the file "+
		"(possibly renamed), which UniDisk did not record — check the account root", providerName, fileName, err)
}
