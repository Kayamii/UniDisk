package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/unidisk/unidisk/internal/store"
)

// What's being sent and received: how much at a time, and by whom. Both are
// only known here, in memory: neither survives a restart, and neither needs to.

// transfers counts the uploads that are being received or passed on right now,
// and lists the downloads. An upload in parts counts while a part of it is on
// its way, so one that was interrupted takes no place.
type transfers struct {
	mu        sync.Mutex
	uploads   map[int64]int // by user
	total     int
	freed     chan struct{} // closed when an upload ends
	downloads map[int64]*download
	nextID    int64
}

func newTransfers() *transfers {
	return &transfers{uploads: map[int64]int{}, freed: make(chan struct{}), downloads: map[int64]*download{}}
}

// uploadWait is how long an upload waits for others to end before it's refused.
var uploadWait = 10 * time.Second

var errTooManyUploads = errors.New("too many uploads at a time")

// acquire waits for a place among the user's uploads and everyone's. The
// returned function gives it back; calling it again does nothing.
func (t *transfers) acquire(ctx context.Context, user int64, perUser, everyone int) (release func(), err error) {
	give := time.NewTimer(uploadWait)
	defer give.Stop()
	for {
		t.mu.Lock()
		if t.uploads[user] < perUser && t.total < everyone {
			t.uploads[user]++
			t.total++
			t.mu.Unlock()
			return sync.OnceFunc(func() { t.release(user) }), nil
		}
		freed := t.freed
		t.mu.Unlock()
		select {
		case <-freed:
		case <-give.C:
			return nil, errTooManyUploads
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (t *transfers) release(user int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.uploads[user]--; t.uploads[user] == 0 {
		delete(t.uploads, user)
	}
	t.total--
	close(t.freed)
	t.freed = make(chan struct{})
}

// uploadSlot is acquire for a request, with the limits from the settings. If
// there's no place, it answers and returns false. It reads up to length bytes of
// the body then; see refuseUpload.
func (s *Server) uploadSlot(w http.ResponseWriter, r *http.Request, length int64) (release func(), ok bool) {
	set, err := s.store.GetSettings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load settings")
		return nil, false
	}
	release, err = s.transfers.acquire(r.Context(), userID(r), set.MaxUploadsPerUser, set.MaxUploads)
	if r.Context().Err() != nil {
		if release != nil {
			release()
		}
		return nil, false // the client has left
	}
	if err != nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, length))
		w.Header().Set("Retry-After", "5")
		writeError(w, http.StatusTooManyRequests, "too many uploads at a time; try again when others are done")
		return nil, false
	}
	return release, true
}

// download is one on its way to its user.
type download struct {
	id        int64
	user      int64
	fileID    int64
	name      string
	size      int64
	startedAt time.Time
	client    string
	http.ResponseWriter
	at atomic.Int64 // how far it is
}

func (d *download) WriteHeader(status int) {
	if from := int64(0); status == http.StatusPartialContent {
		_, _ = fmt.Sscanf(d.Header().Get("Content-Range"), "bytes %d-", &from)
		d.at.Store(from)
	}
	d.ResponseWriter.WriteHeader(status)
}

func (d *download) Write(p []byte) (int, error) {
	n, err := d.ResponseWriter.Write(p)
	d.at.Add(int64(n))
	return n, err
}

// Unwrap lets http.ResponseController reach the connection.
func (d *download) Unwrap() http.ResponseWriter { return d.ResponseWriter }

// trackDownload lists a download until done is called. The caller sends it
// through the returned writer. A look at a file in the browser isn't one.
func (s *Server) trackDownload(w http.ResponseWriter, r *http.Request, f *store.File, size int64) (_ http.ResponseWriter, done func()) {
	if inline(r) || r.Method != http.MethodGet {
		return w, func() {}
	}
	d := &download{user: userID(r), fileID: f.ID, name: f.Name, size: size, startedAt: time.Now().UTC(), client: keyName(r), ResponseWriter: w}
	t := s.transfers
	t.mu.Lock()
	defer t.mu.Unlock()
	t.nextID++
	d.id = t.nextID
	t.downloads[d.id] = d
	return d, func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		delete(t.downloads, d.id)
	}
}

type downloadView struct {
	ID        int64     `json:"id"`
	FileID    int64     `json:"file_id"`
	Name      string    `json:"name"`
	SizeBytes int64     `json:"size_bytes"`
	SentBytes int64     `json:"sent_bytes"` // including what a resumed one had before
	StartedAt time.Time `json:"started_at"`
	// APIKey names the key it's downloaded with; empty: signed in.
	APIKey string `json:"api_key,omitempty"`
}

func (t *transfers) downloadsOf(user int64) []downloadView {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := []downloadView{}
	for _, d := range t.downloads {
		if d.user == user {
			out = append(out, downloadView{ID: d.id, FileID: d.fileID, Name: d.name, SizeBytes: d.size,
				SentBytes: d.at.Load(), StartedAt: d.startedAt, APIKey: d.client})
		}
	}
	slices.SortFunc(out, func(a, b downloadView) int { return int(b.ID - a.ID) }) // the newest first
	return out
}

// handleTransfers lists the caller's uploads in parts, unfinished ones and
// those that ended in the last days, and their downloads on the way.
func (s *Server) handleTransfers(w http.ResponseWriter, r *http.Request) {
	uploads, err := s.store.Uploads(r.Context(), userID(r), time.Now())
	if err != nil {
		log.Printf("list transfers: %v", err)
		writeError(w, http.StatusInternalServerError, "could not list the transfers")
		return
	}
	views := make([]uploadView, len(uploads))
	for i, u := range uploads {
		views[i] = s.viewUpload(r, u, s.pool.UploadBusy(u.ID))
	}
	writeJSON(w, http.StatusOK, map[string]any{"uploads": views, "downloads": s.transfers.downloadsOf(userID(r))})
}
