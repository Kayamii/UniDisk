package s3

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/unidisk/unidisk/internal/provider"
	"github.com/unidisk/unidisk/internal/provider/providertest"
)

func TestChunkSizeKeepsWithinTheNumberOfParts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `<InitiateMultipartUploadResult><UploadId>u</UploadId></InitiateMultipartUploadResult>`)
	}))
	defer srv.Close()
	creds := map[string]string{"access_key_id": "a", "secret_access_key": "s", "bucket": "b", "region": "us-east-1", "endpoint": srv.URL}
	for _, tc := range []struct{ size, chunk, want int64 }{
		{1 << 30, 8 << 20, 8 << 20},
		{1 << 30, 1 << 20, 5 << 20},
		{100 << 30, 8 << 20, 11 << 20}, // 10,000 parts of 8 MiB are 78 GiB
		{2 << 40, 8 << 20, 0},
	} {
		_, chunk, err := New().StartUpload(context.Background(), creds, "x", tc.size, tc.chunk)
		if tc.want == 0 {
			if !errors.Is(err, provider.ErrTooLarge) {
				t.Errorf("%d bytes: %v, want ErrTooLarge", tc.size, err)
			}
			continue
		}
		if err != nil || chunk != tc.want {
			t.Errorf("%d bytes: chunks of %d (%v), want %d", tc.size, chunk, err, tc.want)
		}
		if chunk*10000 < tc.size {
			t.Errorf("%d bytes don't fit in 10,000 chunks of %d", tc.size, chunk)
		}
	}
}

// Like TestListFolderAgainstRealS3, this needs a real server.
func TestUploadInChunksAgainstRealS3(t *testing.T) {
	endpoint := os.Getenv("UNIDISK_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("UNIDISK_TEST_S3_ENDPOINT not set")
	}
	creds := map[string]string{
		"access_key_id": os.Getenv("UNIDISK_TEST_S3_ACCESS_KEY"), "secret_access_key": os.Getenv("UNIDISK_TEST_S3_SECRET_KEY"),
		"bucket": os.Getenv("UNIDISK_TEST_S3_BUCKET"), "region": "us-east-1", "endpoint": endpoint,
	}
	ctx, p := context.Background(), New()
	data := make([]byte, 11<<20)
	_, _ = rand.Read(data)
	size := int64(len(data))
	key := providertest.SendAllTwice(ctx, t, p, creds, "big é.bin", data, 1)
	t.Cleanup(func() { _ = p.Delete(ctx, creds, key) })
	rc, err := p.Download(ctx, creds, key)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(rc)
	_ = rc.Close()
	if !bytes.Equal(got, data) {
		t.Fatal("what's stored isn't what was sent")
	}

	// The answer to the last chunk gets lost: it's sent again.
	state, chunk, err := p.StartUpload(ctx, creds, "again.bin", size, minPart)
	if err != nil {
		t.Fatal(err)
	}
	offset := int64(0)
	for ; offset+chunk < size; offset += chunk {
		if state, _, err = p.SendChunk(ctx, creds, state, offset, size, data[offset:offset+chunk]); err != nil {
			t.Fatal(err)
		}
	}
	var ids [2]string
	for i := range ids {
		if _, ids[i], err = p.SendChunk(ctx, creds, state, offset, size, data[offset:]); err != nil {
			t.Fatalf("last chunk, try %d: %v", i+1, err)
		}
	}
	if ids[0] == "" || ids[0] != ids[1] {
		t.Errorf("ids %q, want the same twice", ids)
	}
	_ = p.Delete(ctx, creds, ids[0])

	// Aborted, also twice, and then sent to.
	if state, _, err = p.StartUpload(ctx, creds, "gone.bin", size, minPart); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := p.AbortUpload(ctx, creds, state); err != nil {
			t.Fatalf("abort: %v", err)
		}
	}
	// A small one: some servers answer and hang up before a large one is through,
	// and then their answer can get lost.
	if _, _, err := p.SendChunk(ctx, creds, state, 0, size, data[:1024]); !errors.Is(err, provider.ErrUploadGone) {
		t.Errorf("a chunk for an aborted upload: %v, want ErrUploadGone", err)
	}
}
