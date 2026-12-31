// Package googledrive implements the provider.Provider interface for Google
// Drive. Credentials are entered in the dashboard as an OAuth client id/secret
// plus a refresh token (generated once via Google Cloud Console / OAuth
// playground). This keeps UniDisk fully self-hosted with no shared app.
package googledrive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/unidisk/unidisk/internal/provider"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"google.golang.org/api/drive/v3"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
)

// Provider implements provider.Provider for Google Drive. It is stateless for
// per-account API calls (auth comes from the credential map), but holds the
// instance-wide OAuth app credentials used by the browser "Connect" flow.
type Provider struct {
	oauthClientID     string
	oauthClientSecret string
}

// New returns a Google Drive provider. Pass the instance OAuth app client
// id/secret to enable the "Connect with Google" flow; empty values disable it
// and the dashboard falls back to the manual credential form.
func New(oauthClientID, oauthClientSecret string) *Provider {
	return &Provider{oauthClientID: oauthClientID, oauthClientSecret: oauthClientSecret}
}

func (p *Provider) Name() string  { return "googledrive" }
func (p *Provider) Title() string { return "Google Drive" }

func (p *Provider) CredentialSchema() []provider.CredentialField {
	return []provider.CredentialField{
		{Key: "client_id", Label: "OAuth Client ID", Type: provider.FieldText, Required: true,
			Help: "From Google Cloud Console → APIs & Services → Credentials."},
		{Key: "client_secret", Label: "OAuth Client Secret", Type: provider.FieldPassword, Required: true},
		{Key: "refresh_token", Label: "Refresh Token", Type: provider.FieldPassword, Required: true,
			Help: "Obtain once via the OAuth Playground with the Drive scope."},
	}
}

// oauthConfig builds the OAuth config for a given redirect URI. It uses the
// account's own client id/secret when present (manual-credential accounts) and
// otherwise the instance-wide OAuth app (Connect-flow accounts).
func (p *Provider) oauthConfig(creds map[string]string, redirectURI string) *oauth2.Config {
	clientID := creds["client_id"]
	clientSecret := creds["client_secret"]
	if clientID == "" {
		clientID = p.oauthClientID
	}
	if clientSecret == "" {
		clientSecret = p.oauthClientSecret
	}
	return &oauth2.Config{
		ClientID:     clientID,
		ClientSecret: clientSecret,
		Endpoint:     google.Endpoint,
		RedirectURL:  redirectURI,
		Scopes:       []string{drive.DriveScope},
	}
}

// driveService builds an authenticated Drive client from credentials.
func (p *Provider) driveService(ctx context.Context, creds map[string]string) (*drive.Service, error) {
	cfg := p.oauthConfig(creds, "")
	if cfg.ClientID == "" || cfg.ClientSecret == "" || creds["refresh_token"] == "" {
		return nil, fmt.Errorf("missing google drive credentials")
	}
	// A refresh token is enough; the library fetches access tokens on demand.
	token := &oauth2.Token{RefreshToken: creds["refresh_token"]}
	client := cfg.Client(ctx, token)
	return drive.NewService(ctx, option.WithHTTPClient(client))
}

// SupportsOAuth reports whether the instance has Google OAuth app credentials.
func (p *Provider) SupportsOAuth() bool {
	return p.oauthClientID != "" && p.oauthClientSecret != ""
}

// AuthCodeURL builds the Google consent URL. access_type=offline + prompt=
// consent ensures Google returns a refresh token every time.
func (p *Provider) AuthCodeURL(redirectURI, state string) string {
	cfg := p.oauthConfig(nil, redirectURI)
	return cfg.AuthCodeURL(state,
		oauth2.AccessTypeOffline,
		oauth2.SetAuthURLParam("prompt", "consent"))
}

// ExchangeCode trades the auth code for a refresh token. Only the refresh
// token is stored per account; the client id/secret stay instance-wide.
func (p *Provider) ExchangeCode(ctx context.Context, redirectURI, code string) (map[string]string, error) {
	cfg := p.oauthConfig(nil, redirectURI)
	tok, err := cfg.Exchange(ctx, code)
	if err != nil {
		return nil, fmt.Errorf("exchange code: %w", err)
	}
	if tok.RefreshToken == "" {
		return nil, fmt.Errorf("google did not return a refresh token; revoke prior access at myaccount.google.com/permissions and retry")
	}
	return map[string]string{"refresh_token": tok.RefreshToken}, nil
}

func (p *Provider) Verify(ctx context.Context, creds map[string]string) (provider.VerifyResult, map[string]string, error) {
	svc, err := p.driveService(ctx, creds)
	if err != nil {
		return provider.VerifyResult{}, nil, err
	}
	about, err := svc.About.Get().Fields("user(emailAddress),storageQuota").Context(ctx).Do()
	if err != nil {
		return provider.VerifyResult{}, nil, fmt.Errorf("verify google drive: %w", err)
	}
	name := "Google Drive"
	if about.User != nil && about.User.EmailAddress != "" {
		name = about.User.EmailAddress
	}
	return provider.VerifyResult{
		DisplayName: name,
		Usage:       quotaUsage(about),
	}, creds, nil
}

func (p *Provider) Usage(ctx context.Context, creds map[string]string) (provider.Usage, error) {
	svc, err := p.driveService(ctx, creds)
	if err != nil {
		return provider.Usage{}, err
	}
	about, err := svc.About.Get().Fields("storageQuota").Context(ctx).Do()
	if err != nil {
		return provider.Usage{}, err
	}
	return quotaUsage(about), nil
}

func quotaUsage(about *drive.About) provider.Usage {
	if about == nil || about.StorageQuota == nil {
		return provider.Usage{}
	}
	// Drive reports limit == 0 for unlimited accounts.
	return provider.Usage{
		QuotaBytes: about.StorageQuota.Limit,
		UsedBytes:  about.StorageQuota.Usage,
	}
}

func (p *Provider) Upload(ctx context.Context, creds map[string]string, name string, size int64, r io.Reader) (string, error) {
	svc, err := p.driveService(ctx, creds)
	if err != nil {
		return "", err
	}
	// Media streams r directly to Drive's resumable upload; bytes are not
	// buffered wholesale in memory.
	f, err := svc.Files.Create(&drive.File{Name: name}).
		Media(r).
		Fields("id").
		Context(ctx).
		Do()
	if err != nil {
		return "", fmt.Errorf("upload to google drive: %w", err)
	}
	return f.Id, nil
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

// get requests an object, or the part of it that the Range header names.
func (p *Provider) get(ctx context.Context, creds map[string]string, remoteID, byteRange string) (*http.Response, error) {
	svc, err := p.driveService(ctx, creds)
	if err != nil {
		return nil, err
	}
	call := svc.Files.Get(remoteID).Context(ctx)
	if byteRange != "" {
		call.Header().Set("Range", byteRange)
	}
	resp, err := call.Download()
	if err != nil {
		var apiErr *googleapi.Error
		if errors.As(err, &apiErr) && apiErr.Code == http.StatusRequestedRangeNotSatisfiable {
			return nil, provider.ErrContentChanged
		}
		return nil, fmt.Errorf("download from google drive: %w", err)
	}
	return resp, nil
}

func (p *Provider) Delete(ctx context.Context, creds map[string]string, remoteID string) error {
	svc, err := p.driveService(ctx, creds)
	if err != nil {
		return err
	}
	if err := svc.Files.Delete(remoteID).Context(ctx).Do(); err != nil {
		var apiErr *googleapi.Error
		if errors.As(err, &apiErr) && apiErr.Code == http.StatusNotFound {
			return nil // already gone
		}
		if apiErr != nil {
			se := &provider.StatusError{Code: apiErr.Code, Status: http.StatusText(apiErr.Code), Body: apiErr.Message}
			for _, e := range apiErr.Errors {
				if e.Reason == "rateLimitExceeded" || e.Reason == "userRateLimitExceeded" {
					se.Code = http.StatusTooManyRequests // Drive sends these as 403
				}
			}
			return fmt.Errorf("delete from google drive: %w", se)
		}
		return fmt.Errorf("delete from google drive: %w", err)
	}
	return nil
}

// driveFolderMime is the MIME type Drive uses for folders; other
// "application/vnd.google-apps.*" types (Docs, Sheets, shortcuts, ...) have
// no binary content that Files.Get(...).Download() can stream.
const (
	driveFolderMime = "application/vnd.google-apps.folder"
	driveAppsPrefix = "application/vnd.google-apps."
)

// ListFolder lists the direct, non-trashed children of a folder ("" = My
// Drive's root). Only My Drive is walked: shared drives and "Shared with me"
// items outside it are not indexed. A file with several parents is indexed
// once, under whichever parent is listed first.
func (p *Provider) ListFolder(ctx context.Context, creds map[string]string, folderID, pageToken string) ([]provider.RemoteItem, string, error) {
	svc, err := p.driveService(ctx, creds)
	if err != nil {
		return nil, "", err
	}
	parent := folderID
	if parent == "" {
		parent = "root"
	}
	// Folder ids are alphanumeric with - and _; reject anything else rather
	// than splice it into the query string.
	if !validDriveID(parent) {
		return nil, "", fmt.Errorf("invalid google drive folder id")
	}
	call := svc.Files.List().
		Q(fmt.Sprintf("'%s' in parents and trashed = false", parent)).
		Fields("nextPageToken, files(id, name, mimeType, size, createdTime, modifiedTime)").
		PageSize(1000).
		Context(ctx)
	if pageToken != "" {
		call = call.PageToken(pageToken)
	}
	res, err := call.Do()
	if err != nil {
		var apiErr *googleapi.Error
		if errors.As(err, &apiErr) && apiErr.Code == 404 {
			return nil, "", provider.ErrFolderNotFound
		}
		return nil, "", fmt.Errorf("list google drive folder: %w", err)
	}

	items := make([]provider.RemoteItem, 0, len(res.Files))
	for _, f := range res.Files {
		it := provider.RemoteItem{
			ID:       f.Id,
			Name:     f.Name,
			IsDir:    f.MimeType == driveFolderMime,
			Size:     f.Size,
			MimeType: f.MimeType,
		}
		if it.IsDir {
			it.MimeType = ""
		} else {
			it.Downloadable = !strings.HasPrefix(f.MimeType, driveAppsPrefix)
		}
		it.CreatedAt = parseRFC3339(f.CreatedTime)
		it.ModifiedAt = parseRFC3339(f.ModifiedTime)
		items = append(items, it)
	}
	return items, res.NextPageToken, nil
}

func validDriveID(id string) bool {
	if id == "" || len(id) > 256 {
		return false
	}
	for _, r := range id {
		if !isDriveIDRune(r) {
			return false
		}
	}
	return true
}

func parseRFC3339(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

func isDriveIDRune(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_'
}

// Statter implements provider.Statter. What is in Drive's bin counts as gone: it
// can still be read, but not for long.
func (p *Provider) Statter(ctx context.Context, creds map[string]string) (provider.Stat, error) {
	svc, err := p.driveService(ctx, creds)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, remoteID string) (provider.ObjectInfo, error) {
		f, err := svc.Files.Get(remoteID).Fields("size, md5Checksum, trashed").Context(ctx).Do()
		if err != nil {
			var apiErr *googleapi.Error
			if errors.As(err, &apiErr) && apiErr.Code == http.StatusNotFound && len(apiErr.Errors) > 0 && apiErr.Errors[0].Reason == "notFound" {
				return provider.ObjectInfo{}, provider.ErrObjectNotFound
			}
			return provider.ObjectInfo{}, fmt.Errorf("stat in google drive: %w", err)
		}
		if f.Trashed {
			return provider.ObjectInfo{}, provider.ErrObjectNotFound
		}
		info := provider.ObjectInfo{Size: f.Size}
		if f.Md5Checksum != "" {
			info.Hash = "md5:" + f.Md5Checksum
		}
		return info, nil
	}, nil
}
