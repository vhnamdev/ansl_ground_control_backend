//go:build integration

package integration

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/ansl/ground-control/backend/internal/platform/objstore"
)

// TestObjectStore runs against the SeaweedFS S3 gateway from compose.
func TestObjectStore(t *testing.T) {
	ep := os.Getenv("ORGCS_S3_ENDPOINT")
	if ep == "" {
		t.Skip("ORGCS_S3_ENDPOINT not set; run via `make test-integration`")
	}
	s, err := objstore.New(objstore.Config{Endpoint: ep, AccessKey: os.Getenv("ORGCS_S3_ACCESS_KEY"), SecretKey: os.Getenv("ORGCS_S3_SECRET_KEY")})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	bucket := "it-" + uuid.NewString()[:8]
	if err := s.EnsureBucket(ctx, bucket); err != nil {
		t.Fatal(err)
	}
	if err := s.EnsureBucket(ctx, bucket); err != nil { // idempotent
		t.Fatal(err)
	}

	body := bytes.Repeat([]byte("orgcs"), 1000)
	key := "field/ugv-201/probe.tar.gz"
	if err := s.Put(ctx, bucket, key, bytes.NewReader(body), int64(len(body)), "application/gzip", map[string]string{"robot": "ugv-201"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(ctx, bucket, "../escape", bytes.NewReader(body), int64(len(body)), "", nil); err == nil {
		t.Fatal("traversal key accepted")
	}

	r, obj, err := s.Get(ctx, bucket, key)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(r)
	r.Close()
	if !bytes.Equal(got, body) || obj.ContentType != "application/gzip" || obj.Size != int64(len(body)) {
		t.Fatalf("round trip mismatch: %d bytes, %+v", len(got), obj)
	}
	if _, _, err := s.Get(ctx, bucket, "missing/key"); err != objstore.ErrNotFound {
		t.Fatalf("missing key: got %v, want ErrNotFound", err)
	}

	u, err := s.PresignGet(ctx, bucket, key, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(u.String())
	if err != nil {
		t.Fatal(err)
	}
	pb, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !bytes.Equal(pb, body) {
		t.Fatalf("presigned GET: %d, %d bytes", resp.StatusCode, len(pb))
	}
	// Unsigned access is refused: objects are private.
	u.RawQuery = ""
	if resp, err := http.Get(u.String()); err == nil {
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			t.Fatal("object readable without a signature")
		}
	}

	list, err := s.List(ctx, bucket, "field/", 0)
	if err != nil || len(list) != 1 || list[0].Key != key {
		t.Fatalf("list: %v %+v", err, list)
	}
	if err := s.Delete(ctx, bucket, key); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.List(ctx, bucket, "", 0); len(list) != 0 {
		t.Fatalf("object still listed after delete: %+v", list)
	}
}
