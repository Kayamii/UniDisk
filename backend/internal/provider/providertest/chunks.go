package providertest

import (
	"context"
	"testing"

	"github.com/unidisk/unidisk/internal/provider"
)

// SendAllTwice uploads data in chunks, and sends every chunk but the last one
// twice from the same state, as after an answer that got lost.
func SendAllTwice(ctx context.Context, t *testing.T, u provider.ChunkUploader, creds map[string]string, name string, data []byte, chunk int64) string {
	t.Helper()
	size := int64(len(data))
	state, chunk, err := u.StartUpload(ctx, creds, name, size, chunk)
	if err != nil {
		t.Fatal(err)
	}
	for offset := int64(0); ; offset += chunk {
		end := min(offset+chunk, size)
		next, id, err := u.SendChunk(ctx, creds, state, offset, size, data[offset:end])
		if err != nil {
			t.Fatalf("chunk at %d: %v", offset, err)
		}
		if end == size {
			return id
		}
		if id != "" {
			t.Fatalf("chunk at %d of %d finished the upload: %q", offset, size, id)
		}
		again, _, err := u.SendChunk(ctx, creds, state, offset, size, data[offset:end])
		if err != nil {
			t.Fatalf("chunk at %d again: %v", offset, err)
		}
		if state = next; again != next {
			state = again
		}
	}
}
