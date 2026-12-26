package api

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"

	"github.com/unidisk/unidisk/internal/pool"
	"github.com/unidisk/unidisk/internal/store"
)

// handleListPresigned lists the caller's own links. With ?file_id= it lists
// the links to one item: all of them for its owner (and files.all), who must
// be able to see and stop every way into it, and otherwise the caller's own.
// With ?all=1, whoever has shares.manage gets everyone's.
func (s *Server) handleListPresigned(w http.ResponseWriter, r *http.Request) {
	var all []*store.PresignedURL
	var err error
	manages := false // the caller may see links that their maker can't
	everyone := r.URL.Query().Get("all") == "1"
	if v := r.URL.Query().Get("file_id"); v != "" {
		id, perr := strconv.ParseInt(v, 10, 64)
		if perr != nil {
			writeError(w, http.StatusBadRequest, "invalid file_id")
			return
		}
		_, level, ok := s.loadVisible(w, r, id)
		if !ok {
			return
		}
		manages = level == store.AccessFull
		if all, err = s.store.ListPresignedForFile(r.Context(), id); err == nil && !manages {
			own := all[:0]
			for _, l := range all {
				if l.CreatedBy == userID(r) {
					own = append(own, l)
				}
			}
			all = own
		}
	} else if everyone {
		if !currentUser(r).Has(store.PrivSharesManage) {
			writeError(w, http.StatusForbidden, "you do not have permission to perform this action")
			return
		}
		manages = true
		all, err = s.store.ListPresigned(r.Context())
	} else {
		all, err = s.store.ListPresignedByUser(r.Context(), userID(r))
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list links")
		return
	}
	// Links whose creator can no longer open the file don't work (see
	// resolveLink), and would tell them what it's called now. They're listed
	// without that, as they'd work again if the file were shared with them
	// again, or restored: whoever made one can revoke it.
	makers := map[int64]maker{}
	out := []presignedResponse{}
	creators := make([]int64, 0, len(all))
	for _, l := range all {
		m, ok := makers[l.CreatedBy]
		if !ok {
			if m, err = s.linkMaker(r.Context(), l.CreatedBy); err != nil {
				writeError(w, http.StatusInternalServerError, "could not list links")
				return
			}
			makers[l.CreatedBy] = m
		}
		works, err := s.canOpen(r.Context(), m, l.FileID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not list links")
			return
		}
		view := s.viewLink(r, l, works)
		if !works && !manages {
			view.FileName, view.URL, view.Token, view.CanChange = "", "", "", false
		}
		if everyone && l.CreatedBy != userID(r) {
			// Seeing that there's a link isn't being allowed to open it.
			level, err := s.store.Access(r.Context(), s.caller(r), l.FileID)
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				writeError(w, http.StatusInternalServerError, "could not list links")
				return
			}
			if view.CanChange = level == store.AccessFull; !view.CanChange {
				view.URL, view.Token = "", ""
			}
		}
		out = append(out, view)
		creators = append(creators, l.CreatedBy)
	}
	emails, err := s.store.OwnerEmails(r.Context(), dedupe(creators))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list links")
		return
	}
	for i := range out {
		out[i].CreatedBy = emails[out[i].PresignedURL.CreatedBy]
	}
	writeJSON(w, http.StatusOK, out)
}

type presignedResponse struct {
	store.PresignedURL
	URL       string `json:"url"`                  // empty if the caller may not open it
	CreatedBy string `json:"created_by,omitempty"` // email, in lists
	Working   bool   `json:"working"`              // false while its creator can't see the file
	// Status: working, unavailable (see Working), used_up, expired or revoked.
	Status    string `json:"status"`
	CanChange bool   `json:"can_change"` // or else only revoke
}

func (s *Server) viewLink(r *http.Request, l *store.PresignedURL, works bool) presignedResponse {
	v := presignedResponse{PresignedURL: *l, URL: s.shareURL(r, l.Token), Working: works, Status: "working", CanChange: true}
	switch {
	case l.RevokedAt != nil:
		v.Status = "revoked"
	case l.Expired(time.Now()):
		v.Status = "expired"
	case l.UsedUp():
		v.Status = "used_up"
	case !works:
		v.Status = "unavailable"
	}
	return v
}

// linkOptions are what can be chosen for a link, and changed later. What's left
// out stays as it is.
type linkOptions struct {
	Label *string `json:"label"`
	// Password: "" for none.
	Password *string `json:"password"`
	// MaxDownloads of 0 means no limit.
	MaxDownloads *int64 `json:"max_downloads"`
	// ExpiresInHours of 0 means no expiry.
	ExpiresInHours *int `json:"expires_in_hours"`
}

const (
	maxLabel        = 100
	minLinkPassword = 4
	maxLinkPassword = 72 // bcrypt reads no more
	maxMaxDownloads = 1_000_000
	maxLinkHours    = 10 * 366 * 24
)

// change checks the options. msg says what's wrong with them.
func (o linkOptions) change() (c store.LinkChange, msg string, err error) {
	if o.Label != nil {
		label := strings.TrimSpace(*o.Label)
		if !utf8.ValidString(label) || utf8.RuneCountInString(label) > maxLabel {
			return c, fmt.Sprintf("label can have up to %d characters", maxLabel), nil
		}
		c.Label = &label
	}
	if o.MaxDownloads != nil {
		if *o.MaxDownloads < 0 || *o.MaxDownloads > maxMaxDownloads {
			return c, fmt.Sprintf("max_downloads must be 0 (no limit) to %d", maxMaxDownloads), nil
		}
		c.MaxDownloads = o.MaxDownloads
	}
	if o.ExpiresInHours != nil {
		if *o.ExpiresInHours < 0 || *o.ExpiresInHours > maxLinkHours {
			return c, fmt.Sprintf("expires_in_hours must be 0 (never) to %d", maxLinkHours), nil
		}
		var at *time.Time
		if *o.ExpiresInHours > 0 {
			t := time.Now().Add(time.Duration(*o.ExpiresInHours) * time.Hour)
			at = &t
		}
		c.ExpiresAt = &at
	}
	if o.Password != nil {
		hash := ""
		if *o.Password != "" {
			if len(*o.Password) < minLinkPassword || len(*o.Password) > maxLinkPassword {
				return c, fmt.Sprintf("password must have %d to %d characters", minLinkPassword, maxLinkPassword), nil
			}
			b, err := bcrypt.GenerateFromPassword([]byte(*o.Password), bcrypt.DefaultCost)
			if err != nil {
				return c, "", err
			}
			hash = string(b)
		}
		c.PasswordHash = &hash
	}
	return c, "", nil
}

// handleCreatePresigned creates a public link to a file or folder.
func (s *Server) handleCreatePresigned(w http.ResponseWriter, r *http.Request) {
	var body struct {
		FileID int64 `json:"file_id"`
		linkOptions
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	c, msg, err := body.change()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not save link")
		return
	}
	if msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	// A public link can be made for anything the caller can see.
	file, _, ok := s.loadVisible(w, r, body.FileID)
	if !ok {
		return
	}
	if !file.IsDir && !file.Downloadable {
		writeError(w, http.StatusConflict, pool.ErrNotDownloadable.Error())
		return
	}

	token, err := randomToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not generate link")
		return
	}
	l := &store.PresignedURL{Token: token, FileID: file.ID, CreatedBy: userID(r)}
	if c.Label != nil {
		l.Label = *c.Label
	}
	if c.PasswordHash != nil {
		l.PasswordHash = *c.PasswordHash
	}
	if c.ExpiresAt != nil {
		l.ExpiresAt = *c.ExpiresAt
	}
	if c.MaxDownloads != nil && *c.MaxDownloads > 0 {
		l.MaxDownloads = c.MaxDownloads
	}
	link, err := s.store.CreatePresignedURL(r.Context(), l)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not save link")
		return
	}
	writeJSON(w, http.StatusCreated, s.viewLink(r, link, true))
}

// loadLink loads a link that the caller made, or that leads to an item they own.
// Others are reported as not found, unless manager and they have shares.manage.
func (s *Server) loadLink(w http.ResponseWriter, r *http.Request, manager bool) (*store.PresignedURL, bool) {
	id, ok := pathID(w, r)
	if !ok {
		return nil, false
	}
	link, err := s.store.PresignedByID(r.Context(), id)
	allowed := err == nil && (link.CreatedBy == userID(r) || (manager && currentUser(r).Has(store.PrivSharesManage)))
	if err == nil && !allowed {
		var level store.AccessLevel
		level, err = s.store.Access(r.Context(), s.caller(r), link.FileID)
		allowed = level == store.AccessFull
	}
	switch {
	case err != nil && !errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusInternalServerError, "could not load the link")
	case err != nil || !allowed:
		writeError(w, http.StatusNotFound, "link not found")
	default:
		return link, true
	}
	return nil, false
}

// handleChangePresigned changes the options of a link.
func (s *Server) handleChangePresigned(w http.ResponseWriter, r *http.Request) {
	var body linkOptions
	if !decodeJSON(w, r, &body) {
		return
	}
	link, ok := s.loadLink(w, r, false)
	if !ok {
		return
	}
	works, err := s.creatorCanSee(r, link)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load the link")
		return
	}
	if level, _ := s.store.Access(r.Context(), s.caller(r), link.FileID); level == store.AccessNone {
		// Its maker, who can't open the item any more; the answer would tell
		// what it's called now.
		writeError(w, http.StatusNotFound, "link not found")
		return
	}
	c, msg, err := body.change()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not change the link")
		return
	}
	if msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	switch err := s.store.ChangePresigned(r.Context(), link.ID, c); {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusConflict, "this link was revoked; make a new one")
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, "could not change the link")
		return
	}
	if link, err = s.store.PresignedByID(r.Context(), link.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "could not load the link")
		return
	}
	writeJSON(w, http.StatusOK, s.viewLink(r, link, works))
}

// handleDeletePresigned revokes a link: one the caller made, any link to a file
// they own, or with shares.manage any at all.
func (s *Server) handleDeletePresigned(w http.ResponseWriter, r *http.Request) {
	link, ok := s.loadLink(w, r, true)
	if !ok {
		return
	}
	// One that's revoked already is as good.
	if err := s.store.RevokePresigned(r.Context(), link.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusInternalServerError, "could not remove the link")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleLinkActivity lists the last uses of a link. Visitors are numbered, as
// all that's known is which uses are the same one's.
func (s *Server) handleLinkActivity(w http.ResponseWriter, r *http.Request) {
	link, ok := s.loadLink(w, r, false)
	if !ok {
		return
	}
	events, err := s.store.LinkEvents(r.Context(), link.ID, 50)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load the activity")
		return
	}
	type view struct {
		store.LinkEvent
		Visitor int `json:"visitor"`
	}
	numbers := map[string]int{}
	out := make([]view, len(events))
	for i := len(events) - 1; i >= 0; i-- { // the first one is number 1
		e := events[i]
		if numbers[e.Visitor] == 0 {
			numbers[e.Visitor] = len(numbers) + 1
		}
		out[i] = view{e, numbers[e.Visitor]}
	}
	writeJSON(w, http.StatusOK, out)
}

// shareURL builds the absolute shareable URL using the request's base URL, so
// share links carry whatever host (IP or domain) the user accessed UniDisk at.
func (s *Server) shareURL(r *http.Request, token string) string {
	return fmt.Sprintf("%s/s/%s", s.baseURL(r), token)
}

func randomToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
