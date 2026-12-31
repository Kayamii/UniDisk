// Package zst compresses files so that any part of them can be read without
// the rest. It writes the zstd seekable format
// (https://github.com/facebook/zstd/tree/dev/contrib/seekable_format): frames
// that each hold FrameSize bytes of the content, and a table with their sizes
// at the end. Every zstd program can decompress it.
package zst

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/klauspost/compress/zstd"
)

// FrameSize is how much of the content each frame holds; the last one can hold
// less. What's stored depends on it, so it can't be changed.
const FrameSize = 1 << 20

const (
	tableMagic  = 0x184D2A5E // a skippable frame
	footerMagic = 0x8F92EAB1
	headerSize  = 8
	entrySize   = 8
	footerSize  = 9
)

// ErrCorrupt says that something isn't what a Writer wrote for content of that size.
var ErrCorrupt = errors.New("the compressed content is damaged")

func frames(size int64) int64 { return (size + FrameSize - 1) / FrameSize }

// TableSize is the size of the table at the end, for content of this size.
func TableSize(size int64) int64 { return headerSize + frames(size)*entrySize + footerSize }

// Writer compresses what's written to it. Close writes the rest and the table.
type Writer struct {
	w       io.Writer
	enc     *zstd.Encoder
	frame   []byte // of the content, not compressed yet
	out     []byte
	table   []byte
	written int64
}

// NewWriter returns a Writer to w.
func NewWriter(w io.Writer) (*Writer, error) {
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1), zstd.WithWindowSize(FrameSize))
	if err != nil {
		return nil, err
	}
	return &Writer{w: w, enc: enc, frame: make([]byte, 0, FrameSize)}, nil
}

func (w *Writer) Write(p []byte) (int, error) {
	n := 0
	for len(p) > 0 {
		part := p[:min(len(p), FrameSize-len(w.frame))]
		w.frame = append(w.frame, part...)
		p = p[len(part):]
		n += len(part)
		if len(w.frame) == FrameSize {
			if err := w.flush(); err != nil {
				return n, err
			}
		}
	}
	return n, nil
}

func (w *Writer) flush() error {
	if len(w.frame) == 0 {
		return nil
	}
	w.out = w.enc.EncodeAll(w.frame, w.out[:0])
	w.table = binary.LittleEndian.AppendUint32(w.table, uint32(len(w.out)))
	w.table = binary.LittleEndian.AppendUint32(w.table, uint32(len(w.frame)))
	w.frame = w.frame[:0]
	return w.write(w.out)
}

func (w *Writer) write(p []byte) error {
	n, err := w.w.Write(p)
	w.written += int64(n)
	return err
}

// Written returns how many bytes were written to the underlying writer.
func (w *Writer) Written() int64 { return w.written }

// Close writes what's left and the table. It doesn't close the underlying writer.
func (w *Writer) Close() error {
	if err := w.flush(); err != nil {
		return err
	}
	head := binary.LittleEndian.AppendUint32(nil, tableMagic)
	head = binary.LittleEndian.AppendUint32(head, uint32(len(w.table)+footerSize))
	foot := binary.LittleEndian.AppendUint32(nil, uint32(len(w.table)/entrySize))
	foot = append(foot, 0) // no checksums here: the frames have their own
	foot = binary.LittleEndian.AppendUint32(foot, footerMagic)
	return w.write(append(append(head, w.table...), foot...))
}

// Table says where each frame starts.
type Table struct {
	size   int64
	starts []int64 // of each frame, and the end of the last
}

// ReadTable reads the table, the last TableSize(size) bytes of what's stored,
// for content of size bytes that takes up stored bytes.
func ReadTable(r io.Reader, size, stored int64) (*Table, error) {
	b := make([]byte, TableSize(size))
	if _, err := io.ReadFull(r, b); err != nil {
		return nil, err
	}
	n := frames(size)
	foot := b[len(b)-footerSize:]
	if binary.LittleEndian.Uint32(b) != tableMagic || int64(binary.LittleEndian.Uint32(b[4:])) != n*entrySize+footerSize ||
		int64(binary.LittleEndian.Uint32(foot)) != n || foot[4] != 0 || binary.LittleEndian.Uint32(foot[5:]) != footerMagic {
		return nil, fmt.Errorf("%w: no valid table", ErrCorrupt)
	}
	t := &Table{size: size, starts: make([]int64, 1, n+1)}
	var at int64
	for i := range n {
		e := b[headerSize+i*entrySize:]
		if int64(binary.LittleEndian.Uint32(e[4:])) != min(FrameSize, size-i*FrameSize) {
			return nil, fmt.Errorf("%w: a frame has the wrong size", ErrCorrupt)
		}
		at += int64(binary.LittleEndian.Uint32(e))
		t.starts = append(t.starts, at)
	}
	if at+int64(len(b)) != stored {
		return nil, fmt.Errorf("%w: the frames don't fill it", ErrCorrupt)
	}
	return t, nil
}

// Frames says which stored bytes hold length bytes of the content from offset
// on, for NewRangeReader.
func (t *Table) Frames(offset, length int64) (from, n int64) {
	first, last := offset/FrameSize, (offset+length-1)/FrameSize
	return t.starts[first], t.starts[last+1] - t.starts[first]
}

// NewReader decompresses all of what's stored, which must be size bytes of
// content. Closing it also closes r.
func NewReader(r io.ReadCloser, size int64) (io.ReadCloser, error) {
	return newReader(r, 0, size, true)
}

// NewRangeReader decompresses length bytes of the content from offset on. r has
// what Table.Frames names.
func NewRangeReader(r io.ReadCloser, offset, length int64) (io.ReadCloser, error) {
	return newReader(r, offset%FrameSize, length, false)
}

type reader struct {
	dec  *zstd.Decoder
	src  io.Closer
	skip int64
	left int64
	all  bool // nothing may follow
}

func newReader(r io.ReadCloser, skip, length int64, all bool) (io.ReadCloser, error) {
	// In the caller's goroutine, and never with more memory than a frame needs,
	// whatever it says about itself.
	dec, err := zstd.NewReader(r, zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true), zstd.WithDecoderMaxWindow(FrameSize))
	if err != nil {
		_ = r.Close()
		return nil, err
	}
	return &reader{dec: dec, src: r, skip: skip, left: length, all: all}, nil
}

func (r *reader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if r.skip > 0 {
		n, err := io.CopyN(io.Discard, r.dec, r.skip)
		r.skip -= n
		if err != nil {
			return 0, r.failed(err)
		}
	}
	if r.left == 0 {
		if r.all {
			var more [1]byte
			switch n, err := io.ReadFull(r.dec, more[:]); {
			case n > 0:
				return 0, fmt.Errorf("%w: it's longer than it should be", ErrCorrupt)
			case !errors.Is(err, io.EOF):
				return 0, r.failed(err)
			}
			r.all = false
		}
		return 0, io.EOF
	}
	n, err := r.dec.Read(p[:min(int64(len(p)), r.left)])
	r.left -= int64(n)
	if errors.Is(err, io.EOF) && r.left == 0 {
		err = nil // the next call looks at what follows
	}
	return n, r.failed(err)
}

// failed makes an end that comes too early an error.
func (r *reader) failed(err error) error {
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}

func (r *reader) Close() error {
	r.dec.Close()
	return r.src.Close()
}
