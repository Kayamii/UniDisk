// Package pcloud implements the storage provider interfaces for pCloud.
//
// pCloud's OAuth doesn't fit the standard x/oauth2 flow: the callback returns
// both a code and a `hostname` (api.pcloud.com for US, eapi.pcloud.com for EU),
// the token exchange is a GET to oauth2_token, and the returned access token is
// long-lived (no refresh token). So this provider implements OAuth manually and
// persists the access token + region hostname per account.
package pcloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/unidisk/unidisk/internal/provider"
	"golang.org/x/oauth2"
)

// defaultHost is used when an account has no stored region (older accounts or
// manual entry); pCloud will redirect/replicate as needed.
const defaultHost = "api.pcloud.com"

type Provider struct {
	clientID     string
	clientSecret string
}

func New(clientID, clientSecret string) *Provider {
	return &Provider{clientID: clientID, clientSecret: clientSecret}
}

func (p *Provider) Name() string  { return "pcloud" }
func (p *Provider) Title() string { return "pCloud" }

func (p *Provider) CredentialSchema() []provider.CredentialField {
	return []provider.CredentialField{
		{Key: "access_token", Label: "Access Token", Type: provider.FieldPassword, Required: true,
			Help: "pCloud OAuth access token."},
		{Key: "hostname", Label: "API Hostname", Type: provider.FieldText, Required: false,
			Help: "api.pcloud.com (US) or eapi.pcloud.com (EU). Defaults to US."},
	}
}

func host(creds map[string]string) string {
	if h := creds["hostname"]; h != "" {
		return h
	}
	return defaultHost
}

// call performs a pCloud API method call. pCloud returns JSON with a non-zero
// "result" field on error. The access token goes in the query string.
func (p *Provider) call(ctx context.Context, creds map[string]string, method string, params url.Values, out any) error {
	if creds["access_token"] == "" {
		return fmt.Errorf("missing pcloud access token")
	}
	if params == nil {
		params = url.Values{}
	}
	params.Set("access_token", creds["access_token"])
	u := fmt.Sprintf("https://%s/%s?%s", host(creds), method, params.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	return doJSON(req, out)
}

// ---- OAuthProvider (manual) ----

func (p *Provider) SupportsOAuth() bool {
	return p.clientID != "" && p.clientSecret != ""
}

func (p *Provider) AuthCodeURL(redirectURI, state string) string {
	v := url.Values{}
	v.Set("client_id", p.clientID)
	v.Set("response_type", "code")
	v.Set("redirect_uri", redirectURI)
	v.Set("state", state)
	return "https://my.pcloud.com/oauth2/authorize?" + v.Encode()
}

// ExchangeCode trades the code for a long-lived access token. pCloud appends a
// `hostname` query param to the callback indicating the user's region; the
// API server reads it via the request, but since our generic callback only
// passes the code, we try the US host then fall back to EU.
func (p *Provider) ExchangeCode(ctx context.Context, _ string, code string) (map[string]string, error) {
	for _, h := range []string{"api.pcloud.com", "eapi.pcloud.com"} {
		v := url.Values{}
		v.Set("client_id", p.clientID)
		v.Set("client_secret", p.clientSecret)
		v.Set("code", code)
		u := fmt.Sprintf("https://%s/oauth2_token?%s", h, v.Encode())
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		var resp struct {
			Result      int    `json:"result"`
			AccessToken string `json:"access_token"`
			Error       string `json:"error"`
		}
		if err := doJSON(req, &resp); err != nil {
			continue
		}
		if resp.Result == 0 && resp.AccessToken != "" {
			return map[string]string{"access_token": resp.AccessToken, "hostname": h}, nil
		}
	}
	return nil, fmt.Errorf("pcloud token exchange failed")
}

// ---- Provider operations ----

func (p *Provider) Verify(ctx context.Context, creds map[string]string) (provider.VerifyResult, map[string]string, error) {
	var info struct {
		Result    int    `json:"result"`
		Email     string `json:"email"`
		Quota     int64  `json:"quota"`
		UsedQuota int64  `json:"usedquota"`
		Error     string `json:"error"`
	}
	if err := p.call(ctx, creds, "userinfo", nil, &info); err != nil {
		return provider.VerifyResult{}, nil, fmt.Errorf("verify pcloud: %w", err)
	}
	if info.Result != 0 {
		return provider.VerifyResult{}, nil, fmt.Errorf("verify pcloud: %s", info.Error)
	}
	name := info.Email
	if name == "" {
		name = "pCloud"
	}
	return provider.VerifyResult{
		DisplayName: name,
		Usage:       provider.Usage{QuotaBytes: info.Quota, UsedBytes: info.UsedQuota},
	}, creds, nil
}

func (p *Provider) Usage(ctx context.Context, creds map[string]string) (provider.Usage, error) {
	var info struct {
		Quota     int64 `json:"quota"`
		UsedQuota int64 `json:"usedquota"`
	}
	if err := p.call(ctx, creds, "userinfo", nil, &info); err != nil {
		return provider.Usage{}, err
	}
	return provider.Usage{QuotaBytes: info.Quota, UsedBytes: info.UsedQuota}, nil
}

func (p *Provider) Upload(ctx context.Context, creds map[string]string, name string, _ int64, r io.Reader) (string, error) {
	if creds["access_token"] == "" {
		return "", fmt.Errorf("missing pcloud access token")
	}
	// Multipart upload to folderid 0 (root). Stream via a pipe.
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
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

	v := url.Values{}
	v.Set("access_token", creds["access_token"])
	v.Set("folderid", "0")
	// Without renameifexists, pCloud overwrites an existing file of the same
	// name — which could clobber files UniDisk never created.
	v.Set("renameifexists", "1")
	u := fmt.Sprintf("https://%s/uploadfile?%s", host(creds), v.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, pr)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())

	var resp struct {
		Result   int `json:"result"`
		Metadata []struct {
			FileID int64 `json:"fileid"`
		} `json:"metadata"`
		Error string `json:"error"`
	}
	if err := doJSON(req, &resp); err != nil {
		return "", fmt.Errorf("upload to pcloud: %w", err)
	}
	if resp.Result != 0 || len(resp.Metadata) == 0 {
		return "", fmt.Errorf("upload to pcloud failed: %s", resp.Error)
	}
	return fmt.Sprintf("%d", resp.Metadata[0].FileID), nil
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
	// getfilelink returns hosts + a path; we then GET the file from a host.
	var link struct {
		Result int      `json:"result"`
		Hosts  []string `json:"hosts"`
		Path   string   `json:"path"`
		Error  string   `json:"error"`
	}
	params := url.Values{}
	params.Set("fileid", remoteID)
	if err := p.call(ctx, creds, "getfilelink", params, &link); err != nil {
		return nil, fmt.Errorf("pcloud getfilelink: %w", err)
	}
	if link.Result != 0 || len(link.Hosts) == 0 {
		return nil, fmt.Errorf("pcloud getfilelink failed: %s", link.Error)
	}
	fileURL := fmt.Sprintf("https://%s%s", link.Hosts[0], link.Path)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fileURL, nil)
	if err != nil {
		return nil, err
	}
	if byteRange != "" {
		req.Header.Set("Range", byteRange)
	}
	resp, err := httpClient(ctx).Do(req)
	if err != nil {
		return nil, fmt.Errorf("download from pcloud: %w", redactURLError(err))
	}
	if resp.StatusCode/100 != 2 && resp.StatusCode != http.StatusRequestedRangeNotSatisfiable {
		resp.Body.Close()
		return nil, fmt.Errorf("download from pcloud: %s", resp.Status)
	}
	return resp, nil
}

func (p *Provider) Delete(ctx context.Context, creds map[string]string, remoteID string) error {
	var resp struct {
		Result int    `json:"result"`
		Error  string `json:"error"`
	}
	params := url.Values{}
	params.Set("fileid", remoteID)
	if err := p.call(ctx, creds, "deletefile", params, &resp); err != nil {
		return fmt.Errorf("delete from pcloud: %w", err)
	}
	if resp.Result != 0 && resp.Result != 2009 { // 2009: "File not found.", already gone
		return fmt.Errorf("delete from pcloud failed: %s", resp.Error)
	}
	return nil
}

// doJSON runs req and decodes the JSON body into out.
func doJSON(req *http.Request, out any) error {
	resp, err := httpClient(req.Context()).Do(req)
	if err != nil {
		return redactURLError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("%s: %s", resp.Status, string(msg))
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// redactURLError strips the query string from a transport error's URL.
// pCloud takes the access token (and, for the token exchange, the client
// secret) as query parameters, and net/http embeds the full request URL in
// *url.Error — so without this a network failure would put the credential into
// error messages that reach logs and API responses.
func redactURLError(err error) error {
	var ue *url.Error
	if !errors.As(err, &ue) {
		return err
	}
	redacted := *ue
	if u, perr := url.Parse(ue.URL); perr == nil {
		u.RawQuery = ""
		redacted.URL = u.String()
	} else {
		redacted.URL = "(redacted)"
	}
	return &redacted
}

// ListFolder lists the direct children of a folder ("" = the root, pCloud
// folder 0). pCloud files and folders have separate numeric id spaces, so
// folders are keyed as "d<folderid>" while file ids stay plain (the value
// Upload returns and Download takes). pCloud returns a whole folder in one
// response, so there is never a next page.
func (p *Provider) ListFolder(ctx context.Context, creds map[string]string, folderID, _ string) ([]provider.RemoteItem, string, error) {
	pcID := "0"
	if folderID != "" {
		pcID = strings.TrimPrefix(folderID, "d")
		if !strings.HasPrefix(folderID, "d") || !numeric(pcID) {
			return nil, "", fmt.Errorf("invalid pcloud folder id")
		}
	}
	var res struct {
		Result   int    `json:"result"`
		Error    string `json:"error"`
		Metadata struct {
			Contents []struct {
				IsFolder    bool   `json:"isfolder"`
				FolderID    int64  `json:"folderid"`
				FileID      int64  `json:"fileid"`
				Name        string `json:"name"`
				Size        int64  `json:"size"`
				ContentType string `json:"contenttype"`
				Created     string `json:"created"`
				Modified    string `json:"modified"`
			} `json:"contents"`
		} `json:"metadata"`
	}
	params := url.Values{}
	params.Set("folderid", pcID)
	if err := p.call(ctx, creds, "listfolder", params, &res); err != nil {
		return nil, "", fmt.Errorf("list pcloud folder: %w", err)
	}
	switch res.Result {
	case 0:
	case 2005: // "Directory does not exist."
		return nil, "", provider.ErrFolderNotFound
	default:
		return nil, "", fmt.Errorf("list pcloud folder failed (%d): %s", res.Result, res.Error)
	}

	items := make([]provider.RemoteItem, 0, len(res.Metadata.Contents))
	for _, c := range res.Metadata.Contents {
		it := provider.RemoteItem{
			Name:       c.Name,
			IsDir:      c.IsFolder,
			CreatedAt:  parseTime(c.Created),
			ModifiedAt: parseTime(c.Modified),
		}
		if c.IsFolder {
			it.ID = fmt.Sprintf("d%d", c.FolderID)
		} else {
			it.ID = fmt.Sprintf("%d", c.FileID)
			it.Size = c.Size
			it.MimeType = c.ContentType
			it.Downloadable = true
		}
		items = append(items, it)
	}
	return items, "", nil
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

// parseTime reads pCloud's RFC 1123 timestamps ("Thu, 21 Mar 2013 18:31:27 +0000").
func parseTime(s string) time.Time {
	t, err := time.Parse(time.RFC1123Z, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// httpClient returns the *http.Client carried in ctx under oauth2.HTTPClient
// (as the other providers' OAuth clients honour), else the default client.
func httpClient(ctx context.Context) *http.Client {
	if c, ok := ctx.Value(oauth2.HTTPClient).(*http.Client); ok && c != nil {
		return c
	}
	return http.DefaultClient
}

// Statter implements provider.Statter.
func (p *Provider) Statter(_ context.Context, creds map[string]string) (provider.Stat, error) {
	return func(ctx context.Context, remoteID string) (provider.ObjectInfo, error) {
		var resp struct {
			Result   int    `json:"result"`
			Error    string `json:"error"`
			Metadata struct {
				Size int64       `json:"size"`
				Hash json.Number `json:"hash"` // 64 bits, so not a float
			} `json:"metadata"`
		}
		params := url.Values{}
		params.Set("fileid", remoteID)
		if err := p.call(ctx, creds, "stat", params, &resp); err != nil {
			return provider.ObjectInfo{}, fmt.Errorf("stat in pcloud: %w", err)
		}
		switch resp.Result {
		case 0:
		case 2009: // "File not found."
			return provider.ObjectInfo{}, provider.ErrObjectNotFound
		default:
			return provider.ObjectInfo{}, fmt.Errorf("stat in pcloud failed (%d): %s", resp.Result, resp.Error)
		}
		info := provider.ObjectInfo{Size: resp.Metadata.Size}
		if resp.Metadata.Hash != "" {
			info.Hash = "pcloud:" + resp.Metadata.Hash.String()
		}
		return info, nil
	}, nil
}
