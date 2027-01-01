package zst

import (
	"bytes"
	"errors"
	"io"
	"math/rand/v2"
	"testing"

	"github.com/klauspost/compress/zstd"
)

func content(size int) []byte {
	r := rand.New(rand.NewPCG(1, uint64(size)))
	b := make([]byte, size)
	for i := range b {
		b[i] = "abcdefgh"[r.IntN(8)]
	}
	return b
}

func compress(t *testing.T, b []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	w, err := NewWriter(&out)
	if err != nil {
		t.Fatal(err)
	}
	// In pieces that don't match the frames.
	if _, err := io.CopyBuffer(struct{ io.Writer }{w}, struct{ io.Reader }{bytes.NewReader(b)}, make([]byte, 77_777)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if w.Written() != int64(out.Len()) {
		t.Errorf("says it wrote %d of %d", w.Written(), out.Len())
	}
	return out.Bytes()
}

func body(b []byte) io.ReadCloser { return io.NopCloser(bytes.NewReader(b)) }

func readAll(t *testing.T, r io.ReadCloser, err error) ([]byte, error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	return io.ReadAll(r)
}

func table(stored []byte, size int) (*Table, error) {
	return ReadTable(bytes.NewReader(stored[int64(len(stored))-TableSize(int64(size)):]), int64(size), int64(len(stored)))
}

func TestRoundTrip(t *testing.T) {
	for _, size := range []int{1, 1000, FrameSize - 1, FrameSize, FrameSize + 1, 3*FrameSize + 12345} {
		b := content(size)
		stored := compress(t, b)
		r, err := NewReader(body(stored), int64(size))
		if got, err := readAll(t, r, err); err != nil || !bytes.Equal(got, b) {
			t.Fatalf("%d bytes: got %d, %v", size, len(got), err)
		}
		// Any other program can read it.
		dec, _ := zstd.NewReader(nil)
		if got, err := dec.DecodeAll(stored, nil); err != nil || !bytes.Equal(got, b) {
			t.Errorf("%d bytes: a plain decoder: %v", size, err)
		}
		dec.Close()
		tab, err := table(stored, size)
		if err != nil {
			t.Fatal(err)
		}
		for _, part := range [][2]int{{0, 1}, {0, size}, {size - 1, 1}, {size / 2, size - size/2}, {min(FrameSize-1, size-1), min(2, size-min(FrameSize-1, size-1))}} {
			from, n := tab.Frames(int64(part[0]), int64(part[1]))
			r, err := NewRangeReader(body(stored[from:from+n]), int64(part[0]), int64(part[1]))
			if got, err := readAll(t, r, err); err != nil || !bytes.Equal(got, b[part[0]:part[0]+part[1]]) {
				t.Errorf("%d bytes, part %v: got %d, %v", size, part, len(got), err)
			}
		}
	}
}

func TestRangeReadsOnlyItsFrames(t *testing.T) {
	size := 10 * FrameSize
	stored := compress(t, content(size))
	tab, err := table(stored, size)
	if err != nil {
		t.Fatal(err)
	}
	if _, n := tab.Frames(5*FrameSize+10, 100); n > int64(len(stored)/9) {
		t.Errorf("reads %d of %d bytes", n, len(stored))
	}
}

func TestDamaged(t *testing.T) {
	size := 2*FrameSize + 5
	b := content(size)
	stored := compress(t, b)
	read := func(stored []byte, size int) error {
		r, err := NewReader(body(stored), int64(size))
		_, err = readAll(t, r, err)
		return err
	}
	if err := read(stored, size-1); !errors.Is(err, ErrCorrupt) {
		t.Errorf("longer than it should be: %v", err)
	}
	if err := read(stored, size+1); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("shorter than it should be: %v", err)
	}
	if err := read(stored[:len(stored)/2], size); err == nil {
		t.Error("cut off: no error")
	}
	flipped := bytes.Clone(stored)
	flipped[len(flipped)/3] ^= 0x10
	if err := read(flipped, size); err == nil {
		t.Error("changed byte: no error")
	}
	// A small object that decompresses to far more than the file had.
	enc, _ := zstd.NewWriter(nil)
	bomb := enc.EncodeAll(make([]byte, 100<<20), nil)
	if err := read(bomb, 1000); err == nil {
		t.Error("bomb: no error")
	}

	for name, change := range map[string]func(b []byte){
		"table magic":   func(b []byte) { b[len(b)-int(TableSize(int64(size)))]++ },
		"footer magic":  func(b []byte) { b[len(b)-1]++ },
		"frame count":   func(b []byte) { b[len(b)-9]++ },
		"stored size":   func(b []byte) { b[len(b)-9-8]++ },
		"original size": func(b []byte) { b[len(b)-9-4]++ },
	} {
		bad := bytes.Clone(stored)
		change(bad)
		if _, err := table(bad, size); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
