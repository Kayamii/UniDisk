package api

import (
	"errors"
	"io"
	"net/http"
	"sync"
	"time"
)

// receiveStalled is how long a chunk may stop coming in before it's given up.
const receiveStalled = 60 * time.Second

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
	over bool
}

func (b *chunkBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	if b.over {
		b.mu.Unlock()
		return 0, errTakenOver
	}
	_ = b.conn.SetReadDeadline(time.Now().Add(receiveStalled)) // not possible in some tests
	b.mu.Unlock()
	return b.Reader.Read(p)
}

// stop ends reading. What waits for data is interrupted.
func (b *chunkBody) stop(interrupt bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.over {
		return
	}
	b.over = true
	at := time.Time{} // none
	if interrupt {
		at = time.Now()
	}
	_ = b.conn.SetReadDeadline(at)
}

// receive returns the body to read a chunk of an upload from. done has to be
// called when that's over.
func (rs *receivers) receive(w http.ResponseWriter, r *http.Request, upload string) (body io.Reader, done func()) {
	b := &chunkBody{Reader: r.Body, conn: http.NewResponseController(w)}
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if old := rs.by[upload]; old != nil {
		old.stop(true)
	}
	if rs.by == nil {
		rs.by = map[string]*chunkBody{}
	}
	rs.by[upload] = b
	return b, func() {
		b.stop(false)
		rs.mu.Lock()
		defer rs.mu.Unlock()
		if rs.by[upload] == b {
			delete(rs.by, upload)
		}
	}
}
