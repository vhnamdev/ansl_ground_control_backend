// Package objstore is the S3-compatible object storage client shared by
// services that keep files: recordings, mission/map exports, field logs
// (plan Stage 11). The default deployment uses self-hosted SeaweedFS
// (deploy/seaweedfs); any S3 endpoint (MinIO, Garage, AWS) works.
//
// Objects are private. Browsers never get S3 credentials: a service checks
// the caller's permission, then hands out a short-lived presigned URL.
package objstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// Config locates the object store.
type Config struct {
	Endpoint  string // host:port, e.g. seaweedfs:8333
	AccessKey string
	SecretKey string
	UseTLS    bool
	Region    string // SeaweedFS ignores it; AWS needs it
	// PublicEndpoint, if set, is the scheme://host[:port] browsers use to
	// reach the store; presigned URLs are signed for that host.
	PublicEndpoint string
}

// Enabled reports whether an endpoint is configured.
func (c Config) Enabled() bool { return c.Endpoint != "" }

// Store wraps a minio client.
type Store struct {
	c      *minio.Client
	public *minio.Client // signs presigned URLs for the public host
}

// New connects lazily (no network call until first use).
func New(cfg Config) (*Store, error) {
	if !cfg.Enabled() {
		return nil, errors.New("objstore: no endpoint configured")
	}
	if cfg.AccessKey == "" || cfg.SecretKey == "" {
		return nil, errors.New("objstore: access key and secret key are required")
	}
	region := cfg.Region
	if region == "" {
		region = "us-east-1"
	}
	mk := func(endpoint string, secure bool) (*minio.Client, error) {
		return minio.New(endpoint, &minio.Options{
			Creds:  credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, ""),
			Secure: secure,
			Region: region,
		})
	}
	c, err := mk(cfg.Endpoint, cfg.UseTLS)
	if err != nil {
		return nil, fmt.Errorf("objstore: %w", err)
	}
	s := &Store{c: c, public: c}
	if cfg.PublicEndpoint != "" {
		u, err := url.Parse(cfg.PublicEndpoint)
		if err != nil || u.Host == "" {
			return nil, fmt.Errorf("objstore: bad public endpoint %q", cfg.PublicEndpoint)
		}
		if s.public, err = mk(u.Host, u.Scheme == "https"); err != nil {
			return nil, fmt.Errorf("objstore: %w", err)
		}
	}
	return s, nil
}

// EnsureBucket creates bucket if it does not exist.
func (s *Store) EnsureBucket(ctx context.Context, bucket string) error {
	ok, err := s.c.BucketExists(ctx, bucket)
	if err != nil {
		return fmt.Errorf("objstore: bucket %s: %w", bucket, err)
	}
	if ok {
		return nil
	}
	if err := s.c.MakeBucket(ctx, bucket, minio.MakeBucketOptions{}); err != nil {
		// Lost a creation race with another service: fine.
		if resp := minio.ToErrorResponse(err); resp.Code == "BucketAlreadyOwnedByYou" || resp.Code == "BucketAlreadyExists" {
			return nil
		}
		return fmt.Errorf("objstore: create bucket %s: %w", bucket, err)
	}
	return nil
}

// Object describes a stored object.
type Object struct {
	Key          string
	Size         int64
	ContentType  string
	LastModified time.Time
	Metadata     map[string]string
}

// Put stores r under key. size may be -1 when unknown (streams in parts).
func (s *Store) Put(ctx context.Context, bucket, key string, r io.Reader, size int64, contentType string, meta map[string]string) error {
	if err := CheckKey(key); err != nil {
		return err
	}
	_, err := s.c.PutObject(ctx, bucket, key, r, size, minio.PutObjectOptions{ContentType: contentType, UserMetadata: meta})
	if err != nil {
		return fmt.Errorf("objstore: put %s/%s: %w", bucket, key, err)
	}
	return nil
}

// Get opens key for reading. The caller closes the reader.
func (s *Store) Get(ctx context.Context, bucket, key string) (io.ReadCloser, *Object, error) {
	o, err := s.c.GetObject(ctx, bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, nil, fmt.Errorf("objstore: get %s/%s: %w", bucket, key, err)
	}
	st, err := o.Stat()
	if err != nil {
		_ = o.Close()
		if minio.ToErrorResponse(err).Code == "NoSuchKey" {
			return nil, nil, ErrNotFound
		}
		return nil, nil, fmt.Errorf("objstore: stat %s/%s: %w", bucket, key, err)
	}
	return o, toObject(st), nil
}

// ErrNotFound is returned for a missing key.
var ErrNotFound = errors.New("objstore: not found")

// List returns objects under prefix (at most limit; 0 = 1000).
func (s *Store) List(ctx context.Context, bucket, prefix string, limit int) ([]Object, error) {
	if limit <= 0 {
		limit = 1000
	}
	var out []Object
	for o := range s.c.ListObjects(ctx, bucket, minio.ListObjectsOptions{Prefix: prefix, Recursive: true}) {
		if o.Err != nil {
			return nil, fmt.Errorf("objstore: list %s/%s: %w", bucket, prefix, o.Err)
		}
		out = append(out, *toObject(o))
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// Delete removes key (no error if absent).
func (s *Store) Delete(ctx context.Context, bucket, key string) error {
	if err := s.c.RemoveObject(ctx, bucket, key, minio.RemoveObjectOptions{}); err != nil {
		return fmt.Errorf("objstore: delete %s/%s: %w", bucket, key, err)
	}
	return nil
}

// PresignGet returns a URL that downloads key for ttl (max 7 days).
func (s *Store) PresignGet(ctx context.Context, bucket, key string, ttl time.Duration) (*url.URL, error) {
	return s.presignGet(ctx, bucket, key, ttl, nil)
}

// PresignDownload returns a URL whose signed response asks the browser to
// download using filename.
func (s *Store) PresignDownload(ctx context.Context, bucket, key, filename string, ttl time.Duration) (*url.URL, error) {
	filename = strings.ReplaceAll(filepath.Base(filename), "\"", "")
	params := url.Values{"response-content-disposition": {`attachment; filename="` + filename + `"`}}
	return s.presignGet(ctx, bucket, key, ttl, params)
}

func (s *Store) presignGet(ctx context.Context, bucket, key string, ttl time.Duration, params url.Values) (*url.URL, error) {
	if ttl <= 0 || ttl > 7*24*time.Hour {
		return nil, errors.New("objstore: presign ttl must be in (0, 7d]")
	}
	u, err := s.public.PresignedGetObject(ctx, bucket, key, ttl, params)
	if err != nil {
		return nil, fmt.Errorf("objstore: presign %s/%s: %w", bucket, key, err)
	}
	return u, nil
}

// ReadinessCheck probes the store for server.AddReadinessCheck.
func (s *Store) ReadinessCheck(bucket string) func(context.Context) error {
	return func(ctx context.Context) error {
		_, err := s.c.BucketExists(ctx, bucket)
		return err
	}
}

// CheckKey rejects keys that are empty, absolute, contain "..", control
// characters or backslashes, so a key built from user input cannot escape
// its prefix or confuse downstream tools.
func CheckKey(key string) error {
	switch {
	case key == "" || len(key) > 1024:
		return errors.New("objstore: key must be 1..1024 bytes")
	case strings.HasPrefix(key, "/"):
		return errors.New("objstore: key must not start with /")
	case strings.Contains(key, "\\"):
		return errors.New("objstore: key must not contain a backslash")
	}
	for _, seg := range strings.Split(key, "/") {
		if seg == ".." || seg == "." || seg == "" {
			return fmt.Errorf("objstore: bad key segment in %q", key)
		}
	}
	for _, r := range key {
		if r < 0x20 || r == 0x7f {
			return errors.New("objstore: key contains control characters")
		}
	}
	return nil
}

func toObject(o minio.ObjectInfo) *Object {
	return &Object{Key: o.Key, Size: o.Size, ContentType: o.ContentType, LastModified: o.LastModified, Metadata: o.UserMetadata}
}
