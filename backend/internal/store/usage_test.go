package store

import "testing"

func TestFileType(t *testing.T) {
	for mime, want := range map[string]string{
		"image/png":                 "image",
		"image/svg+xml":             "image",
		"VIDEO/MP4":                 "video",
		"audio/mpeg":                "audio",
		"text/plain; charset=utf-8": "document",
		"application/pdf":           "document",
		"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet": "document",
		"application/json":         "document",
		"application/epub+zip":     "document",
		"application/zip":          "archive",
		"application/gzip":         "archive",
		"application/x-tar":        "archive",
		"application/octet-stream": "other",
		"":                         "other",
	} {
		if got := fileType(mime); got != want {
			t.Errorf("fileType(%q) = %s, want %s", mime, got, want)
		}
	}
}
