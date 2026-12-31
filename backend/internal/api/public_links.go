package api

import (
	"crypto/sha256"
	_ "embed" // the page
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/unidisk/unidisk/internal/store"
)

// Public links, for people without an account: a small page rendered here, not
// the app. It runs no scripts and loads nothing from elsewhere.
//
// A link to a file without a password or limit is the download itself, as it
// always was. With either, it's a page with a button to ?download=1: a chat
// program that looks up what a link is about would use up downloads otherwise.

//go:embed public/page.html
var publicHTML string

//go:embed public/page.css
var publicCSS string

var (
	publicPage = template.Must(template.New("page").Parse(publicHTML))
	// Only this very style applies, and forms only go back here.
	publicCSP = func() string {
		sum := sha256.Sum256([]byte(publicCSS))
		return "default-src 'none'; style-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) +
			"'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'"
	}()
)

const (
	linkCookie   = "unidisk_link"
	resumeCookie = "unidisk_resume_" // and the file
	// linkUnlocked is how long a password doesn't have to be entered again.
	linkUnlocked = 12 * time.Hour
	// resumeWithin is how long after its start a download may go on without
	// counting again, for links with a limit.
	resumeWithin = 24 * time.Hour
	// linkItems is how many items a page of a folder has.
	linkItems = 500
	// Archives at a time for one link, besides zipsAtOnce for each visitor.
	linkZipsAtOnce = 20
	// Wrong passwords for one link, from everywhere together.
	maxFailsPerLink = 100
)

type linkPage struct {
	Kind           string // folder, file, password or message
	Title, Name    string // of the browser tab, and on the page
	Text           string
	Problem        bool
	Until          string
	Action         string // where the password goes
	Download       string
	Path           []linkItem // the folders above
	Items          []linkItem
	Previous, Next string
	Upload         *uploadPage // public_uploads.go
	CSS            template.CSS
}

type linkItem struct {
	Name, Href, Size string
	IsDir            bool
}

func sendPage(w http.ResponseWriter, status int, p linkPage) {
	p.CSS = template.CSS(publicCSS) //nolint:gosec // ours
	if p.Title == "" {
		p.Title = p.Name
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", publicCSP)
	if p.Upload != nil {
		h.Set("Content-Security-Policy", uploadCSP)
	}
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer") // the address is a secret
	h.Set("Cache-Control", "private, no-store")
	h.Set("X-Robots-Tag", "noindex, nofollow")
	w.WriteHeader(status)
	if err := publicPage.Execute(w, p); err != nil {
		log.Printf("public page: %v", err)
	}
}

// linkProblem says why something doesn't work: people get a page, and programs
// the same as from the API.
func linkProblem(w http.ResponseWriter, r *http.Request, status int, title, text string) {
	if !strings.Contains(r.Header.Get("Accept"), "text/html") {
		writeError(w, status, strings.ToLower(title[:1])+title[1:]+": "+text)
		return
	}
	sendPage(w, status, linkPage{Kind: "message", Name: title, Text: strings.ToUpper(text[:1]) + text[1:]})
}

func linkGone(w http.ResponseWriter, r *http.Request) {
	linkProblem(w, r, http.StatusNotFound, "Link not found or expired", "ask whoever sent it to you for a new one.")
}

func linkUsedUp(w http.ResponseWriter, r *http.Request) {
	linkProblem(w, r, http.StatusGone, "This link has been used up", "it was made for a limited number of downloads. Ask whoever sent it to you for a new one.")
}

// linkPath is where a link's pages are. The public URL may have a path.
func (s *Server) linkPath(r *http.Request, token string) string { return s.publicPath(r, "/s/"+token) }

func (s *Server) publicPath(r *http.Request, at string) string {
	path := ""
	if u, err := url.Parse(s.baseURL(r)); err == nil {
		path = strings.TrimRight(u.Path, "/")
	}
	return path + at
}

// findLink resolves a link that works, whatever its password and limit.
func (s *Server) findLink(w http.ResponseWriter, r *http.Request) (*store.PresignedURL, *store.File, bool) {
	link, file, err := s.resolveLink(r)
	if errors.Is(err, store.ErrNotFound) {
		linkGone(w, r)
		return nil, nil, false
	}
	if err != nil {
		log.Printf("public link: %v", err)
		linkProblem(w, r, http.StatusInternalServerError, "Something went wrong", "try again in a moment.")
		return nil, nil, false
	}
	return link, file, true
}

func (s *Server) resolveLink(r *http.Request) (*store.PresignedURL, *store.File, error) {
	link, file, err := s.store.ResolvePresigned(r.Context(), r.PathValue("token"))
	if err != nil {
		return nil, nil, err
	}
	// A link works only while its creator can still see the file: revoking
	// a share (or changing the creator's role) also stops their links.
	if ok, err := s.creatorCanSee(r, link); err != nil {
		return nil, nil, err
	} else if !ok {
		return nil, nil, store.ErrNotFound
	}
	return link, file, nil
}

// openLink is findLink for a visitor who gave the password, if it has one.
// Others are asked for it.
func (s *Server) openLink(w http.ResponseWriter, r *http.Request) (*store.PresignedURL, *store.File, bool) {
	link, file, ok := s.findLink(w, r)
	if !ok {
		return nil, nil, false
	}
	if link.HasPassword && !s.unlocked(r, link.ID, link.PasswordHash) {
		if !strings.Contains(r.Header.Get("Accept"), "text/html") {
			writeError(w, http.StatusUnauthorized, "this link has a password: send it as the form field password in a POST to the link, and keep the cookie")
			return nil, nil, false
		}
		askPassword(w, http.StatusUnauthorized, s.linkPath(r, link.Token), "")
		return nil, nil, false
	}
	return link, file, true
}

// unlocked reports whether a visitor gave the password of a link or an upload
// request. The hash tells them apart: no two are the same.
func (s *Server) unlocked(r *http.Request, id int64, hash string) bool {
	c, err := r.Cookie(linkCookie)
	return err == nil && s.tokens.CheckLink(c.Value, id, hash)
}

func askPassword(w http.ResponseWriter, status int, action, problem string) {
	p := linkPage{Kind: "password", Title: "Password needed", Name: "This link has a password",
		Text: "Whoever sent you the link can tell you.", Action: action}
	if problem != "" {
		p.Title, p.Text, p.Problem = "Wrong password", problem, true
	}
	sendPage(w, status, p)
}

// handleLinkPassword checks the password of a link, and remembers for a while
// that this visitor knew it.
func (s *Server) handleLinkPassword(w http.ResponseWriter, r *http.Request) {
	if link, _, ok := s.findLink(w, r); ok {
		s.checkPassword(w, r, "link:", link.ID, link.PasswordHash, s.linkPath(r, link.Token))
	}
}

// checkPassword is handleLinkPassword for what's at path. kind and id tell what
// guesses are counted for.
func (s *Server) checkPassword(w http.ResponseWriter, r *http.Request, kind string, id int64, hash, path string) {
	if hash != "" {
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		if err := r.ParseForm(); err != nil {
			linkProblem(w, r, http.StatusBadRequest, "That didn't work", "open the link again.")
			return
		}
		client, all := s.clientKey(r), kind+strconv.FormatInt(id, 10)
		mine, from := all+"|"+client, "client:"+client
		if ok, wait := s.limiter.admit(map[string]int{mine: maxFailsPerKey, from: maxFailsPerIP, all: maxFailsPerLink}); !ok {
			minutes := int((wait + time.Minute - 1) / time.Minute)
			w.Header().Set(retryAfterHeader, strconv.Itoa(int((wait+time.Second-1)/time.Second)))
			linkProblem(w, r, http.StatusTooManyRequests, "Too many wrong passwords", fmt.Sprintf("try again in %d minute%s.", minutes, plural(minutes)))
			return
		}
		if bcrypt.CompareHashAndPassword([]byte(hash), []byte(r.PostForm.Get("password"))) != nil {
			if !strings.Contains(r.Header.Get("Accept"), "text/html") {
				writeError(w, http.StatusUnauthorized, "wrong password")
				return
			}
			askPassword(w, http.StatusUnauthorized, path, "That’s not the password. Try again.")
			return
		}
		s.limiter.succeeded(mine, from)
		s.limiter.succeeded(mine, all)
		s.setLinkCookie(w, r, path, linkCookie, id, hash, linkUnlocked)
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, path, http.StatusSeeOther)
}

// visit is who makes this request, for the link's history.
func (s *Server) visit(r *http.Request, link *store.PresignedURL, f *store.File) store.Visit {
	client, agent := "computer", r.UserAgent()
	switch {
	case !strings.HasPrefix(agent, "Mozilla/"):
		client = "program"
	case strings.Contains(agent, "Mobi") || strings.Contains(agent, "Android"):
		client = "phone"
	}
	who := s.tokens.Fingerprint("visitor", strconv.FormatInt(link.ID, 10), s.clientKey(r))
	return store.Visit{Visitor: who[:16], Client: client, FileID: f.ID, Name: f.Name}
}

func (s *Server) noteOpened(r *http.Request, link *store.PresignedURL, f *store.File) {
	if r.Method != http.MethodGet {
		return
	}
	if err := s.store.NoteLinkOpened(r.Context(), link.ID, s.visit(r, link, f)); err != nil {
		log.Printf("public link: note a visit: %v", err)
	}
}

// handlePublicLink is what a link leads to: a file, or a page.
func (s *Server) handlePublicLink(w http.ResponseWriter, r *http.Request) {
	link, file, ok := s.openLink(w, r)
	if !ok {
		return
	}
	if file.IsDir {
		s.linkedFolder(w, r, link, []*store.File{file})
		return
	}
	if (link.HasPassword || link.MaxDownloads != nil) && r.URL.Query().Get("download") != "1" {
		if link.UsedUp() {
			linkUsedUp(w, r)
			return
		}
		s.noteOpened(r, link, file)
		sendPage(w, http.StatusOK, linkPage{Kind: "file", Name: file.Name, Text: formatBytes(file.SizeBytes),
			Until: untilText(link.ExpiresAt), Download: s.linkPath(r, link.Token) + "?download=1"})
		return
	}
	s.linkedFile(w, r, link, file)
}

// handlePublicItem is a file or folder somewhere in a linked folder.
func (s *Server) handlePublicItem(w http.ResponseWriter, r *http.Request) {
	link, top, ok := s.openLink(w, r)
	if !ok {
		return
	}
	path, ok := s.linkedItem(w, r, top, r.PathValue("id"))
	if !ok {
		return
	}
	if item := path[len(path)-1]; !item.IsDir {
		s.linkedFile(w, r, link, item)
		return
	}
	s.linkedFolder(w, r, link, path)
}

// linkedItem returns the folders from the linked one down to an item in it. What
// isn't in it doesn't exist, as far as visitors are told.
func (s *Server) linkedItem(w http.ResponseWriter, r *http.Request, top *store.File, raw string) ([]*store.File, bool) {
	id, err := strconv.ParseInt(raw, 10, 64)
	var path []*store.File
	if err == nil && top.IsDir {
		path, err = s.store.PathWithin(r.Context(), top.ID, id)
	}
	if err != nil && !errors.Is(err, store.ErrNotFound) && !errors.Is(err, strconv.ErrSyntax) && !errors.Is(err, strconv.ErrRange) {
		log.Printf("public link: %v", err)
		linkProblem(w, r, http.StatusInternalServerError, "Something went wrong", "try again in a moment.")
		return nil, false
	}
	if len(path) == 0 {
		linkProblem(w, r, http.StatusNotFound, "Not found", "it was moved or deleted. Open the link again to see what’s there.")
		return nil, false
	}
	return path, true
}

func untilText(at *time.Time) string {
	if at == nil {
		return ""
	}
	return at.UTC().Format("2 January 2006, 15:04") + " UTC"
}

// formatBytes is as in the app.
func formatBytes(n int64) string {
	v, unit := float64(n), 0
	for units := 5; v >= 1024 && unit < units; unit++ {
		v /= 1024
	}
	digits := 1
	if v >= 100 || unit == 0 {
		digits = 0
	}
	return strconv.FormatFloat(v, 'f', digits, 64) + " " + []string{"B", "KB", "MB", "GB", "TB", "PB"}[unit]
}

func (s *Server) linkedFolder(w http.ResponseWriter, r *http.Request, link *store.PresignedURL, path []*store.File) {
	if link.UsedUp() {
		linkUsedUp(w, r)
		return
	}
	folder := path[len(path)-1]
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	page = min(max(page, 1), 1_000_000)
	items, err := s.store.ListChildren(r.Context(), &folder.ID, store.Listing{Limit: linkItems + 1, Offset: (page - 1) * linkItems})
	if err != nil {
		log.Printf("public link: list folder: %v", err)
		linkProblem(w, r, http.StatusInternalServerError, "Something went wrong", "try again in a moment.")
		return
	}
	s.noteOpened(r, link, path[0])
	base := s.linkPath(r, link.Token)
	href := func(f *store.File) string {
		if f.ID == path[0].ID {
			return base
		}
		return base + "/f/" + strconv.FormatInt(f.ID, 10)
	}
	p := linkPage{Kind: "folder", Name: folder.Name, Until: untilText(link.ExpiresAt),
		Download: base + "/zip?folder=" + strconv.FormatInt(folder.ID, 10)}
	for _, f := range path[:len(path)-1] {
		p.Path = append(p.Path, linkItem{Name: f.Name, Href: href(f)})
	}
	if len(items) > linkItems {
		items = items[:linkItems]
		p.Next = fmt.Sprintf("%s?page=%d", href(folder), page+1)
	}
	if page > 1 {
		p.Previous = fmt.Sprintf("%s?page=%d", href(folder), page-1)
	}
	for _, f := range items {
		item := linkItem{Name: f.Name, Href: href(f), IsDir: f.IsDir}
		if !f.IsDir {
			if item.Size = formatBytes(f.SizeBytes); !f.Downloadable {
				item.Size, item.Href = "Can’t be downloaded", ""
			}
		}
		p.Items = append(p.Items, item)
	}
	sendPage(w, http.StatusOK, p)
}

// linkedFile sends a file through a link.
func (s *Server) linkedFile(w http.ResponseWriter, r *http.Request, link *store.PresignedURL, f *store.File) {
	visit := s.visit(r, link, f)
	// With a limit, only who began a download may ask for the rest of it. A
	// cookie says so: many people can have the same address.
	begun, resume := false, resumeCookie+strconv.FormatInt(f.ID, 10)
	if link.MaxDownloads != nil {
		c, err := r.Cookie(resume)
		begun = err == nil && s.tokens.CheckLink(c.Value, link.ID, resume)
		if link.UsedUp() && !begun {
			linkUsedUp(w, r)
			return
		}
	}
	fail := func(status int, msg string) {
		linkProblem(w, r, status, "This file can't be downloaded now", msg+".")
	}
	content, err := s.pool.FileContent(r.Context(), f)
	if err != nil {
		fail(downloadProblem(f.Name, err))
		return
	}
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	w.Header().Set("Cache-Control", "private, no-cache") // no proxy may answer for us
	serveContent(w, r, f.Name, false, content, func(offset int64) bool {
		if offset > 0 && (begun || link.MaxDownloads == nil) {
			return true
		}
		if !s.countDownload(w, r, link, visit) {
			return false
		}
		if link.MaxDownloads != nil {
			s.setLinkCookie(w, r, s.linkPath(r, link.Token), resume, link.ID, resume, resumeWithin)
		}
		return true
	}, fail)
}

// setLinkCookie remembers something about a visitor of a link, which vouches
// for what (see TokenManager.SignLink).
func (s *Server) setLinkCookie(w http.ResponseWriter, r *http.Request, path, name string, id int64, what string, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: s.tokens.SignLink(id, what, time.Now().Add(ttl)),
		Path: path, MaxAge: int(ttl / time.Second), HttpOnly: true, SameSite: http.SameSiteLaxMode,
		// By how they came here, not by the public URL: a browser would drop it.
		Secure: r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https",
	})
}

// countDownload records a download. Without one left, it answers and returns
// false.
func (s *Server) countDownload(w http.ResponseWriter, r *http.Request, link *store.PresignedURL, v store.Visit) bool {
	counted, err := s.store.CountPresignedDownload(r.Context(), link.ID, v)
	switch {
	case err != nil && r.Context().Err() == nil:
		log.Printf("public link: count a download: %v", err)
		linkProblem(w, r, http.StatusInternalServerError, "Something went wrong", "try again in a moment.")
	case err == nil && !counted:
		linkUsedUp(w, r)
	}
	return err == nil && counted
}

// handlePublicZip sends a linked folder, or one in it, as a ZIP archive.
func (s *Server) handlePublicZip(w http.ResponseWriter, r *http.Request) {
	link, top, ok := s.openLink(w, r)
	if !ok {
		return
	}
	folder := r.URL.Query().Get("folder")
	if folder == "" {
		folder = strconv.FormatInt(top.ID, 10)
	}
	path, ok := s.linkedItem(w, r, top, folder)
	if !ok {
		return
	}
	if link.UsedUp() {
		linkUsedUp(w, r)
		return
	}
	// Before the folder is looked through, which takes time.
	visitor := s.visit(r, link, path[len(path)-1])
	all := "link:" + strconv.FormatInt(link.ID, 10)
	for who, limit := range map[string]int{all: linkZipsAtOnce, all + ":" + visitor.Visitor: zipsAtOnce} {
		release, ok := s.transfers.startZip(who, limit)
		if !ok {
			w.Header().Set(retryAfterHeader, "60")
			linkProblem(w, r, http.StatusTooManyRequests, "Too many downloads at a time", "try again when another one is done.")
			return
		}
		defer release()
	}
	z, status, msg := s.zipOf(r, path[len(path)-1])
	if z == nil {
		linkProblem(w, r, status, "This folder can't be downloaded as a whole", msg+".")
		return
	}
	if r.Method != http.MethodHead {
		visitor.Name += ".zip"
		if !s.countDownload(w, r, link, visitor) {
			return
		}
	}
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	s.writeZip(w, r, z, func() error { return s.linkGoesOn(r, link) })
}

// linkGoesOn says why a download that began may not go on, if so. That the link
// expired or was used up meanwhile is no reason: it began in time.
func (s *Server) linkGoesOn(r *http.Request, link *store.PresignedURL) error {
	now, err := s.store.PresignedByID(r.Context(), link.ID)
	if err != nil {
		return err
	}
	if now.RevokedAt != nil || now.PasswordHash != link.PasswordHash {
		return errors.New("the link was revoked or has another password now")
	}
	ok, err := s.creatorCanSee(r, now)
	if err == nil && !ok {
		err = errors.New("whoever made the link can't open the item any more")
	}
	return err
}
