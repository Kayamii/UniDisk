package provider

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestRangeBody(t *testing.T) {
	const all = "0123456789"
	for _, c := range []struct {
		name         string
		status       int
		contentRange string
		body         string
		want         string
		err          error // nil with want "": any error
	}{
		{"the part", 206, "bytes 2-5/10", "2345", "2345", nil},
		{"no total", 206, "bytes 2-5/*", "2345", "2345", nil},
		{"more than asked for", 206, "bytes 2-9/10", "23456789", "2345", nil},
		{"range ignored", 200, "", all, "2345", nil},
		{"smaller now", 206, "bytes 2-3/4", "23", "", ErrContentChanged},
		{"larger now", 206, "bytes 2-5/11", "2345", "", ErrContentChanged},
		{"ends before", 416, "bytes */1", "", "", ErrContentChanged},
		{"range ignored, ends before", 200, "", "0", "", ErrContentChanged},
		{"another part", 206, "bytes 0-3/10", "0123", "", nil},
		{"no range", 206, "", "2345", "", nil},
		{"failed", 503, "", "", "", nil},
	} {
		closed := false
		resp := &http.Response{StatusCode: c.status, Header: http.Header{"Content-Range": {c.contentRange}},
			Body: struct {
				io.Reader
				io.Closer
			}{strings.NewReader(c.body), closer(func() { closed = true })}}
		rc, err := RangeBody(resp, 2, 4, 10)
		if c.want == "" {
			if err == nil || (c.err != nil && !errors.Is(err, c.err)) || !closed {
				t.Errorf("%s: err %v, closed %v; want an error (%v) and the body closed", c.name, err, closed, c.err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		b, _ := io.ReadAll(rc)
		_ = rc.Close()
		if string(b) != c.want || !closed {
			t.Errorf("%s: %q, closed %v; want %q", c.name, b, closed, c.want)
		}
	}
}

type closer func()

func (c closer) Close() error { c(); return nil }
