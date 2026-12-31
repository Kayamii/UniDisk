// Package s3 implements the storage provider interface for any S3-compatible
// object store: Amazon S3, Backblaze B2, Wasabi, Cloudflare R2, MinIO,
// DigitalOcean Spaces, etc. A single implementation covers them all via a
// configurable endpoint. Credentials are entered manually in the dashboard
// (access key / secret / bucket / region / endpoint) — there is no OAuth.
package s3

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/feature/s3/manager"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/unidisk/unidisk/internal/provider"
)

// Provider implements provider.Provider for S3-compatible stores. It does NOT
// implement OAuthProvider — it uses the manual credential form.
type Provider struct{}

func New() *Provider { return &Provider{} }

func (p *Provider) Name() string  { return "s3" }
func (p *Provider) Title() string { return "S3-compatible" }

func (p *Provider) CredentialSchema() []provider.CredentialField {
	return []provider.CredentialField{
		{Key: "access_key_id", Label: "Access Key ID", Type: provider.FieldText, Required: true},
		{Key: "secret_access_key", Label: "Secret Access Key", Type: provider.FieldPassword, Required: true},
		{Key: "bucket", Label: "Bucket", Type: provider.FieldText, Required: true},
		{Key: "region", Label: "Region", Type: provider.FieldText, Required: true,
			Help: "e.g. us-east-1. For Backblaze/Wasabi/R2 use their region."},
		{Key: "endpoint", Label: "Endpoint URL", Type: provider.FieldText, Required: false,
			Help: "Leave blank for AWS S3. For others, e.g. https://s3.us-west-001.backblazeb2.com"},
	}
}

// clientFor builds an S3 client from the account credentials, honoring a custom
// endpoint and forcing path-style addressing (needed by MinIO/Backblaze/etc.).
func (p *Provider) clientFor(ctx context.Context, creds map[string]string) (*awss3.Client, string, error) {
	bucket := creds["bucket"]
	if creds["access_key_id"] == "" || creds["secret_access_key"] == "" || bucket == "" || creds["region"] == "" {
		return nil, "", fmt.Errorf("missing s3 credentials")
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx,
		awsconfig.WithRegion(creds["region"]),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(
			creds["access_key_id"], creds["secret_access_key"], "")),
	)
	if err != nil {
		return nil, "", err
	}
	client := awss3.NewFromConfig(cfg, func(o *awss3.Options) {
		if ep := creds["endpoint"]; ep != "" {
			o.BaseEndpoint = aws.String(ep)
			o.UsePathStyle = true // required by most non-AWS S3 implementations
		}
	})
	return client, bucket, nil
}

func (p *Provider) Verify(ctx context.Context, creds map[string]string) (provider.VerifyResult, map[string]string, error) {
	client, bucket, err := p.clientFor(ctx, creds)
	if err != nil {
		return provider.VerifyResult{}, nil, err
	}
	// HeadBucket confirms the credentials and bucket access without listing.
	if _, err := client.HeadBucket(ctx, &awss3.HeadBucketInput{Bucket: &bucket}); err != nil {
		return provider.VerifyResult{}, nil, fmt.Errorf("verify s3: %w", err)
	}
	// Object stores don't report a fixed quota; show used = 0, quota = 0
	// (treated as "unlimited" by the router).
	return provider.VerifyResult{
		DisplayName: bucket,
		Usage:       provider.Usage{QuotaBytes: 0, UsedBytes: 0},
	}, creds, nil
}

func (p *Provider) Usage(ctx context.Context, creds map[string]string) (provider.Usage, error) {
	// S3 has no cheap usage call (summing every object is expensive on large
	// buckets), and object stores have no quota: report unlimited here. The
	// used figure shown to users comes from UniDisk's own records instead;
	// see CountsUsageFromFiles.
	return provider.Usage{QuotaBytes: 0, UsedBytes: 0}, nil
}

// CountsUsageFromFiles marks S3 as a provider whose usage UniDisk counts
// from the files it knows (provider.FileCountedUsage).
func (p *Provider) CountsUsageFromFiles() {}

func (p *Provider) Upload(ctx context.Context, creds map[string]string, name string, _ int64, r io.Reader) (string, error) {
	client, bucket, err := p.clientFor(ctx, creds)
	if err != nil {
		return "", err
	}
	// Unique key so identical filenames don't collide in the bucket; the
	// original name is preserved for display via UniDisk's own metadata.
	key := path.Join(randomPrefix(), name)
	// The s3/manager uploader is deprecated in favour of the separate
	// feature/s3/transfermanager module. It still works and is still patched;
	// migrating is tracked as follow-up work rather than done here.
	uploader := manager.NewUploader(client)              //nolint:staticcheck // SA1019: see above
	_, err = uploader.Upload(ctx, &awss3.PutObjectInput{ //nolint:staticcheck // SA1019: see above
		Bucket: &bucket,
		Key:    &key,
		Body:   r,
	})
	if err != nil {
		return "", fmt.Errorf("upload to s3: %w", err)
	}
	return key, nil
}

func (p *Provider) Download(ctx context.Context, creds map[string]string, remoteID string) (io.ReadCloser, error) {
	client, bucket, err := p.clientFor(ctx, creds)
	if err != nil {
		return nil, err
	}
	out, err := client.GetObject(ctx, &awss3.GetObjectInput{Bucket: &bucket, Key: &remoteID})
	if err != nil {
		return nil, fmt.Errorf("download from s3: %w", err)
	}
	return out.Body, nil
}

// DownloadRange implements provider.RangeReader.
func (p *Provider) DownloadRange(ctx context.Context, creds map[string]string, remoteID string, offset, length, size int64) (io.ReadCloser, error) {
	client, bucket, err := p.clientFor(ctx, creds)
	if err != nil {
		return nil, err
	}
	byteRange := provider.RangeHeader(offset, length)
	out, err := client.GetObject(ctx, &awss3.GetObjectInput{Bucket: &bucket, Key: &remoteID, Range: &byteRange})
	if err != nil {
		var re *awshttp.ResponseError
		if errors.As(err, &re) && re.HTTPStatusCode() == http.StatusRequestedRangeNotSatisfiable {
			return nil, provider.ErrContentChanged
		}
		return nil, fmt.Errorf("download from s3: %w", err)
	}
	// Some compatible servers ignore the range and send everything.
	resp := &http.Response{StatusCode: http.StatusOK, Body: out.Body, Header: http.Header{}, ContentLength: aws.ToInt64(out.ContentLength)}
	if out.ContentRange != nil {
		resp.StatusCode = http.StatusPartialContent
		resp.Header.Set("Content-Range", *out.ContentRange)
	}
	return provider.RangeBody(resp, offset, length, size)
}

func (p *Provider) Delete(ctx context.Context, creds map[string]string, remoteID string) error {
	client, bucket, err := p.clientFor(ctx, creds)
	if err != nil {
		return err
	}
	_, err = client.DeleteObject(ctx, &awss3.DeleteObjectInput{Bucket: &bucket, Key: &remoteID})
	// S3 itself reports success for a missing key; some compatible stores don't.
	var apiErr interface{ ErrorCode() string }
	if errors.As(err, &apiErr) && apiErr.ErrorCode() == "NoSuchKey" {
		return nil
	}
	if err != nil {
		return fmt.Errorf("delete from s3: %w", err)
	}
	return nil
}

// randomPrefix returns an 8-char hex prefix to namespace uploaded objects.
func randomPrefix() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ListFolder lists one "folder" of the bucket. S3 has no folders, only keys;
// the conventional "/"-delimited prefixes are presented as folders. folderID
// is a prefix ending in "/" ("" for the bucket root). Each file's ID is its
// full key, which is also what Upload returns.
func (p *Provider) ListFolder(ctx context.Context, creds map[string]string, folderID, pageToken string) ([]provider.RemoteItem, string, error) {
	if folderID != "" && !strings.HasSuffix(folderID, "/") {
		return nil, "", fmt.Errorf("invalid s3 folder prefix")
	}
	client, bucket, err := p.clientFor(ctx, creds)
	if err != nil {
		return nil, "", err
	}
	in := &awss3.ListObjectsV2Input{
		Bucket:    &bucket,
		Prefix:    aws.String(folderID),
		Delimiter: aws.String("/"),
		MaxKeys:   aws.Int32(1000),
	}
	if pageToken != "" {
		in.ContinuationToken = aws.String(pageToken)
	}
	out, err := client.ListObjectsV2(ctx, in)
	if err != nil {
		return nil, "", fmt.Errorf("list s3 objects: %w", err)
	}

	items := make([]provider.RemoteItem, 0, len(out.CommonPrefixes)+len(out.Contents))
	for _, cp := range out.CommonPrefixes {
		prefix := aws.ToString(cp.Prefix)
		name := strings.TrimSuffix(strings.TrimPrefix(prefix, folderID), "/")
		if name == "" {
			continue // a "//" in a key; nothing to show
		}
		items = append(items, provider.RemoteItem{ID: prefix, Name: name, IsDir: true})
	}
	for _, obj := range out.Contents {
		key := aws.ToString(obj.Key)
		name := strings.TrimPrefix(key, folderID)
		if name == "" || strings.HasSuffix(key, "/") {
			continue // the folder's own marker object
		}
		it := provider.RemoteItem{
			ID:           key,
			Name:         name,
			Size:         aws.ToInt64(obj.Size),
			MimeType:     provider.MimeByExtension(name),
			Downloadable: true,
		}
		if obj.LastModified != nil {
			it.ModifiedAt = *obj.LastModified
		}
		items = append(items, it)
	}

	next := ""
	if aws.ToBool(out.IsTruncated) {
		next = aws.ToString(out.NextContinuationToken)
	}
	return items, next, nil
}

// Statter implements provider.Statter. The ETag isn't always a checksum, but it
// stays the same as long as nobody writes the object again.
func (p *Provider) Statter(ctx context.Context, creds map[string]string) (provider.Stat, error) {
	client, bucket, err := p.clientFor(ctx, creds)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, remoteID string) (provider.ObjectInfo, error) {
		out, err := client.HeadObject(ctx, &awss3.HeadObjectInput{Bucket: &bucket, Key: &remoteID})
		if err != nil {
			var re *awshttp.ResponseError
			if errors.As(err, &re) && re.HTTPStatusCode() == http.StatusNotFound {
				// The answer is the same if the whole bucket can't be found, which
				// may well be a mistake in the account's settings.
				if _, err := client.HeadBucket(ctx, &awss3.HeadBucketInput{Bucket: &bucket}); err != nil {
					return provider.ObjectInfo{}, fmt.Errorf("find s3 bucket: %w", err)
				}
				return provider.ObjectInfo{}, provider.ErrObjectNotFound
			}
			return provider.ObjectInfo{}, fmt.Errorf("stat in s3: %w", err)
		}
		info := provider.ObjectInfo{Size: aws.ToInt64(out.ContentLength)}
		if tag := strings.Trim(aws.ToString(out.ETag), `"`); tag != "" {
			info.Hash = "etag:" + tag
		}
		return info, nil
	}, nil
}
