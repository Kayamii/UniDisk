package api

import (
	"errors"
	"io"
	"net/http"
	"sync"
	"time"
)

// receiveStalled is how long an upload may stop coming in before it's given up.
var receiveStalled = 60 * time.Second

// receivers makes sure that one request at a time holds a chunk of an upload
// in memory. After a connection broke off, the server can take long to notice;
// so a new request takes over from the old one.
type receivers struct {
	mu sync.Mutex
	by map[string]*chunkBody
}

var errTakenOver = errors.New("another request sends this part")

// chunkBody is a request body that's given up once it stalls or stop is called.
type chunkBody struct {
	io.Reader
	conn *http.ResponseController

	mu   sync.Mutex
	over error // why nothing is read any more
}

func (b *chunkBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	if err := b.over; err != nil {
		b.mu.Unlock()
		return 0, err
	}
	_ = b.conn.SetReadDeadline(time.Now().Add(receiveStalled)) // not possible in some tests
	b.mu.Unlock()
	n, err := b.Reader.Read(p)
	if errors.Is(err, io.EOF) {
		// From here on the server waits for the client to leave, for as long as
		// storing the file takes: not a stall. In any other case the limit stays,
		// as the server reads what's left before it answers.
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.over == nil {
			b.over = io.EOF
			_ = b.conn.SetReadDeadline(time.Time{})
		}
	}
	return n, err
}

// stop ends reading; why is what further reads return. interrupt also ends one
// that waits for data.
func (b *chunkBody) stop(why error, interrupt bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.over != nil {
		return
	}
	b.over = why
	if interrupt {
		_ = b.conn.SetReadDeadline(time.Now())
	}
}

// watched is the body of an upload in one request, which is given up once it
// stalls. Without that, a client that hangs would keep its place.
func watched(w http.ResponseWriter, r *http.Request) io.Reader {
	return &chunkBody{Reader: r.Body, conn: http.NewResponseController(w)}
}

// active reports whether a part of an upload is coming in.
func (rs *receivers) active(upload string) bool {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return rs.by[upload] != nil
}

// receive returns the body to read a chunk of an upload from. done has to be
// called when that's over.
func (rs *receivers) receive(w http.ResponseWriter, r *http.Request, upload string) (body io.Reader, done func()) {
	b := &chunkBody{Reader: r.Body, conn: http.NewResponseController(w)}
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if old := rs.by[upload]; old != nil {
		old.stop(errTakenOver, true)
	}
	if rs.by == nil {
		rs.by = map[string]*chunkBody{}
	}
	rs.by[upload] = b
	return b, func() {
		b.stop(io.EOF, false)
		rs.mu.Lock()
		defer rs.mu.Unlock()
		if rs.by[upload] == b {
			delete(rs.by, upload)
		}
	}
}
