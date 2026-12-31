// Package dropbox implements the provider.Provider and provider.OAuthProvider
// interfaces for Dropbox, using Dropbox's HTTP API directly (no SDK). Like
// Google Drive, it supports the one-click "Connect" flow: the operator sets an
// instance-wide app key/secret and users authorize accounts in the browser.
package dropbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/unidisk/unidisk/internal/provider"
	"golang.org/x/oauth2"
)

const (
	rpcBase     = "https://api.dropboxapi.com"
	contentBase = "https://content.dropboxapi.com"
)

// dropboxEndpoint is the OAuth2 endpoint for Dropbox.
var dropboxEndpoint = oauth2.Endpoint{
	AuthURL:  "https://www.dropbox.com/oauth2/authorize",
	TokenURL: "https://api.dropboxapi.com/oauth2/token",
}

// Provider implements the storage interfaces for Dropbox.
type Provider struct {
	appKey    string
	appSecret string
}

// New returns a Dropbox provider. Pass the instance app key/secret to enable
// the Connect flow; empty values disable OAuth.
func New(appKey, appSecret string) *Provider {
	return &Provider{appKey: appKey, appSecret: appSecret}
}

func (p *Provider) Name() string  { return "dropbox" }
func (p *Provider) Title() string { return "Dropbox" }

// CredentialSchema declares the manual fallback fields (used when OAuth is not
// configured). The Connect flow stores only the refresh token.
func (p *Provider) CredentialSchema() []provider.CredentialField {
	return []provider.CredentialField{
		{Key: "app_key", Label: "App Key", Type: provider.FieldText, Required: true,
			Help: "From the Dropbox App Console."},
		{Key: "app_secret", Label: "App Secret", Type: provider.FieldPassword, Required: true},
		{Key: "refresh_token", Label: "Refresh Token", Type: provider.FieldPassword, Required: true,
			Help: "Obtain via the OAuth flow with token_access_type=offline."},
	}
}

// oauthConfig builds the OAuth config, preferring per-account key/secret and
// falling back to the instance-wide app credentials (Connect-flow accounts).
func (p *Provider) oauthConfig(creds map[string]string, redirectURI string) *oauth2.Config {
	key := creds["app_key"]
	secret := creds["app_secret"]
	if key == "" {
		key = p.appKey
	}
	if secret == "" {
		secret = p.appSecret
	}
	return &oauth2.Config{
		ClientID:     key,
		ClientSecret: secret,
		Endpoint:     dropboxEndpoint,
		RedirectURL:  redirectURI,
	}
}

// client returns an *http.Client that injects (and refreshes) the access token
// from the stored refresh token.
func (p *Provider) client(ctx context.Context, creds map[string]string) (*http.Client, error) {
	cfg := p.oauthConfig(creds, "")
	if cfg.ClientID == "" || cfg.ClientSecret == "" || creds["refresh_token"] == "" {
		return nil, fmt.Errorf("missing dropbox credentials")
	}
	token := &oauth2.Token{RefreshToken: creds["refresh_token"]}
	return cfg.Client(ctx, token), nil
}

// ---- OAuthProvider ----

func (p *Provider) SupportsOAuth() bool {
	return p.appKey != "" && p.appSecret != ""
}

func (p *Provider) AuthCodeURL(redirectURI, state string) string {
	cfg := p.oauthConfig(nil, redirectURI)
	// token_access_type=offline makes Dropbox return a durable refresh token.
	return cfg.AuthCodeURL(state,
		oauth2.SetAuthURLParam("token_access_type", "offline"))
}

func (p *Provider) ExchangeCode(ctx context.Context, redirectURI, code string) (map[string]string, error) {
	cfg := p.oauthConfig(nil, redirectURI)
	tok, err := cfg.Exchange(ctx, code)
	if err != nil {
		return nil, fmt.Errorf("exchange code: %w", err)
	}
	if tok.RefreshToken == "" {
		return nil, fmt.Errorf("dropbox did not return a refresh token")
	}
	return map[string]string{"refresh_token": tok.RefreshToken}, nil
}

// ---- RPC helpers ----

// rpc calls a JSON-in/JSON-out RPC endpoint and decodes the response into out.
func (p *Provider) rpc(ctx context.Context, c *http.Client, path string, arg any, out any) error {
	var body io.Reader
	if arg != nil {
		b, err := json.Marshal(arg)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rpcBase+path, body)
	if err != nil {
		return err
	}
	if arg != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("dropbox %s: %w", path, provider.ResponseError(resp))
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// ---- Provider operations ----

func (p *Provider) Verify(ctx context.Context, creds map[string]string) (provider.VerifyResult, map[string]string, error) {
	c, err := p.client(ctx, creds)
	if err != nil {
		return provider.VerifyResult{}, nil, err
	}
	var acct struct {
		Email string `json:"email"`
		Name  struct {
			DisplayName string `json:"display_name"`
		} `json:"name"`
	}
	// get_current_account takes a null body.
	if err := p.rpc(ctx, c, "/2/users/get_current_account", nil, &acct); err != nil {
		return provider.VerifyResult{}, nil, fmt.Errorf("verify dropbox: %w", err)
	}
	usage, err := p.usage(ctx, c)
	if err != nil {
		return provider.VerifyResult{}, nil, err
	}
	name := acct.Email
	if name == "" {
		name = acct.Name.DisplayName
	}
	if name == "" {
		name = "Dropbox"
	}
	return provider.VerifyResult{DisplayName: name, Usage: usage}, creds, nil
}

func (p *Provider) Usage(ctx context.Context, creds map[string]string) (provider.Usage, error) {
	c, err := p.client(ctx, creds)
	if err != nil {
		return provider.Usage{}, err
	}
	return p.usage(ctx, c)
}

func (p *Provider) usage(ctx context.Context, c *http.Client) (provider.Usage, error) {
	var space struct {
		Used       int64 `json:"used"`
		Allocation struct {
			Allocated int64 `json:"allocated"`
		} `json:"allocation"`
	}
	if err := p.rpc(ctx, c, "/2/users/get_space_usage", nil, &space); err != nil {
		return provider.Usage{}, err
	}
	return provider.Usage{QuotaBytes: space.Allocation.Allocated, UsedBytes: space.Used}, nil
}

// /2/files/upload takes at most 150 MB, so bodies larger than one chunk go
// through an upload session (which needs no total size up front). The chunk
// must be a multiple of 4 MiB. Variable so tests can use small sizes.
var sessionChunk = 8 << 20

func (p *Provider) Upload(ctx context.Context, creds map[string]string, name string, size int64, r io.Reader) (string, error) {
	c, err := p.client(ctx, creds)
	if err != nil {
		return "", err
	}
	// Files are placed at the app/account root. "add" autorename avoids
	// clobbering; "id:" is returned and reused for download/delete.
	commit := commitAs(name)
	if size >= 0 && size <= int64(sessionChunk) {
		return uploadCall(ctx, c, "/2/files/upload", commit, r)
	}

	buf := make([]byte, sessionChunk)
	n, eof, err := provider.ReadChunk(r, buf)
	if err != nil {
		return "", err
	}
	if eof { // unknown size, and it fit in one chunk after all
		return uploadCall(ctx, c, "/2/files/upload", commit, bytes.NewReader(buf[:n]))
	}

	sessionID, err := startSession(ctx, c, buf[:n])
	if err != nil {
		return "", err
	}
	offset := int64(n)

	// Read one chunk ahead: the last chunk goes with "finish".
	for {
		n, eof, err = provider.ReadChunk(r, buf)
		if err != nil {
			return "", fmt.Errorf("read upload body at byte %d: %w", offset, err)
		}
		if eof {
			id, err := finish(ctx, c, sessionID, offset, buf[:n], commit)
			if err != nil && ctx.Err() == nil {
				provider.LogPossibleOrphan("dropbox", name, err)
			}
			return id, err
		}
		if err := appendChunk(ctx, c, sessionID, offset, buf[:n]); err != nil {
			return "", err
		}
		offset += int64(n)
	}
}

// commitAs says where an upload goes. "add" with autorename avoids clobbering.
func commitAs(name string) map[string]any {
	return map[string]any{
		"path":       "/" + name,
		"mode":       "add",
		"autorename": true,
		"mute":       true,
	}
}

// startSession starts an upload session with its first bytes, if any.
func startSession(ctx context.Context, c *http.Client, first []byte) (string, error) {
	var start struct {
		SessionID string `json:"session_id"`
	}
	err := provider.RetryChunk(ctx, func() error {
		return contentCall(ctx, c, "/2/files/upload_session/start", map[string]any{"close": false}, first, &start)
	}, nil)
	if err != nil {
		return "", fmt.Errorf("upload to dropbox: start session: %w", err)
	}
	if start.SessionID == "" {
		return "", fmt.Errorf("upload to dropbox: no session id")
	}
	return start.SessionID, nil
}

// appendChunk stores the next chunk of a session, also if some of it was
// stored by an earlier try whose answer got lost.
func appendChunk(ctx context.Context, c *http.Client, sessionID string, offset int64, chunk []byte) error {
	start := 0
	err := provider.RetryChunk(ctx, func() error {
		cursor := map[string]any{"session_id": sessionID, "offset": offset + int64(start)}
		err := contentCall(ctx, c, "/2/files/upload_session/append_v2",
			map[string]any{"cursor": cursor, "close": false}, chunk[start:], nil)
		// A retry after a lost response: Dropbox says where it is.
		if correct, ok := incorrectOffset(err); ok {
			switch {
			case correct == offset+int64(len(chunk)):
				return nil // the chunk was stored
			case correct >= offset && correct < offset+int64(len(chunk)):
				// Retry from there; if attempts run out, this is the
				// error reported, so it carries Dropbox's answer.
				start = int(correct - offset)
				se := err.(*provider.StatusError)
				return &provider.StatusError{Code: http.StatusServiceUnavailable, Status: se.Status,
					Body: fmt.Sprintf("resuming at byte %d: %s", correct, se.Body)}
			}
		}
		return err
	}, nil)
	if err != nil {
		return fmt.Errorf("upload to dropbox: append at byte %d: %w", offset, gone(err))
	}
	return nil
}

// finish stores the last chunk of a session and makes it a file. If an earlier
// try stored the chunk but made no file (its answer got lost, or there was no
// space, say), only the latter is left to do.
func finish(ctx context.Context, c *http.Client, sessionID string, offset int64, chunk []byte, commit map[string]any) (string, error) {
	var meta struct {
		ID string `json:"id"`
	}
	end := offset + int64(len(chunk))
	err := provider.RetryChunk(ctx, func() error {
		send := func() error {
			cursor := map[string]any{"session_id": sessionID, "offset": offset}
			return contentCall(ctx, c, "/2/files/upload_session/finish",
				map[string]any{"cursor": cursor, "commit": commit}, chunk, &meta)
		}
		err := send()
		if correct, ok := incorrectOffset(err); ok && correct > offset && correct <= end {
			chunk, offset = chunk[correct-offset:], correct
			err = send()
		}
		return err
	}, nil)
	if err != nil {
		return "", fmt.Errorf("upload to dropbox: finish at byte %d: %w", offset, gone(err))
	}
	return meta.ID, nil
}

// chunkUnit is what Dropbox recommends chunks to be a multiple of, and maxChunk
// the most below its limit of 150 MB for a request.
const (
	chunkUnit = 4 << 20
	maxChunk  = 128 << 20
)

// session is the state of a chunked upload.
type session struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// StartUpload implements provider.ChunkUploader.
func (p *Provider) StartUpload(ctx context.Context, creds map[string]string, name string, _, chunk int64) (string, int64, error) {
	c, err := p.client(ctx, creds)
	if err != nil {
		return "", 0, err
	}
	id, err := startSession(ctx, c, nil)
	if err != nil {
		return "", 0, err
	}
	state, err := json.Marshal(session{ID: id, Name: name})
	return string(state), min(provider.RoundUp(chunk, chunkUnit), maxChunk), err
}

// SendChunk implements provider.ChunkUploader.
func (p *Provider) SendChunk(ctx context.Context, creds map[string]string, state string, offset, size int64, chunk []byte) (string, string, error) {
	c, err := p.client(ctx, creds)
	if err != nil {
		return "", "", err
	}
	var s session
	if err := json.Unmarshal([]byte(state), &s); err != nil {
		return "", "", fmt.Errorf("dropbox upload state: %w", err)
	}
	if offset+int64(len(chunk)) == size {
		id, err := finish(ctx, c, s.ID, offset, chunk, commitAs(s.Name))
		return "", id, err
	}
	return state, "", appendChunk(ctx, c, s.ID, offset, chunk)
}

// AbortUpload implements provider.ChunkUploader. Dropbox has no call for it: a
// session that isn't finished is gone after a week, and takes up no space.
func (p *Provider) AbortUpload(context.Context, map[string]string, string) error { return nil }

// gone marks the answers for a session that doesn't exist any more.
func gone(err error) error {
	var se *provider.StatusError
	if !errors.As(err, &se) || se.Code != http.StatusConflict {
		return err
	}
	var body struct {
		Error struct {
			Tag    string `json:".tag"`
			Lookup struct {
				Tag string `json:".tag"`
			} `json:"lookup_failed"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(se.Body), &body) == nil {
		switch {
		case body.Error.Tag == "not_found", body.Error.Tag == "closed",
			body.Error.Tag == "lookup_failed" && (body.Error.Lookup.Tag == "not_found" || body.Error.Lookup.Tag == "closed"):
			return provider.UploadGone(err)
		}
	}
	return err
}

// uploadCall is the single-request upload.
func uploadCall(ctx context.Context, c *http.Client, path string, arg map[string]any, r io.Reader) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, contentBase+path, r)
	if err != nil {
		return "", err
	}
	argJSON, _ := json.Marshal(arg)
	req.Header.Set("Content-Type", "application/octet-stream")
	// Header values must be ASCII; non-ASCII names are \u-escaped.
	req.Header.Set("Dropbox-API-Arg", provider.ASCIIJSON(argJSON))
	resp, err := c.Do(req)
	if err != nil {
		return "", fmt.Errorf("upload to dropbox: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("upload to dropbox: %s: %s", resp.Status, string(msg))
	}
	var meta struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&meta); err != nil {
		return "", err
	}
	return meta.ID, nil
}

// contentCall POSTs body to a content endpoint with a JSON Dropbox-API-Arg
// and decodes the JSON response into out (if non-nil). Non-2xx responses
// are returned as *provider.StatusError so chunk retries can classify them.
func contentCall(ctx context.Context, c *http.Client, path string, arg map[string]any, body []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, contentBase+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.ContentLength = int64(len(body))
	argJSON, _ := json.Marshal(arg)
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Dropbox-API-Arg", provider.ASCIIJSON(argJSON))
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

// incorrectOffset extracts correct_offset from the error of an append, or of a
// finish, which has it one level deeper.
func incorrectOffset(err error) (int64, bool) {
	var se *provider.StatusError
	if !errors.As(err, &se) || se.Code != http.StatusConflict {
		return 0, false
	}
	type lookup struct {
		Tag           string `json:".tag"`
		CorrectOffset *int64 `json:"correct_offset"`
	}
	var body struct {
		Error struct {
			lookup
			Lookup lookup `json:"lookup_failed"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(se.Body), &body) != nil {
		return 0, false
	}
	at := body.Error.lookup
	if at.Tag == "lookup_failed" {
		at = body.Error.Lookup
	}
	if at.Tag != "incorrect_offset" || at.CorrectOffset == nil {
		return 0, false
	}
	return *at.CorrectOffset, true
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
	argJSON, _ := json.Marshal(map[string]string{"path": remoteID})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, contentBase+"/2/files/download", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Dropbox-API-Arg", string(argJSON))
	if byteRange != "" {
		req.Header.Set("Range", byteRange)
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download from dropbox: %w", err)
	}
	if resp.StatusCode/100 != 2 && resp.StatusCode != http.StatusRequestedRangeNotSatisfiable {
		msg, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return nil, fmt.Errorf("download from dropbox: %s: %s", resp.Status, string(msg))
	}
	return resp, nil
}

func (p *Provider) Delete(ctx context.Context, creds map[string]string, remoteID string) error {
	c, err := p.client(ctx, creds)
	if err != nil {
		return err
	}
	err = p.rpc(ctx, c, "/2/files/delete_v2", map[string]string{"path": remoteID}, nil)
	if err != nil && strings.Contains(err.Error(), "path_lookup/not_found") {
		return nil // already gone
	}
	return err
}

// ListFolder lists the direct children of a folder ("" = the Dropbox root;
// otherwise a folder id such as "id:abc"). Each item's ID is its Dropbox id
// ("id:..."), the same value Upload returns and Download accepts as a path.
func (p *Provider) ListFolder(ctx context.Context, creds map[string]string, folderID, pageToken string) ([]provider.RemoteItem, string, error) {
	if folderID != "" && !strings.HasPrefix(folderID, "id:") {
		return nil, "", fmt.Errorf("invalid dropbox folder id")
	}
	c, err := p.client(ctx, creds)
	if err != nil {
		return nil, "", err
	}
	var res struct {
		Entries []struct {
			Tag            string `json:".tag"`
			ID             string `json:"id"`
			Name           string `json:"name"`
			Size           int64  `json:"size"`
			ClientModified string `json:"client_modified"`
			ServerModified string `json:"server_modified"`
			IsDownloadable *bool  `json:"is_downloadable"`
		} `json:"entries"`
		Cursor  string `json:"cursor"`
		HasMore bool   `json:"has_more"`
	}
	if pageToken == "" {
		err = p.rpc(ctx, c, "/2/files/list_folder", map[string]any{
			"path":            folderID,
			"recursive":       false,
			"include_deleted": false,
			"limit":           2000,
		}, &res)
	} else {
		err = p.rpc(ctx, c, "/2/files/list_folder/continue", map[string]string{"cursor": pageToken}, &res)
	}
	if err != nil {
		if strings.Contains(err.Error(), "path/not_found") {
			return nil, "", provider.ErrFolderNotFound
		}
		return nil, "", fmt.Errorf("list dropbox folder: %w", err)
	}

	items := make([]provider.RemoteItem, 0, len(res.Entries))
	for _, e := range res.Entries {
		if e.Tag != "file" && e.Tag != "folder" {
			continue // "deleted" entries
		}
		it := provider.RemoteItem{ID: e.ID, Name: e.Name, IsDir: e.Tag == "folder"}
		if !it.IsDir {
			it.Size = e.Size
			it.MimeType = provider.MimeByExtension(e.Name)
			it.Downloadable = e.IsDownloadable == nil || *e.IsDownloadable
			// client_modified is the file's own mtime when the client set it;
			// server_modified is when Dropbox last stored a revision.
			it.ModifiedAt = parseTime(e.ClientModified)
			if it.ModifiedAt.IsZero() {
				it.ModifiedAt = parseTime(e.ServerModified)
			}
		}
		items = append(items, it)
	}
	next := ""
	if res.HasMore {
		next = res.Cursor
	}
	return items, next, nil
}

func parseTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// Statter implements provider.Statter.
func (p *Provider) Statter(ctx context.Context, creds map[string]string) (provider.Stat, error) {
	c, err := p.client(ctx, creds)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, remoteID string) (provider.ObjectInfo, error) {
		var meta struct {
			Size        int64  `json:"size"`
			ContentHash string `json:"content_hash"`
		}
		err = p.rpc(ctx, c, "/2/files/get_metadata", map[string]string{"path": remoteID}, &meta)
		if err != nil {
			var se *provider.StatusError
			if errors.As(err, &se) && se.Code == http.StatusConflict && strings.Contains(se.Body, "path/not_found") {
				return provider.ObjectInfo{}, provider.ErrObjectNotFound
			}
			return provider.ObjectInfo{}, err
		}
		info := provider.ObjectInfo{Size: meta.Size}
		if meta.ContentHash != "" {
			info.Hash = "dropbox:" + meta.ContentHash
		}
		return info, nil
	}, nil
}
