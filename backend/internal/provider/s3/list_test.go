package s3

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
)

// TestListFolderMapsPrefixesAndKeys runs against a local server that answers
// ListObjectsV2 the way S3 does.
func TestListFolderMapsPrefixesAndKeys(t *testing.T) {
	var (
		mu  sync.Mutex
		got []*http.Request
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = append(got, r)
		mu.Unlock()
		if r.Method != http.MethodGet {
			t.Errorf("listing made a %s request", r.Method)
		}
		w.Header().Set("Content-Type", "application/xml")
		if r.URL.Query().Get("continuation-token") == "" {
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<ListBucketResult><Name>b</Name><Prefix>photos/</Prefix><Delimiter>/</Delimiter>
<IsTruncated>true</IsTruncated><NextContinuationToken>TOKEN2</NextContinuationToken>
<CommonPrefixes><Prefix>photos/2024/</Prefix></CommonPrefixes>
<Contents><Key>photos/</Key><Size>0</Size></Contents>
<Contents><Key>photos/cat.jpg</Key><Size>1234</Size><LastModified>2024-03-04T05:06:07.000Z</LastModified></Contents>
</ListBucketResult>`))
			return
		}
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<ListBucketResult><Name>b</Name><IsTruncated>false</IsTruncated>
<Contents><Key>photos/dog.png</Key><Size>5</Size></Contents></ListBucketResult>`))
	}))
	defer srv.Close()

	creds := map[string]string{"access_key_id": "a", "secret_access_key": "s", "bucket": "b",
		"region": "us-east-1", "endpoint": srv.URL}
	p := New()
	items, next, err := p.ListFolder(context.Background(), creds, "photos/", "")
	if err != nil {
		t.Fatal(err)
	}
	q := got[0].URL.Query()
	if q.Get("prefix") != "photos/" || q.Get("delimiter") != "/" || q.Get("list-type") != "2" {
		t.Fatalf("query = %v", q)
	}
	if next != "TOKEN2" || len(items) != 2 {
		t.Fatalf("items = %+v next %q (the folder marker object must be skipped)", items, next)
	}
	if d := items[0]; d.ID != "photos/2024/" || d.Name != "2024" || !d.IsDir {
		t.Fatalf("prefix = %+v", d)
	}
	if f := items[1]; f.ID != "photos/cat.jpg" || f.Name != "cat.jpg" || f.Size != 1234 ||
		f.MimeType != "image/jpeg" || !f.Downloadable || f.ModifiedAt.IsZero() {
		t.Fatalf("object = %+v", f)
	}

	items, next, err = p.ListFolder(context.Background(), creds, "photos/", "TOKEN2")
	if err != nil || next != "" || len(items) != 1 || items[0].Name != "dog.png" {
		t.Fatalf("page 2 = %+v %q %v", items, next, err)
	}
	if got[1].URL.Query().Get("continuation-token") != "TOKEN2" {
		t.Fatalf("page 2 query = %v", got[1].URL.Query())
	}

	if _, _, err := p.ListFolder(context.Background(), creds, "no-trailing-slash", ""); err == nil {
		t.Fatal("a prefix without a trailing slash was accepted")
	}
}

// TestListFolderAgainstRealS3 is an integration test against a real
// S3-compatible server (MinIO in CI). It is skipped unless
// UNIDISK_TEST_S3_ENDPOINT is set; the bucket must exist and be empty.
func TestListFolderAgainstRealS3(t *testing.T) {
	endpoint := os.Getenv("UNIDISK_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("UNIDISK_TEST_S3_ENDPOINT not set")
	}
	creds := map[string]string{
		"access_key_id":     os.Getenv("UNIDISK_TEST_S3_ACCESS_KEY"),
		"secret_access_key": os.Getenv("UNIDISK_TEST_S3_SECRET_KEY"),
		"bucket":            os.Getenv("UNIDISK_TEST_S3_BUCKET"),
		"region":            "us-east-1",
		"endpoint":          endpoint,
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	p := New()
	client, bucket, err := p.clientFor(ctx, creds)
	if err != nil {
		t.Fatal(err)
	}
	// Objects "already in the bucket", written directly (not via UniDisk).
	keys := []string{"top.txt", "docs/a.md", "docs/deep/b.bin", "empty/"}
	for i := 0; i < 1005; i++ { // more than one 1000-key page
		keys = append(keys, fmt.Sprintf("many/%04d.txt", i))
	}
	for _, k := range keys {
		if err := putObject(ctx, client, bucket, k); err != nil {
			t.Fatalf("seed %s: %v", k, err)
		}
	}
	t.Cleanup(func() {
		for _, k := range keys {
			_ = p.Delete(context.Background(), creds, k)
		}
	})

	list := func(folder string) (dirs, files []string) {
		token := ""
		for {
			items, next, err := p.ListFolder(ctx, creds, folder, token)
			if err != nil {
				t.Fatalf("list %q: %v", folder, err)
			}
			for _, it := range items {
				if it.IsDir {
					dirs = append(dirs, it.ID)
				} else {
					files = append(files, it.ID)
				}
			}
			if next == "" {
				return
			}
			token = next
		}
	}
	dirs, files := list("")
	if strings.Join(dirs, ",") != "docs/,empty/,many/" || strings.Join(files, ",") != "top.txt" {
		t.Fatalf("root: dirs %v files %v", dirs, files)
	}
	dirs, files = list("docs/")
	if strings.Join(dirs, ",") != "docs/deep/" || strings.Join(files, ",") != "docs/a.md" {
		t.Fatalf("docs/: dirs %v files %v", dirs, files)
	}
	if dirs, files = list("empty/"); len(dirs)+len(files) != 0 {
		t.Fatalf("empty/: %v %v", dirs, files)
	}
	if _, files = list("many/"); len(files) != 1005 {
		t.Fatalf("many/: %d files across pages, want 1005", len(files))
	}
}

func putObject(ctx context.Context, client *awss3.Client, bucket, key string) error {
	body := "x"
	if strings.HasSuffix(key, "/") {
		body = "" // folder marker object
	}
	_, err := client.PutObject(ctx, &awss3.PutObjectInput{Bucket: &bucket, Key: &key, Body: strings.NewReader(body)})
	return err
}
