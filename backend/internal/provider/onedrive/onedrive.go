// Package onedrive implements the storage provider interfaces for Microsoft
// OneDrive via the Microsoft Graph API. It uses the same OAuth "Connect" flow
// as Google Drive and Dropbox: the operator sets an instance-wide client
// id/secret, and users authorize accounts in the browser.
package onedrive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/unidisk/unidisk/internal/provider"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/microsoft"
)

const graphBase = "https://graph.microsoft.com/v1.0"

// scopes: Files.ReadWrite for file ops, offline_access for a refresh token,
// User.Read to read the account's display name/email.
var scopes = []string{"Files.ReadWrite", "offline_access", "User.Read"}

// Provider implements Provider + OAuthProvider for OneDrive.
type Provider struct {
	clientID     string
	clientSecret string
}

func New(clientID, clientSecret string) *Provider {
	return &Provider{clientID: clientID, clientSecret: clientSecret}
}

func (p *Provider) Name() string  { return "onedrive" }
func (p *Provider) Title() string { return "OneDrive" }

func (p *Provider) CredentialSchema() []provider.CredentialField {
	return []provider.CredentialField{
		{Key: "client_id", Label: "Application (client) ID", Type: provider.FieldText, Required: true,
			Help: "From the Azure portal app registration."},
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
		// "common" tenant lets both personal and work/school accounts sign in.
		Endpoint:    microsoft.AzureADEndpoint("common"),
		RedirectURL: redirectURI,
		Scopes:      scopes,
	}
}

func (p *Provider) client(ctx context.Context, creds map[string]string) (*http.Client, error) {
	cfg := p.oauthConfig(creds, "")
	if cfg.ClientID == "" || cfg.ClientSecret == "" || creds["refresh_token"] == "" {
		return nil, fmt.Errorf("missing onedrive credentials")
	}
	// Never refresh implicitly: the pool refreshes up front via
	// FreshCredentials and persists the rotated token.
	return provider.StaticClient(ctx, creds), nil
}

// FreshCredentials implements provider.TokenRefresher. Microsoft rotates refresh tokens, so
// every refresh must be persisted or the account eventually stops working.
func (p *Provider) FreshCredentials(ctx context.Context, creds map[string]string) (map[string]string, bool, error) {
	cfg := p.oauthConfig(creds, "")
	if cfg.ClientID == "" || cfg.ClientSecret == "" || creds["refresh_token"] == "" {
		return nil, false, fmt.Errorf("missing onedrive credentials")
	}
	return provider.RefreshIfNeeded(ctx, cfg, creds)
}

// ---- OAuthProvider ----

func (p *Provider) SupportsOAuth() bool {
	return p.clientID != "" && p.clientSecret != ""
}

func (p *Provider) AuthCodeURL(redirectURI, state string) string {
	cfg := p.oauthConfig(nil, redirectURI)
	return cfg.AuthCodeURL(state, oauth2.AccessTypeOffline,
		oauth2.SetAuthURLParam("prompt", "consent"))
}

func (p *Provider) ExchangeCode(ctx context.Context, redirectURI, code string) (map[string]string, error) {
	cfg := p.oauthConfig(nil, redirectURI)
	tok, err := cfg.Exchange(ctx, code)
	if err != nil {
		return nil, fmt.Errorf("exchange code: %w", err)
	}
	if tok.RefreshToken == "" {
		return nil, fmt.Errorf("onedrive did not return a refresh token")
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
		UserPrincipalName string `json:"userPrincipalName"`
		DisplayName       string `json:"displayName"`
	}
	if err := getJSON(ctx, c, graphBase+"/me", &me); err != nil {
		return provider.VerifyResult{}, nil, fmt.Errorf("verify onedrive: %w", err)
	}
	usage, err := p.usage(ctx, c)
	if err != nil {
		return provider.VerifyResult{}, nil, err
	}
	name := me.UserPrincipalName
	if name == "" {
		name = me.DisplayName
	}
	if name == "" {
		name = "OneDrive"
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
	var drive struct {
		Quota struct {
			Total int64 `json:"total"`
			Used  int64 `json:"used"`
		} `json:"quota"`
	}
	if err := getJSON(ctx, c, graphBase+"/me/drive", &drive); err != nil {
		return provider.Usage{}, err
	}
	return provider.Usage{QuotaBytes: drive.Quota.Total, UsedBytes: drive.Quota.Used}, nil
}

// Uploads up to simpleMax bytes use one request; larger ones an upload
// session (Graph's simple upload is limited to ~250 MB and Microsoft
// recommends sessions above 4 MB). sessionChunk must be a multiple of
// 320 KiB. Variables so tests can use small sizes.
var (
	simpleMax    int64 = 4 << 20
	sessionChunk int64 = 10 << 20
	chunkUnit    int64 = 320 << 10
)

func (p *Provider) Upload(ctx context.Context, creds map[string]string, name string, size int64, r io.Reader) (string, error) {
	c, err := p.client(ctx, creds)
	if err != nil {
		return "", err
	}
	// A session needs the total size up front, so a body of unknown size
	// (no Content-Length) streams through the single request as before,
	// within Graph's ~250 MB limit for it.
	if size < 0 || size <= simpleMax {
		return simpleUpload(ctx, c, name, r)
	}
	return provider.SendAll(ctx, p, creds, name, size, sessionChunk, r)
}

// simpleUpload PUTs the whole body to the item content.
func simpleUpload(ctx context.Context, c *http.Client, name string, r io.Reader) (string, error) {
	// conflictBehavior=rename is essential: Graph's default for this call is
	// "replace", which would silently overwrite any existing file of the same
	// name in the user's OneDrive root — including files UniDisk never created.
	endpoint := fmt.Sprintf("%s/me/drive/root:/%s:/content?@microsoft.graph.conflictBehavior=rename",
		graphBase, url.PathEscape(name))
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, endpoint, r)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := c.Do(req)
	if err != nil {
		return "", fmt.Errorf("upload to onedrive: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("upload to onedrive: %s: %s", resp.Status, string(msg))
	}
	var item struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&item); err != nil {
		return "", err
	}
	return item.ID, nil
}

// StartUpload implements provider.ChunkUploader with a Graph upload session. The
// state is its address, which works without signing in.
func (p *Provider) StartUpload(ctx context.Context, creds map[string]string, name string, size, chunk int64) (string, int64, error) {
	c, err := p.client(ctx, creds)
	if err != nil {
		return "", 0, err
	}
	create := fmt.Sprintf("%s/me/drive/root:/%s:/createUploadSession", graphBase, url.PathEscape(name))
	body := strings.NewReader(`{"item":{"@microsoft.graph.conflictBehavior":"rename"}}`)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, create, body)
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("start onedrive upload session: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return "", 0, fmt.Errorf("start onedrive upload session: %w", provider.ResponseError(resp))
	}
	var sess struct {
		UploadURL string `json:"uploadUrl"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&sess); err != nil {
		return "", 0, fmt.Errorf("start onedrive upload session: %w", err)
	}
	// The upload URL is pre-authenticated; it must be HTTPS, and it gets no
	// bearer token (Graph rejects one there, and it must not leak).
	if u, err := url.Parse(sess.UploadURL); err != nil || u.Scheme != "https" || u.Host == "" {
		return "", 0, fmt.Errorf("onedrive returned an invalid upload URL")
	}
	return sess.UploadURL, min(provider.RoundUp(chunk, chunkUnit), maxChunk), nil
}

// SendChunk implements provider.ChunkUploader. After a failure it asks the
// session how far it got.
func (p *Provider) SendChunk(ctx context.Context, _ map[string]string, uploadURL string, off, size int64, chunk []byte) (string, string, error) {
	plain := provider.PlainClient(ctx)
	end := off + int64(len(chunk))
	start := 0 // first byte of the chunk still to send
	var id string
	stored := func() (bool, error) {
		next, err := nextExpected(ctx, plain, uploadURL)
		if err != nil {
			return false, err
		}
		switch {
		case next < 0:
			// The session expects nothing more, yet we never got the
			// item back: resend and let Graph's answer decide.
			start = 0
		case next >= end:
			return true, nil // this whole range is already stored
		case next >= off:
			start = int(next - off) // resend only what is missing
		default:
			return false, fmt.Errorf("upload session expects byte %d but %d were already confirmed", next, off)
		}
		return false, nil
	}
	send := func() error {
		var err error
		id, err = putRange(ctx, plain, uploadURL, chunk[start:], off+int64(start), size)
		var se *provider.StatusError
		if errors.As(err, &se) && se.Code == http.StatusRequestedRangeNotSatisfiable {
			// Some of it was stored by an earlier try whose answer got lost.
			switch done, serr := stored(); {
			case serr != nil:
				return err
			case done:
				return nil
			case start > 0:
				id, err = putRange(ctx, plain, uploadURL, chunk[start:], off+int64(start), size)
			}
		}
		return err
	}
	if err := provider.RetryChunk(ctx, send, stored); err != nil {
		var se *provider.StatusError
		if errors.As(err, &se) && (se.Code == http.StatusNotFound || se.Code == http.StatusGone) {
			err = provider.UploadGone(err)
		}
		return "", "", fmt.Errorf("upload to onedrive at byte %d of %d: %w", off, size, err)
	}
	if end == size && id == "" {
		return "", "", fmt.Errorf("onedrive upload session finished without an item id")
	}
	return uploadURL, id, nil
}

// maxChunk is the largest multiple of chunkUnit below Graph's limit of 60 MiB
// for one request.
const maxChunk = 191 * 320 << 10

// putRange uploads one byte range. The final range's response carries the
// created item; earlier ones answer 202 Accepted.
func putRange(ctx context.Context, c *http.Client, uploadURL string, chunk []byte, off, size int64) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, uploadURL, bytes.NewReader(chunk))
	if err != nil {
		return "", err
	}
	req.ContentLength = int64(len(chunk))
	req.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", off, off+int64(len(chunk))-1, size))
	resp, err := c.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return "", provider.ResponseError(resp)
	}
	if resp.StatusCode == http.StatusAccepted {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return "", nil
	}
	var item struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&item); err != nil {
		return "", err
	}
	return item.ID, nil
}

// nextExpected asks an upload session which byte it expects next; -1 if it
// expects nothing more.
func nextExpected(ctx context.Context, c *http.Client, uploadURL string) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uploadURL, nil)
	if err != nil {
		return 0, err
	}
	resp, err := c.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return 0, provider.ResponseError(resp)
	}
	var st struct {
		NextExpectedRanges []string `json:"nextExpectedRanges"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		return 0, err
	}
	if len(st.NextExpectedRanges) == 0 {
		return -1, nil
	}
	var next int64
	if _, err := fmt.Sscanf(st.NextExpectedRanges[0], "%d", &next); err != nil {
		return 0, fmt.Errorf("unexpected range %q", st.NextExpectedRanges[0])
	}
	return next, nil
}

// AbortUpload implements provider.ChunkUploader.
func (p *Provider) AbortUpload(ctx context.Context, _ map[string]string, uploadURL string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, uploadURL, nil)
	if err != nil {
		return err
	}
	resp, err := provider.PlainClient(ctx).Do(req)
	if err != nil {
		return fmt.Errorf("abort onedrive upload: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 && resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusGone {
		return fmt.Errorf("abort onedrive upload: %w", provider.ResponseError(resp))
	}
	return nil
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
	endpoint := fmt.Sprintf("%s/me/drive/items/%s/content", graphBase, url.PathEscape(remoteID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	if byteRange != "" {
		req.Header.Set("Range", byteRange)
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download from onedrive: %w", err)
	}
	if resp.StatusCode/100 != 2 && resp.StatusCode != http.StatusRequestedRangeNotSatisfiable {
		msg, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return nil, fmt.Errorf("download from onedrive: %s: %s", resp.Status, string(msg))
	}
	return resp, nil
}

func (p *Provider) Delete(ctx context.Context, creds map[string]string, remoteID string) error {
	c, err := p.client(ctx, creds)
	if err != nil {
		return err
	}
	endpoint := fmt.Sprintf("%s/me/drive/items/%s", graphBase, url.PathEscape(remoteID))
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, endpoint, nil)
	if err != nil {
		return err
	}
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("delete from onedrive: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil // already gone
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("delete from onedrive: %w", provider.ResponseError(resp))
	}
	return nil
}

// getJSON performs a GET and decodes a JSON response into out.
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

// ListFolder lists the direct children of a folder ("" = the drive root).
// Graph pages with an absolute @odata.nextLink, which is used as the page
// token; only links back to Graph are followed.
func (p *Provider) ListFolder(ctx context.Context, creds map[string]string, folderID, pageToken string) ([]provider.RemoteItem, string, error) {
	c, err := p.client(ctx, creds)
	if err != nil {
		return nil, "", err
	}
	endpoint := pageToken
	switch {
	case endpoint != "":
		if !strings.HasPrefix(endpoint, graphBase+"/") {
			return nil, "", fmt.Errorf("invalid onedrive page token")
		}
	case folderID == "":
		endpoint = graphBase + "/me/drive/root/children"
	default:
		endpoint = fmt.Sprintf("%s/me/drive/items/%s/children", graphBase, url.PathEscape(folderID))
	}
	if pageToken == "" {
		endpoint += "?$top=1000&$select=id,name,size,file,folder,package,remoteItem,createdDateTime,lastModifiedDateTime"
	}

	var res struct {
		Value []struct {
			ID       string `json:"id"`
			Name     string `json:"name"`
			Size     int64  `json:"size"`
			Created  string `json:"createdDateTime"`
			Modified string `json:"lastModifiedDateTime"`
			File     *struct {
				MimeType string `json:"mimeType"`
			} `json:"file"`
			Folder     *struct{} `json:"folder"`
			Package    *struct{} `json:"package"`
			RemoteItem *struct{} `json:"remoteItem"`
		} `json:"value"`
		NextLink string `json:"@odata.nextLink"`
	}
	if err := getJSON(ctx, c, endpoint, &res); err != nil {
		if provider.IsNotFound(err) {
			return nil, "", provider.ErrFolderNotFound
		}
		return nil, "", fmt.Errorf("list onedrive folder: %w", err)
	}

	items := make([]provider.RemoteItem, 0, len(res.Value))
	for _, v := range res.Value {
		if v.RemoteItem != nil {
			// A shortcut to an item in someone else's drive ("Add to My
			// files"); it is not content of this account.
			continue
		}
		it := provider.RemoteItem{
			ID:         v.ID,
			Name:       v.Name,
			IsDir:      v.Folder != nil,
			CreatedAt:  parseTime(v.Created),
			ModifiedAt: parseTime(v.Modified),
		}
		if !it.IsDir {
			it.Size = v.Size
			if v.File != nil {
				it.MimeType = v.File.MimeType
			}
			// Packages (e.g. OneNote notebooks) are not plain files: their
			// /content endpoint has nothing to stream.
			it.Downloadable = v.Package == nil
		}
		items = append(items, it)
	}
	return items, res.NextLink, nil
}

func parseTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// Statter implements provider.Statter. Items in the recycle bin aren't found.
func (p *Provider) Statter(ctx context.Context, creds map[string]string) (provider.Stat, error) {
	c, err := p.client(ctx, creds)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, remoteID string) (provider.ObjectInfo, error) {
		var item struct {
			Size int64 `json:"size"`
			File struct {
				Hashes struct {
					QuickXor string `json:"quickXorHash"`
				} `json:"hashes"`
			} `json:"file"`
		}
		err = getJSON(ctx, c, fmt.Sprintf("%s/me/drive/items/%s?$select=size,file", graphBase, url.PathEscape(remoteID)), &item)
		// The drive as a whole may not be found either, with another code.
		if provider.IsNotFound(err) && errorCode(err) == "itemNotFound" {
			return provider.ObjectInfo{}, provider.ErrObjectNotFound
		}
		if err != nil {
			return provider.ObjectInfo{}, fmt.Errorf("stat in onedrive: %w", err)
		}
		info := provider.ObjectInfo{Size: item.Size}
		if h := item.File.Hashes.QuickXor; h != "" {
			info.Hash = "quickxor:" + h
		}
		return info, nil
	}, nil
}

// errorCode returns the code in Graph's answer, or "".
func errorCode(err error) string {
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	var se *provider.StatusError
	if errors.As(err, &se) {
		_ = json.Unmarshal([]byte(se.Body), &body)
	}
	return body.Error.Code
}
