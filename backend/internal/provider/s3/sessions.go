package s3

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"

	"github.com/aws/aws-sdk-go-v2/aws"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/unidisk/unidisk/internal/provider"
)

// Multipart uploads, a part for each chunk.

const (
	minPart  = 5 << 20
	maxPart  = 128 << 20 // S3 allows more, but one is held in memory
	maxParts = 10000
)

type session struct {
	Key   string `json:"key"`
	ID    string `json:"id"`
	Parts []part `json:"parts"`
}

type part struct {
	ETag  *string `json:"etag"`
	CRC32 *string `json:"crc32,omitempty"` // the SDK adds one, and S3 then wants it again
}

// StartUpload implements provider.ChunkUploader.
func (p *Provider) StartUpload(ctx context.Context, creds map[string]string, name string, size, chunk int64) (string, int64, error) {
	client, bucket, err := p.clientFor(ctx, creds)
	if err != nil {
		return "", 0, err
	}
	chunk = max(chunk, minPart, provider.RoundUp((size+maxParts-1)/maxParts, 1<<20))
	if chunk > maxPart {
		return "", 0, provider.ErrTooLarge
	}
	key := path.Join(randomPrefix(), name)
	out, err := client.CreateMultipartUpload(ctx, &awss3.CreateMultipartUploadInput{Bucket: &bucket, Key: &key,
		ChecksumAlgorithm: types.ChecksumAlgorithmCrc32}) // what the SDK adds to each part; some servers refuse it if it isn't announced
	if err != nil {
		return "", 0, fmt.Errorf("start upload to s3: %w", err)
	}
	return encode(session{Key: key, ID: aws.ToString(out.UploadId)}), chunk, nil
}

func encode(s session) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func decode(state string) (session, error) {
	var s session
	if err := json.Unmarshal([]byte(state), &s); err != nil {
		return s, fmt.Errorf("s3 upload state: %w", err)
	}
	return s, nil
}

// SendChunk implements provider.ChunkUploader. A part sent again replaces the
// earlier one, as it has the same number.
func (p *Provider) SendChunk(ctx context.Context, creds map[string]string, state string, offset, size int64, chunk []byte) (string, string, error) {
	client, bucket, err := p.clientFor(ctx, creds)
	if err != nil {
		return "", "", err
	}
	s, err := decode(state)
	if err != nil {
		return "", "", err
	}
	last := offset+int64(len(chunk)) == size
	number := int32(len(s.Parts) + 1)
	out, err := client.UploadPart(ctx, &awss3.UploadPartInput{Bucket: &bucket, Key: &s.Key, UploadId: &s.ID,
		PartNumber: &number, Body: bytes.NewReader(chunk), ContentLength: aws.Int64(int64(len(chunk)))})
	if err == nil {
		s.Parts = append(s.Parts, part{ETag: out.ETag, CRC32: out.ChecksumCRC32})
		if !last {
			return encode(s), "", nil
		}
		parts := make([]types.CompletedPart, len(s.Parts))
		for i, part := range s.Parts {
			parts[i] = types.CompletedPart{PartNumber: aws.Int32(int32(i + 1)), ETag: part.ETag, ChecksumCRC32: part.CRC32}
		}
		_, err = client.CompleteMultipartUpload(ctx, &awss3.CompleteMultipartUploadInput{Bucket: &bucket, Key: &s.Key,
			UploadId: &s.ID, MultipartUpload: &types.CompletedMultipartUpload{Parts: parts}})
	}
	// Some servers hang up on a part for an upload they don't have while it's
	// still being sent, so that their answer never arrives. Ask for it.
	if err != nil && !answered(err) {
		if _, lerr := client.ListParts(ctx, &awss3.ListPartsInput{Bucket: &bucket, Key: &s.Key,
			UploadId: &s.ID, MaxParts: aws.Int32(1)}); noSuchUpload(lerr) {
			err = lerr
		}
	}
	if !noSuchUpload(err) {
		if err != nil {
			return "", "", fmt.Errorf("upload to s3 at byte %d of %d: %w", offset, size, err)
		}
		return "", s.Key, nil
	}
	// It may have been completed by an earlier try whose answer got lost. The
	// key is random, so what's there is this upload.
	if last {
		head, herr := client.HeadObject(ctx, &awss3.HeadObjectInput{Bucket: &bucket, Key: &s.Key})
		if herr == nil && aws.ToInt64(head.ContentLength) == size {
			return "", s.Key, nil
		}
	}
	return "", "", fmt.Errorf("upload to s3 at byte %d of %d: %w", offset, size, provider.UploadGone(err))
}

// AbortUpload implements provider.ChunkUploader.
func (p *Provider) AbortUpload(ctx context.Context, creds map[string]string, state string) error {
	client, bucket, err := p.clientFor(ctx, creds)
	if err != nil {
		return err
	}
	s, err := decode(state)
	if err != nil {
		return err
	}
	_, err = client.AbortMultipartUpload(ctx, &awss3.AbortMultipartUploadInput{Bucket: &bucket, Key: &s.Key, UploadId: &s.ID})
	if err != nil && !noSuchUpload(err) {
		return fmt.Errorf("abort upload to s3: %w", err)
	}
	return nil
}

// answered says if err is the server's answer, not a lost connection.
func answered(err error) bool {
	var apiErr interface{ ErrorCode() string }
	return errors.As(err, &apiErr)
}

func noSuchUpload(err error) bool {
	var apiErr interface{ ErrorCode() string }
	return errors.As(err, &apiErr) && apiErr.ErrorCode() == "NoSuchUpload"
}
