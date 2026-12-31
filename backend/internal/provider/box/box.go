// Package box implements the storage provider interfaces for Box via its REST
// API, using the same OAuth "Connect" flow as the other cloud providers.
package box

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/unidisk/unidisk/internal/provider"
	"golang.org/x/oauth2"
)

const (
	apiBase    = "https://api.box.com/2.0"
	uploadBase = "https://upload.box.com/api/2.0"
)

var boxEndpoint = oauth2.Endpoint{
	AuthURL:  "https://account.box.com/api/oauth2/authorize",
	TokenURL: "https://api.box.com/oauth2/token",
}

type Provider struct {
	clientID     string
	clientSecret string
}

func New(clientID, clientSecret string) *Provider {
	return &Provider{clientID: clientID, clientSecret: clientSecret}
}

func (p *Provider) Name() string  { return "box" }
func (p *Provider) Title() string { return "Box" }

func (p *Provider) CredentialSchema() []provider.CredentialField {
	return []provider.CredentialField{
		{Key: "client_id", Label: "Client ID", Type: provider.FieldText, Required: true,
			Help: "From the Box Developer Console."},
		{Key: "client_secret", Label: "Client Secret", Type: provider.FieldPassword, Required: true},
		{Key: "refresh_token", Label: "Refresh Token", Type: provider.FieldPassword, Required: true},
	}
}

func (p *Provider) oauthConfig(creds map[string]string, redirectURI string) *oauth2.Config {
	id := creds["client_id"]
	secret := creds["client_secret"]
	if id == "" {
		id = p.clientID
	}
	if secret == "" {
		secret = p.clientSecret
	}
	return &oauth2.Config{
		ClientID:     id,
		ClientSecret: secret,
		Endpoint:     boxEndpoint,
		RedirectURL:  redirectURI,
	}
}

func (p *Provider) client(ctx context.Context, creds map[string]string) (*http.Client, error) {
	cfg := p.oauthConfig(creds, "")
	if cfg.ClientID == "" || cfg.ClientSecret == "" || creds["refresh_token"] == "" {
		return nil, fmt.Errorf("missing box credentials")
	}
	// Never refresh implicitly: the pool refreshes up front via
	// FreshCredentials and persists the rotated token.
	return provider.StaticClient(ctx, creds), nil
}

// FreshCredentials implements provider.TokenRefresher. Box refresh tokens are single-use, so
// every refresh must be persisted or the account eventually stops working.
func (p *Provider) FreshCredentials(ctx context.Context, creds map[string]string) (map[string]string, bool, error) {
	cfg := p.oauthConfig(creds, "")
	if cfg.ClientID == "" || cfg.ClientSecret == "" || creds["refresh_token"] == "" {
		return nil, false, fmt.Errorf("missing box credentials")
	}
	return provider.RefreshIfNeeded(ctx, cfg, creds)
}

// ---- OAuthProvider ----

func (p *Provider) SupportsOAuth() bool {
	return p.clientID != "" && p.clientSecret != ""
}

func (p *Provider) AuthCodeURL(redirectURI, state string) string {
	return p.oauthConfig(nil, redirectURI).AuthCodeURL(state)
}

func (p *Provider) ExchangeCode(ctx context.Context, redirectURI, code string) (map[string]string, error) {
	tok, err := p.oauthConfig(nil, redirectURI).Exchange(ctx, code)
	if err != nil {
		return nil, fmt.Errorf("exchange code: %w", err)
	}
	if tok.RefreshToken == "" {
		return nil, fmt.Errorf("box did not return a refresh token")
	}
	return provider.CredsWithToken(map[string]string{}, tok), nil
}

// ---- Provider operations ----

func (p *Provider) Verify(ctx context.Context, creds map[string]string) (provider.VerifyResult, map[string]string, error) {
	// Refresh first: the returned (possibly rotated) credentials are what the
	// caller persists for the new account.
	creds, _, err := p.FreshCredentials(ctx, creds)
	if err != nil {
		return provider.VerifyResult{}, nil, err
	}
	c, err := p.client(ctx, creds)
	if err != nil {
		return provider.VerifyResult{}, nil, err
	}
	var me struct {
		Login       string `json:"login"`
		Name        string `json:"name"`
		SpaceAmount int64  `json:"space_amount"`
		SpaceUsed   int64  `json:"space_used"`
	}
	if err := getJSON(ctx, c, apiBase+"/users/me", &me); err != nil {
		return provider.VerifyResult{}, nil, fmt.Errorf("verify box: %w", err)
	}
	name := me.Login
	if name == "" {
		name = me.Name
	}
	if name == "" {
		name = "Box"
	}
	return provider.VerifyResult{
		DisplayName: name,
		Usage:       provider.Usage{QuotaBytes: me.SpaceAmount, UsedBytes: me.SpaceUsed},
	}, creds, nil
}

func (p *Provider) Usage(ctx context.Context, creds map[string]string) (provider.Usage, error) {
	c, err := p.client(ctx, creds)
	if err != nil {
		return provider.Usage{}, err
	}
	var me struct {
		SpaceAmount int64 `json:"space_amount"`
		SpaceUsed   int64 `json:"space_used"`
	}
	if err := getJSON(ctx, c, apiBase+"/users/me", &me); err != nil {
		return provider.Usage{}, err
	}
	return provider.Usage{QuotaBytes: me.SpaceAmount, UsedBytes: me.SpaceUsed}, nil
}

// Box's single upload takes at most 50 MB; above that, files go through a
// chunked upload session (which Box accepts from 20 MB and which needs the
// total size up front). Variable so tests can use small sizes.
var simpleMax int64 = 48 << 20

func (p *Provider) Upload(ctx context.Context, creds map[string]string, name string, size int64, r io.Reader) (string, error) {
	c, err := p.client(ctx, creds)
	if err != nil {
		return "", err
	}
	// A session needs the total size up front, so a body of unknown size
	// (no Content-Length) streams through the single upload as before,
	// within Box's 50 MB limit for it.
	if size > simpleMax {
		return provider.SendAll(ctx, p, creds, name, size, 0, r) // Box picks the size of the parts
	}
	return simpleUpload(ctx, c, freeName(ctx, c, name, size), r)
}

// freeName returns name, or if the folder all uploads go to has an item of that
// name already, one that's free: Box refuses a second one, unlike the other
// providers. UniDisk shows its own name for the file either way. The body can
// only be sent once, so it's asked first; if asking fails, the upload says why.
func freeName(ctx context.Context, c *http.Client, name string, size int64) string {
	ask := map[string]any{"name": name, "parent": map[string]string{"id": "0"}}
	if size >= 0 {
		ask["size"] = size
	}
	body, _ := json.Marshal(ask)
	err := doJSON(ctx, c, http.MethodOptions, apiBase+"/files/content", nil, body, nil)
	var se *provider.StatusError
	if !errors.As(err, &se) || se.Code != http.StatusConflict {
		return name
	}
	mark := make([]byte, 4)
	_, _ = rand.Read(mark)
	ext := path.Ext(name)
	if ext == name || len(ext) > 20 {
		ext = ""
	}
	base := []rune(strings.TrimSuffix(name, ext))
	suffix := fmt.Sprintf(" (%x)%s", mark, ext)
	base = base[:min(len(base), 255-len([]rune(suffix)))] // Box's limit
	return string(base) + suffix
}

// session is the state of a chunked upload. Box chooses the size of its parts,
// and wants each part's SHA-1 and, to commit them, the whole file's.
type session struct {
	Part   string            `json:"part"` // where parts are sent
	Commit string            `json:"commit"`
	Abort  string            `json:"abort"`
	Parts  []json.RawMessage `json:"parts"` // as Box described them
	SHA1   []byte            `json:"sha1"`  // of the parts so far, not finished
}

func (s *session) encode() string {
	b, _ := json.Marshal(s)
	return string(b)
}

func decodeSession(state string) (*session, hash.Hash, error) {
	var s session
	if err := json.Unmarshal([]byte(state), &s); err != nil {
		return nil, nil, fmt.Errorf("box upload state: %w", err)
	}
	whole := sha1.New()
	if err := whole.(encoding.BinaryUnmarshaler).UnmarshalBinary(s.SHA1); err != nil {
		return nil, nil, fmt.Errorf("box upload state: %w", err)
	}
	return &s, whole, nil
}

func sha1State(h hash.Hash) []byte {
	b, _ := h.(encoding.BinaryMarshaler).MarshalBinary() // never fails for SHA-1
	return b
}

// StartUpload implements provider.ChunkUploader.
func (p *Provider) StartUpload(ctx context.Context, creds map[string]string, name string, size, _ int64) (string, int64, error) {
	c, err := p.client(ctx, creds)
	if err != nil {
		return "", 0, err
	}
	return startSession(ctx, c, freeName(ctx, c, name, size), size)
}

func startSession(ctx context.Context, c *http.Client, name string, size int64) (string, int64, error) {
	var sess struct {
		PartSize  int64 `json:"part_size"`
		Endpoints struct {
			UploadPart string `json:"upload_part"`
			Commit     string `json:"commit"`
			Abort      string `json:"abort"`
		} `json:"session_endpoints"`
	}
	body, _ := json.Marshal(map[string]any{"folder_id": "0", "file_size": size, "file_name": name})
	if err := doJSON(ctx, c, http.MethodPost, uploadBase+"/files/upload_sessions", nil, body, &sess); err != nil {
		return "", 0, fmt.Errorf("start box upload session: %w", err)
	}
	// The endpoints get the account's bearer token: only accept Box's own.
	for _, u := range []string{sess.Endpoints.UploadPart, sess.Endpoints.Commit, sess.Endpoints.Abort} {
		if !strings.HasPrefix(u, uploadBase+"/") {
			return "", 0, fmt.Errorf("box returned an unexpected upload session endpoint")
		}
	}
	// Box picks the part size (8–32 MiB in practice); one part is held in
	// memory, so refuse anything unreasonable.
	if sess.PartSize <= 0 || sess.PartSize > 128<<20 {
		return "", 0, fmt.Errorf("box returned an invalid part size %d", sess.PartSize)
	}
	st := session{Part: sess.Endpoints.UploadPart, Commit: sess.Endpoints.Commit, Abort: sess.Endpoints.Abort, SHA1: sha1State(sha1.New())}
	return st.encode(), sess.PartSize, nil
}

// SendChunk implements provider.ChunkUploader. Sending an identical part again
// is harmless in Box, and so is committing again.
func (p *Provider) SendChunk(ctx context.Context, creds map[string]string, state string, off, size int64, chunk []byte) (string, string, error) {
	c, err := p.client(ctx, creds)
	if err != nil {
		return "", "", err
	}
	s, whole, err := decodeSession(state)
	if err != nil {
		return "", "", err
	}
	whole.Write(chunk)
	sum := sha1.Sum(chunk)
	end := off + int64(len(chunk))
	headers := map[string]string{
		"Digest":        "sha=" + base64.StdEncoding.EncodeToString(sum[:]),
		"Content-Range": fmt.Sprintf("bytes %d-%d/%d", off, end-1, size),
		"Content-Type":  "application/octet-stream",
	}
	var res struct {
		Part json.RawMessage `json:"part"`
	}
	err = provider.RetryChunk(ctx, func() error {
		return doJSON(ctx, c, http.MethodPut, s.Part, headers, chunk, &res)
	}, nil)
	if err != nil {
		return "", "", fmt.Errorf("upload to box at byte %d of %d: %w", off, size, gone(err))
	}
	s.Parts = append(s.Parts, res.Part)
	if end == size {
		id, err := commit(ctx, c, s, whole.Sum(nil))
		return "", id, err
	}
	s.SHA1 = sha1State(whole)
	return s.encode(), "", nil
}

// AbortUpload implements provider.ChunkUploader.
func (p *Provider) AbortUpload(ctx context.Context, creds map[string]string, state string) error {
	c, err := p.client(ctx, creds)
	if err != nil {
		return err
	}
	s, _, err := decodeSession(state)
	if err != nil {
		return err
	}
	if err := gone(doJSON(ctx, c, http.MethodDelete, s.Abort, nil, nil, nil)); err != nil && !errors.Is(err, provider.ErrUploadGone) {
		return fmt.Errorf("abort box upload: %w", err)
	}
	return nil
}

// gone marks the answers for a session that doesn't exist any more.
func gone(err error) error {
	var se *provider.StatusError
	if errors.As(err, &se) && (se.Code == http.StatusNotFound || se.Code == http.StatusGone) {
		return provider.UploadGone(err)
	}
	return err
}

// commit makes the parts a file and returns its id.
func commit(ctx context.Context, c *http.Client, s *session, sha1 []byte) (string, error) {
	body, _ := json.Marshal(map[string]any{"parts": s.Parts})
	headers := map[string]string{"Digest": "sha=" + base64.StdEncoding.EncodeToString(sha1)}
	// Box may answer 202 while it assembles large files; keep polling for a
	// while. A failed commit request is retried like a part (network
	// errors, 429, 5xx) rather than throwing the uploaded parts away.
	deadline := time.Now().Add(commitPatience)
	for {
		var out struct {
			Entries []struct {
				ID string `json:"id"`
			} `json:"entries"`
		}
		var busy bool
		var retryAfter time.Duration
		err := provider.RetryChunk(ctx, func() error {
			var err error
			busy, retryAfter, err = commitSession(ctx, c, s.Commit, headers, body, &out)
			return err
		}, nil)
		if err != nil {
			return "", fmt.Errorf("commit box upload: %w", gone(err))
		}
		if !busy {
			if len(out.Entries) == 0 {
				return "", fmt.Errorf("box upload returned no file id")
			}
			return out.Entries[0].ID, nil
		}
		// 202: Box is still assembling the parts.
		if time.Now().After(deadline) {
			return "", fmt.Errorf("commit box upload: still processing after %s", commitPatience)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(retryAfter):
		}
	}
}

// commitSession posts the commit. busy is true when Box answers 202 (parts
// still being processed); the caller waits retryAfter and commits again.
func commitSession(ctx context.Context, c *http.Client, endpoint string, headers map[string]string, body []byte, out any) (busy bool, retryAfter time.Duration, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return false, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		return false, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusAccepted {
		wait := 2 * time.Second
		if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 && s <= 60 {
			wait = time.Duration(s) * time.Second
		}
		return true, commitWait(wait), nil
	}
	if resp.StatusCode/100 != 2 {
		return false, 0, provider.ResponseError(resp)
	}
	return false, 0, json.NewDecoder(resp.Body).Decode(out)
}

// commitPatience is how long a 202 "still processing" commit is polled.
const commitPatience = 15 * time.Minute

// commitWait maps Box's requested wait; tests replace it.
var commitWait = func(d time.Duration) time.Duration { return d }

// doJSON sends body (raw bytes, may be nil) with headers and decodes a JSON
// response into out (if non-nil). Non-2xx → *provider.StatusError.
func doJSON(ctx context.Context, c *http.Client, method, endpoint string, headers map[string]string, body []byte, out any) error {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.ContentLength = int64(len(body))
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return provider.ResponseError(resp)
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// simpleUpload is Box's single multipart upload (up to 50 MB).
func simpleUpload(ctx context.Context, c *http.Client, name string, r io.Reader) (string, error) {
	// Box upload is multipart: an "attributes" JSON part (name + parent) then
	// the file part. We pipe so the body streams rather than buffering.
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		attrs := fmt.Sprintf(`{"name":%q,"parent":{"id":"0"}}`, name)
		_ = mw.WriteField("attributes", attrs)
		part, err := mw.CreateFormFile("file", name)
		if err == nil {
			_, err = io.Copy(part, r)
		}
		if err != nil {
			mw.Close()
			pw.CloseWithError(err)
			return
		}
		pw.CloseWithError(mw.Close())
	}()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, uploadBase+"/files/content", pr)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := c.Do(req)
	if err != nil {
		return "", fmt.Errorf("upload to box: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("upload to box: %s: %s", resp.Status, string(msg))
	}
	var result struct {
		Entries []struct {
			ID string `json:"id"`
		} `json:"entries"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", err
	}
	if len(result.Entries) == 0 {
		return "", fmt.Errorf("box upload returned no file id")
	}
	return result.Entries[0].ID, nil
}

func (p *Provider) Download(ctx context.Context, creds map[string]string, remoteID string) (io.ReadCloser, error) {
	resp, err := p.get(ctx, creds, remoteID, "")
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// DownloadRange implements provider.RangeReader.
func (p *Provider) DownloadRange(ctx context.Context, creds map[string]string, remoteID string, offset, length, size int64) (io.ReadCloser, error) {
	resp, err := p.get(ctx, creds, remoteID, provider.RangeHeader(offset, length))
	if err != nil {
		return nil, err
	}
	return provider.RangeBody(resp, offset, length, size)
}

// get requests an object, or the part of it that the Range header names. An
// answer that the part doesn't exist isn't an error here.
func (p *Provider) get(ctx context.Context, creds map[string]string, remoteID, byteRange string) (*http.Response, error) {
	c, err := p.client(ctx, creds)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		fmt.Sprintf("%s/files/%s/content", apiBase, remoteID), nil)
	if err != nil {
		return nil, err
	}
	if byteRange != "" {
		req.Header.Set("Range", byteRange)
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download from box: %w", err)
	}
	if resp.StatusCode/100 != 2 && resp.StatusCode != http.StatusRequestedRangeNotSatisfiable {
		msg, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return nil, fmt.Errorf("download from box: %s: %s", resp.Status, string(msg))
	}
	return resp, nil
}

func (p *Provider) Delete(ctx context.Context, creds map[string]string, remoteID string) error {
	c, err := p.client(ctx, creds)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete,
		fmt.Sprintf("%s/files/%s", apiBase, remoteID), nil)
	if err != nil {
		return err
	}
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("delete from box: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil // already gone
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("delete from box: %w", provider.ResponseError(resp))
	}
	return nil
}

func getJSON(ctx context.Context, c *http.Client, urlStr string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, urlStr, nil)
	if err != nil {
		return err
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(resp.Body)
		return &provider.StatusError{Code: resp.StatusCode, Status: resp.Status, Body: string(msg)}
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// ListFolder lists the direct children of a folder ("" = the root, Box
// folder "0"). Box ids are numeric; files and folders have separate id
// spaces, so folders are keyed as "d<id>" while file ids stay plain (the same
// value Upload returns and Download takes).
func (p *Provider) ListFolder(ctx context.Context, creds map[string]string, folderID, pageToken string) ([]provider.RemoteItem, string, error) {
	boxID := "0"
	if folderID != "" {
		boxID = strings.TrimPrefix(folderID, "d")
		if !strings.HasPrefix(folderID, "d") || !numeric(boxID) {
			return nil, "", fmt.Errorf("invalid box folder id")
		}
	}
	c, err := p.client(ctx, creds)
	if err != nil {
		return nil, "", err
	}
	q := url.Values{}
	q.Set("fields", "id,type,name,size,created_at,modified_at,content_modified_at")
	q.Set("limit", "1000")
	q.Set("usemarker", "true")
	if pageToken != "" {
		q.Set("marker", pageToken)
	}
	var res struct {
		Entries []struct {
			Type              string `json:"type"`
			ID                string `json:"id"`
			Name              string `json:"name"`
			Size              int64  `json:"size"`
			CreatedAt         string `json:"created_at"`
			ModifiedAt        string `json:"modified_at"`
			ContentModifiedAt string `json:"content_modified_at"`
		} `json:"entries"`
		NextMarker string `json:"next_marker"`
	}
	if err := getJSON(ctx, c, fmt.Sprintf("%s/folders/%s/items?%s", apiBase, boxID, q.Encode()), &res); err != nil {
		if provider.IsNotFound(err) {
			return nil, "", provider.ErrFolderNotFound
		}
		return nil, "", fmt.Errorf("list box folder: %w", err)
	}

	items := make([]provider.RemoteItem, 0, len(res.Entries))
	for _, e := range res.Entries {
		if !numeric(e.ID) {
			continue
		}
		switch e.Type {
		case "folder":
			items = append(items, provider.RemoteItem{
				ID: "d" + e.ID, Name: e.Name, IsDir: true,
				CreatedAt: parseTime(e.CreatedAt), ModifiedAt: parseTime(e.ModifiedAt),
			})
		case "file":
			modified := parseTime(e.ContentModifiedAt)
			if modified.IsZero() {
				modified = parseTime(e.ModifiedAt)
			}
			items = append(items, provider.RemoteItem{
				ID: e.ID, Name: e.Name, Size: e.Size,
				MimeType:     provider.MimeByExtension(e.Name),
				CreatedAt:    parseTime(e.CreatedAt),
				ModifiedAt:   modified,
				Downloadable: true,
			})
		}
		// "web_link" bookmarks have no content and are skipped.
	}
	return items, res.NextMarker, nil
}

func numeric(s string) bool {
	if s == "" || len(s) > 32 {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func parseTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// Statter implements provider.Statter. Items in the trash aren't found.
func (p *Provider) Statter(ctx context.Context, creds map[string]string) (provider.Stat, error) {
	c, err := p.client(ctx, creds)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, remoteID string) (provider.ObjectInfo, error) {
		var file struct {
			Size int64  `json:"size"`
			SHA1 string `json:"sha1"`
		}
		err = getJSON(ctx, c, fmt.Sprintf("%s/files/%s?fields=size,sha1", apiBase, remoteID), &file)
		if code := errorCode(err); provider.IsNotFound(err) && (code == "not_found" || code == "trashed") {
			return provider.ObjectInfo{}, provider.ErrObjectNotFound
		}
		if err != nil {
			return provider.ObjectInfo{}, fmt.Errorf("stat in box: %w", err)
		}
		info := provider.ObjectInfo{Size: file.Size}
		if file.SHA1 != "" {
			info.Hash = "sha1:" + file.SHA1
		}
		return info, nil
	}, nil
}

// errorCode returns the code in Box's answer, or "".
func errorCode(err error) string {
	var body struct {
		Code string `json:"code"`
	}
	var se *provider.StatusError
	if errors.As(err, &se) {
		_ = json.Unmarshal([]byte(se.Body), &body)
	}
	return body.Code
}
