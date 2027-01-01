package api

import (
	"log"
	"net/http"
	"time"

	"github.com/unidisk/unidisk/internal/store"
)

// compressionState is what compression does, for everything or for one item.
type compressionState struct {
	*store.Compression
	// NoSpace: files wait because the data directory is too full to work in.
	NoSpace bool `json:"no_space"`
}

func (s *Server) writeCompression(w http.ResponseWriter, status int, c *store.Compression, err error) {
	if err != nil {
		log.Printf("compression: %v", err)
		writeError(w, http.StatusInternalServerError, "could not load what compression does")
		return
	}
	writeJSON(w, status, compressionState{c, c.Queued > 0 && s.pool.CompressionBlocked()})
}

// handleCompression says how much compression saves in all.
func (s *Server) handleCompression(w http.ResponseWriter, r *http.Request) {
	c, err := s.store.AllCompression(r.Context(), time.Now())
	s.writeCompression(w, http.StatusOK, c, err)
}

// toCompress loads the item that a request is about. Compressing changes
// nothing about it that anyone sees, so seeing it is enough.
func (s *Server) toCompress(w http.ResponseWriter, r *http.Request) (*store.File, bool) {
	id, ok := pathID(w, r)
	if !ok {
		return nil, false
	}
	f, _, ok := s.loadVisible(w, r, id)
	return f, ok
}

// handleFileCompression says the same for a file, or for what's in a folder.
func (s *Server) handleFileCompression(w http.ResponseWriter, r *http.Request) {
	if f, ok := s.toCompress(w, r); ok {
		s.writeItemCompression(w, r, http.StatusOK, f)
	}
}

func (s *Server) writeItemCompression(w http.ResponseWriter, r *http.Request, status int, f *store.File) {
	c, err := s.store.CompressionOf(r.Context(), f.ID, time.Now())
	s.writeCompression(w, status, c, err)
}

// handleCompress has a file, or the files in a folder, compressed in the background.
func (s *Server) handleCompress(w http.ResponseWriter, r *http.Request) {
	f, ok := s.toCompress(w, r)
	if !ok {
		return
	}
	if f.Discovered() {
		writeError(w, http.StatusConflict, "only files uploaded through UniDisk can be compressed")
		return
	}
	if err := s.pool.Compress(r.Context(), f.ID); err != nil {
		log.Printf("compression: %v", err)
		writeError(w, http.StatusInternalServerError, "could not start compressing")
		return
	}
	s.writeItemCompression(w, r, http.StatusAccepted, f)
}

// handleStopCompressing leaves what isn't compressed yet as it is.
func (s *Server) handleStopCompressing(w http.ResponseWriter, r *http.Request) {
	f, ok := s.toCompress(w, r)
	if !ok {
		return
	}
	if err := s.store.StopCompression(r.Context(), f.ID); err != nil {
		log.Printf("compression: %v", err)
		writeError(w, http.StatusInternalServerError, "could not stop compressing")
		return
	}
	s.writeItemCompression(w, r, http.StatusOK, f)
}
