package api

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/unidisk/unidisk/internal/store"
)

const (
	searchDefaultLimit = 100
	searchMaxLimit     = 200
	searchMaxName      = 200 // characters
	searchMaxAccounts  = 100
)

// nextCursorHeader holds the cursor of the next page, if there is one. It's a
// header so that the body stays the plain list it always was.
const nextCursorHeader = "X-Next-Cursor"

// searchResult is a found item and the folders it's in, from the first one the
// caller can open.
type searchResult struct {
	fileView
	Path []store.PathFolder `json:"path"`
}

// handleSearchFiles finds files and folders the caller can reach
// (GET /api/files/search; the parameters are in searchQuery).
func (s *Server) handleSearchFiles(w http.ResponseWriter, r *http.Request) {
	q, asked, err := s.searchQuery(r.URL.Query())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !asked {
		writeJSON(w, http.StatusOK, []searchResult{})
		return
	}
	failed := func(err error) {
		log.Printf("search: %v", err)
		writeError(w, http.StatusInternalServerError, "search failed")
	}
	files, next, err := s.store.Search(r.Context(), s.caller(r), q)
	if err != nil {
		failed(err)
		return
	}
	results, err := s.viewWithPaths(r, files)
	if err != nil {
		failed(err)
		return
	}
	if next != nil {
		cursor, err := s.sealCursor(next)
		if err != nil {
			failed(err)
			return
		}
		w.Header().Set(nextCursorHeader, cursor)
	}
	writeJSON(w, http.StatusOK, results)
}

// viewWithPaths describes files from anywhere, and the folders they're in.
func (s *Server) viewWithPaths(r *http.Request, files []*store.File) ([]searchResult, error) {
	views, err := s.viewScattered(r, files)
	if err != nil {
		return nil, err
	}
	results := make([]searchResult, len(views))
	paths := map[int64][]store.PathFolder{}
	for i, v := range views {
		results[i] = searchResult{fileView: v, Path: []store.PathFolder{}}
		if v.ParentID == nil {
			continue
		}
		path, ok := paths[*v.ParentID]
		if !ok {
			if path, err = s.store.FolderPath(r.Context(), s.caller(r), *v.ParentID); err != nil {
				return nil, err
			}
			paths[*v.ParentID] = path
		}
		results[i].Path = path
	}
	return results, nil
}

// searchQuery reads the parameters of a search. asked is false when
// nothing is searched for: no name and no filter.
func (s *Server) searchQuery(v url.Values) (q store.SearchQuery, asked bool, err error) {
	q.Name = strings.TrimSpace(v.Get("q"))
	if utf8.RuneCountInString(q.Name) > searchMaxName {
		return q, false, fmt.Errorf("q can have at most %d characters", searchMaxName)
	}
	asked = q.Name != ""
	for _, name := range []string{"type", "account_id", "min_size", "max_size", "modified_after", "modified_before"} {
		asked = asked || v.Get(name) != ""
	}

	// Without a type only files are found, as before v1.4.0.
	if q.Type = v.Get("type"); q.Type == "" {
		q.Type = store.TypeFile
	}
	if q.Sort = v.Get("sort"); q.Sort == "" {
		q.Sort = store.SortModified
	}
	if !store.ValidSearch(q.Type, q.Sort) {
		return q, asked, errors.New("type must be any, file, folder, image, video, audio, document, archive or other, and sort modified, name or size")
	}
	switch v.Get("order") {
	case "":
		q.Ascending = q.Sort == store.SortName
	case "asc":
		q.Ascending = true
	case "desc":
	default:
		return q, asked, errors.New("order must be asc or desc")
	}

	if len(v["account_id"]) > searchMaxAccounts {
		return q, asked, fmt.Errorf("at most %d account_id", searchMaxAccounts)
	}
	for _, raw := range v["account_id"] {
		if raw == "" {
			continue
		}
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return q, asked, errors.New("invalid account_id")
		}
		q.AccountIDs = append(q.AccountIDs, id)
	}
	for name, dest := range map[string]**int64{"min_size": &q.MinSize, "max_size": &q.MaxSize} {
		if raw := v.Get(name); raw != "" {
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || n < 0 {
				return q, asked, fmt.Errorf("%s must be a number of bytes", name)
			}
			*dest = &n
		}
	}
	for name, dest := range map[string]**time.Time{"modified_after": &q.After, "modified_before": &q.Before} {
		if raw := v.Get(name); raw != "" {
			t, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				return q, asked, fmt.Errorf("%s must be a time such as 2026-01-31T00:00:00Z", name)
			}
			*dest = &t
		}
	}
	q.Limit = searchDefaultLimit
	if raw := v.Get("limit"); raw != "" {
		if q.Limit, err = strconv.Atoi(raw); err != nil || q.Limit < 1 || q.Limit > searchMaxLimit {
			return q, asked, fmt.Errorf("limit must be 1 to %d", searchMaxLimit)
		}
	}
	if raw := v.Get("cursor"); raw != "" {
		if q.From, err = s.openCursor(raw); err != nil || q.From.Sort != q.Sort || q.From.Ascending != q.Ascending {
			return q, asked, errors.New("cursor doesn't belong to this search")
		}
	}
	return q, asked, nil
}

// sealCursor encrypts a cursor: it can name an item the caller can't see.
func (s *Server) sealCursor(c *store.SearchCursor) (string, error) {
	plain, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	sealed, err := s.crypto.Encrypt(string(plain))
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString([]byte(sealed)), nil
}

func (s *Server) openCursor(raw string) (*store.SearchCursor, error) {
	sealed, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, err
	}
	plain, err := s.crypto.Decrypt(string(sealed))
	if err != nil {
		return nil, err
	}
	var c store.SearchCursor
	return &c, json.Unmarshal([]byte(plain), &c)
}
