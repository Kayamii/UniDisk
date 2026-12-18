package provider

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestReadChunk(t *testing.T) {
	buf := make([]byte, 4)
	for _, tc := range []struct {
		in   string
		n    int
		eof  bool
		desc string
	}{
		{"ab", 2, true, "short"},
		{"", 0, true, "empty"},
		{"abcd", 4, false, "exactly full (more may follow)"},
		{"abcdef", 4, false, "longer"},
	} {
		n, eof, err := ReadChunk(strings.NewReader(tc.in), buf)
		if err != nil || n != tc.n || eof != tc.eof {
			t.Errorf("%s: n=%d eof=%v err=%v", tc.desc, n, eof, err)
		}
	}
	if _, _, err := ReadChunk(io.MultiReader(strings.NewReader("a"), errReader{}), buf); err == nil {
		t.Error("a read error was swallowed")
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("boom") }

func TestRetryChunk(t *testing.T) {
	old := ChunkBackoff
	ChunkBackoff = func(int) time.Duration { return 0 }
	defer func() { ChunkBackoff = old }()
	ctx := context.Background()

	calls := 0
	err := RetryChunk(ctx, func() error {
		calls++
		if calls < 3 {
			return &StatusError{Code: 503}
		}
		return nil
	}, nil)
	if err != nil || calls != 3 {
		t.Fatalf("transient: err=%v calls=%d", err, calls)
	}

	calls = 0
	err = RetryChunk(ctx, func() error { calls++; return &StatusError{Code: 400} }, nil)
	if err == nil || calls != 1 {
		t.Fatalf("400 must not be retried: err=%v calls=%d", err, calls)
	}

	calls = 0
	err = RetryChunk(ctx, func() error { calls++; return &StatusError{Code: 429} }, nil)
	if err == nil || calls != ChunkAttempts {
		t.Fatalf("persistent 429: err=%v calls=%d", err, calls)
	}

	calls = 0
	err = RetryChunk(ctx, func() error { calls++; return &StatusError{Code: 500} },
		func() (bool, error) { return true, nil })
	if err != nil || calls != 1 {
		t.Fatalf("progress check says stored: err=%v calls=%d", err, calls)
	}
}

func TestASCIIJSON(t *testing.T) {
	in, _ := json.Marshal(map[string]string{"path": "/résumé 📄 \"q\"\x7f.pdf"})
	out := ASCIIJSON(in)
	for _, c := range out {
		if c > 126 {
			t.Fatalf("non-ASCII left in %q", out)
		}
	}
	var back map[string]string
	if err := json.Unmarshal([]byte(out), &back); err != nil || back["path"] != "/résumé 📄 \"q\"\x7f.pdf" {
		t.Fatalf("round trip = %q (%v)", back["path"], err)
	}
}
