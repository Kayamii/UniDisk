package provider

import (
	"context"
	"errors"
	"mime"
	"path"
	"strings"
	"time"
)

// RemoteItem describes one object found in a provider account. Everything in
// it comes from the provider and must be treated as untrusted input.
type RemoteItem struct {
	// ID is the provider's stable reference for the object: what Download
	// takes for a file, and what ListFolder takes for a folder. For files it
	// must equal the remote id Upload returns, so that objects uploaded
	// through UniDisk are recognised and not indexed twice.
	ID         string
	Name       string
	IsDir      bool
	Size       int64
	MimeType   string    // "" if the provider does not report one
	CreatedAt  time.Time // zero if unknown
	ModifiedAt time.Time // zero if unknown
	// Downloadable is false for objects that have no byte content to stream
	// (e.g. native Google Docs, OneNote notebooks).
	Downloadable bool
}

// Lister is implemented by providers that can enumerate the content already
// present in an account. Implementations must be strictly read-only: they
// may only call the provider's metadata/listing APIs.
type Lister interface {
	// ListFolder returns one page of the direct children of folderID ("" is
	// the account's root). pageToken "" requests the first page; a non-empty
	// next token means more pages follow. Tokens are opaque and may be
	// persisted to resume an interrupted listing.
	ListFolder(ctx context.Context, creds map[string]string, folderID, pageToken string) (items []RemoteItem, next string, err error)
}

// ErrFolderNotFound is returned by ListFolder when the folder no longer
// exists in the provider (e.g. it was deleted while a scan was running).
var ErrFolderNotFound = errors.New("folder not found in provider")

// commonMimeTypes covers frequent extensions so detection doesn't depend on
// the OS mime database (the slim runtime image lacks entries for some, e.g.
// .txt). mime.TypeByExtension is consulted first; this is the fallback.
var commonMimeTypes = map[string]string{
	".txt": "text/plain", ".md": "text/markdown", ".csv": "text/csv",
	".log": "text/plain", ".html": "text/html", ".css": "text/css",
	".js": "text/javascript", ".json": "application/json", ".xml": "application/xml",
	".pdf": "application/pdf", ".zip": "application/zip", ".gz": "application/gzip",
	".tar": "application/x-tar", ".png": "image/png", ".jpg": "image/jpeg",
	".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp",
	".svg": "image/svg+xml", ".mp4": "video/mp4", ".webm": "video/webm",
	".mp3": "audio/mpeg", ".wav": "audio/wav", ".doc": "application/msword",
	".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".xls":  "application/vnd.ms-excel",
	".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
}

// MimeByExtension returns the MIME type for a filename's extension, or "" if
// unknown. The charset suffix (e.g. "; charset=utf-8") is stripped.
func MimeByExtension(name string) string {
	ext := strings.ToLower(path.Ext(name))
	if ext == "" {
		return ""
	}
	if t := mime.TypeByExtension(ext); t != "" {
		if i := strings.IndexByte(t, ';'); i >= 0 {
			t = strings.TrimSpace(t[:i])
		}
		return t
	}
	return commonMimeTypes[ext] // "" if not found
}

// StatusError is a non-2xx HTTP response from a provider API. Its message
// is "<status>: <body>", as the providers' errors have always read.
type StatusError struct {
	RetryAfter time.Duration // from the Retry-After header, if it was in seconds
	Code       int
	Status     string
	Body       string
}

func (e *StatusError) Error() string { return e.Status + ": " + e.Body }

// IsNotFound reports whether err is (or wraps) an HTTP 404 from a provider.
func IsNotFound(err error) bool {
	var se *StatusError
	return errors.As(err, &se) && se.Code == 404
}
