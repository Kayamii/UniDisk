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
	queue     []*waiter
	downloads map[int64]*download
	nextID    int64
	zips      map[string]int // archives being sent, by who gets them
}

func newTransfers() *transfers {
	return &transfers{uploads: map[int64]int{}, downloads: map[int64]*download{}, zips: map[string]int{}}
}

func (t *transfers) zipping(who string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.zips[who]
}

// startZip takes a place for an archive, if they have one left.
func (t *transfers) startZip(who string, limit int) (release func(), ok bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.zips[who] >= limit {
		return nil, false
	}
	t.zips[who]++
	return func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.zips[who]--; t.zips[who] == 0 {
			delete(t.zips, who)
		}
	}, true
}

// uploadWait is how long an upload waits for others to end before it's refused.
var uploadWait = 10 * time.Second

var errTooManyUploads = errors.New("too many uploads at a time")

// waiter is an upload that waits for a place.
type waiter struct {
	user              int64
	perUser, everyone int
	granted           chan struct{} // closed once it has one
}

// acquire waits for a place among the user's uploads and everyone's; who came
// first gets it first. The returned function gives it back; calling it again
// does nothing.
func (t *transfers) acquire(ctx context.Context, user int64, perUser, everyone int) (release func(), err error) {
	w := &waiter{user: user, perUser: perUser, everyone: everyone, granted: make(chan struct{})}
	t.mu.Lock()
	t.queue = append(t.queue, w)
	t.grant()
	t.mu.Unlock()

	giveUp := time.NewTimer(uploadWait)
	defer giveUp.Stop()
	select {
	case <-w.granted:
	case <-giveUp.C:
		err = errTooManyUploads
	case <-ctx.Done():
		err = ctx.Err()
	}
	if err != nil {
		t.mu.Lock()
		defer t.mu.Unlock()
		if i := slices.Index(t.queue, w); i >= 0 {
			t.queue = slices.Delete(t.queue, i, i+1)
			return nil, err
		}
		// It got one just now.
	}
	return sync.OnceFunc(func() { t.release(user) }), nil
}

// grant gives free places to those who wait. Who has too many of their own
// doesn't hold up the others. t.mu is held.
func (t *transfers) grant() {
	t.queue = slices.DeleteFunc(t.queue, func(w *waiter) bool {
		if t.uploads[w.user] >= w.perUser || t.total >= w.everyone {
			return false
		}
		t.uploads[w.user]++
		t.total++
		close(w.granted)
		return true
	})
}

func (t *transfers) release(user int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.uploads[user]--; t.uploads[user] == 0 {
		delete(t.uploads, user)
	}
	t.total--
	t.grant()
}

const refusedMax = store.MaxUploadChunkMB << 20

// uploadSlot is acquire for a request, with the limits from the settings. If
// there's no place, it answers and returns false. It reads the body before that,
// as in refuseUpload, but no more than refusedMax: a browser sends larger files
// in parts.
func (s *Server) uploadSlot(w http.ResponseWriter, r *http.Request, user int64, body io.Reader) (release func(), ok bool) {
	set, err := s.store.GetSettings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load settings")
		return nil, false
	}
	release, err = s.transfers.acquire(r.Context(), user, set.MaxUploadsPerUser, set.MaxUploads)
	if r.Context().Err() != nil {
		if release != nil {
			release()
		}
		return nil, false // the client has left
	}
	if err != nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(body, refusedMax))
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
// those that ended in the last days, and their downloads on the way. Pages ask
// for it every few seconds, so it doesn't look up what the uploads became.
func (s *Server) handleTransfers(w http.ResponseWriter, r *http.Request) {
	uploads, err := s.store.Uploads(r.Context(), userID(r), time.Now())
	if err != nil {
		log.Printf("list transfers: %v", err)
		writeError(w, http.StatusInternalServerError, "could not list the transfers")
		return
	}
	views := make([]uploadView, len(uploads))
	for i, u := range uploads {
		views[i] = s.describeUpload(u, s.pool.UploadBusy(u.ID))
	}
	writeJSON(w, http.StatusOK, map[string]any{"uploads": views, "downloads": s.transfers.downloadsOf(userID(r))})
}
