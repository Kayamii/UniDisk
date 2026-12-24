package store

import (
	"path/filepath"
	"testing"
)

func TestFileType(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "unidisk.db"))
	if err != nil {
		st = nil // no sqlite here; CI requires it
	} else {
		defer func() { _ = st.Close() }()
	}
	for mime, want := range map[string]string{
		"image/png":                 "image",
		"image/svg+xml":             "image",
		"VIDEO/MP4":                 "video",
		"audio/mpeg":                "audio",
		"text/plain; charset=utf-8": "document",
		"application/pdf":           "document",
		"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet": "document",
		"application/json":                     "document",
		"application/epub+zip":                 "document",
		"application/zip":                      "archive",
		"application/gzip":                     "archive",
		"application/x-tar":                    "archive",
		"application/octet-stream":             "other",
		"application/octet-stream; name=a.zip": "other",
		"application/pdf; note=x/zip":          "document",
		"":                                     "other",
	} {
		if got := fileType(mime); got != want {
			t.Errorf("fileType(%q) = %s, want %s", mime, got, want)
		}
		if st == nil {
			continue
		}
		// Search sorts them the same way.
		var got string
		if err := st.db.QueryRow(`SELECT `+fileTypeSQL+` FROM (SELECT ? AS mime_type)`, mime).Scan(&got); err != nil || got != want {
			t.Errorf("fileTypeSQL of %q = %s, want %s (%v)", mime, got, want, err)
		}
	}
}
