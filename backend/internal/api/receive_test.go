package api

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// The connection of a chunk breaks off without the server noticing. When the
// client sends it again, the old request ends at once.
func TestChunkTakesOver(t *testing.T) {
	var rs receivers
	type result struct {
		n   int
		err error
	}
	results := make(chan result, 2)
	started := make(chan bool, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, done := rs.receive(w, r, "u1")
		started <- true
		b, err := io.ReadAll(body)
		done()
		results <- result{len(b), err}
	}))
	defer srv.Close()
	send := func(body string) {
		t.Helper()
		conn, err := net.Dial("tcp", srv.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		if _, err := io.WriteString(conn, "PUT / HTTP/1.1\r\nHost: x\r\nContent-Length: 10\r\n\r\n"+body); err != nil {
			t.Fatal(err)
		}
		<-started
	}
	get := func() result {
		t.Helper()
		select {
		case r := <-results:
			return r
		case <-time.After(10 * time.Second):
			t.Fatal("still waiting for the rest")
			return result{}
		}
	}
	send("01234")
	send("0123456789")
	for range 2 {
		if r := get(); (r.n == 10) != (r.err == nil) {
			t.Errorf("read %d bytes, %v", r.n, r.err)
		}
	}
	if len(rs.by) != 0 {
		t.Errorf("%d left", len(rs.by))
	}
}
