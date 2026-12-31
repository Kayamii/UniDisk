package s3

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/unidisk/unidisk/internal/provider"
)

// Like TestListFolderAgainstRealS3, this needs a real server.
func TestStatAgainstRealS3(t *testing.T) {
	endpoint := os.Getenv("UNIDISK_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("UNIDISK_TEST_S3_ENDPOINT not set")
	}
	creds := map[string]string{
		"access_key_id": os.Getenv("UNIDISK_TEST_S3_ACCESS_KEY"), "secret_access_key": os.Getenv("UNIDISK_TEST_S3_SECRET_KEY"),
		"bucket": os.Getenv("UNIDISK_TEST_S3_BUCKET"), "region": "us-east-1", "endpoint": endpoint,
	}
	ctx, p := context.Background(), New()
	stat := func(creds map[string]string, id string) (provider.ObjectInfo, error) {
		ask, err := p.Statter(ctx, creds)
		if err != nil {
			t.Fatal(err)
		}
		return ask(ctx, id)
	}
	id, err := p.Upload(ctx, creds, "stat é.txt", 5, strings.NewReader("12345"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Delete(ctx, creds, id) })
	info, err := stat(creds, id)
	if err != nil || info.Size != 5 || !strings.HasPrefix(info.Hash, "etag:") {
		t.Fatalf("%+v, %v", info, err)
	}
	if again, err := stat(creds, id); err != nil || again != info {
		t.Errorf("asked again: %+v, %v", again, err)
	}
	with := func(key, value string) map[string]string {
		c := map[string]string{}
		for k, v := range creds {
			c[k] = v
		}
		c[key] = value
		return c
	}
	// Not files that are missing, but an account that isn't set up right.
	for what, c := range map[string]map[string]string{
		"another bucket": with("bucket", "no-such-bucket"), "a wrong secret": with("secret_access_key", "wrong"),
	} {
		if _, err := stat(c, id); err == nil || errors.Is(err, provider.ErrObjectNotFound) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if err := p.Delete(ctx, creds, id); err != nil {
		t.Fatal(err)
	}
	if _, err := stat(creds, id); !errors.Is(err, provider.ErrObjectNotFound) {
		t.Errorf("deleted: %v, want ErrObjectNotFound", err)
	}
}
