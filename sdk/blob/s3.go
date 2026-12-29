package blob

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// S3Config is the subset of config.S3 the adapter needs.
type S3Config struct {
	Endpoint  string
	Bucket    string
	AccessKey string
	SecretKey string
	Region    string
	UseSSL    bool
	PathStyle bool
	CAFile    string
}

// S3 stores blobs in an S3-compatible bucket (MinIO, AWS, ...). Object keys are the UUIDs; the sealed DEK and plaintext size travel as
// user metadata, so the object alone is enough to decrypt it with the key ring.
type S3 struct {
	client *minio.Client
	bucket string
	env    Envelope
}

var _ Store = (*S3)(nil)

// NewS3 builds the adapter. env nil disables envelope encryption (BLOB_SEAL=false).
func NewS3(cfg S3Config, env Envelope) (*S3, error) {
	opts := &minio.Options{
		Creds:  credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, ""),
		Secure: cfg.UseSSL,
		Region: cfg.Region,
	}
	if cfg.PathStyle {
		opts.BucketLookup = minio.BucketLookupPath
	}
	if cfg.CAFile != "" {
		tr, err := transportWithCA(cfg.CAFile)
		if err != nil {
			return nil, err
		}
		opts.Transport = tr
	}
	client, err := minio.New(cfg.Endpoint, opts)
	if err != nil {
		return nil, fmt.Errorf("blob: s3 client: %w", err)
	}
	return &S3{client: client, bucket: cfg.Bucket, env: env}, nil
}

// transportWithCA trusts the system roots plus the PEM bundle at path (the cluster's internal CA).
func transportWithCA(path string) (*http.Transport, error) {
	pem, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("blob: read S3_CA_FILE: %w", err)
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(pem) {
		return nil, errors.New("blob: S3_CA_FILE has no PEM certificates")
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	return tr, nil
}

// Check verifies the bucket exists; used by readiness and startup (degraded mode when it fails).
func (s *S3) Check(ctx context.Context) error {
	ok, err := s.client.BucketExists(ctx, s.bucket)
	if err != nil {
		return fmt.Errorf("blob: bucket check: %w", err)
	}
	if !ok {
		return fmt.Errorf("blob: bucket %q does not exist", s.bucket)
	}
	return nil
}

// Put implements Store.
func (s *S3) Put(ctx context.Context, r io.Reader, contentType string) (Object, error) {
	data, err := readLimited(r)
	if err != nil {
		return Object{}, err
	}
	key := uuid.New()
	stored, meta, err := encode(s.env, key, data)
	if err != nil {
		return Object{}, err
	}
	_, err = s.client.PutObject(ctx, s.bucket, key.String(), bytes.NewReader(stored), int64(len(stored)), minio.PutObjectOptions{
		ContentType:  storedContentType(s.env, contentType),
		UserMetadata: withCT(meta, contentType),
	})
	if err != nil {
		return Object{}, fmt.Errorf("blob: put: %w", err)
	}
	return Object{Key: key, ContentType: contentType, Size: int64(len(data))}, nil
}

// Get implements Store.
func (s *S3) Get(ctx context.Context, key uuid.UUID) (io.ReadCloser, Object, error) {
	obj, err := s.client.GetObject(ctx, s.bucket, key.String(), minio.GetObjectOptions{})
	if err != nil {
		return nil, Object{}, mapErr(err)
	}
	defer obj.Close()
	info, err := obj.Stat()
	if err != nil {
		return nil, Object{}, mapErr(err)
	}
	stored, err := io.ReadAll(io.LimitReader(obj, MaxSize+1024))
	if err != nil {
		return nil, Object{}, mapErr(err)
	}
	meta := normalizeMeta(info.UserMetadata)
	pt, err := decode(s.env, key, stored, meta)
	if err != nil {
		return nil, Object{}, err
	}
	ct := meta[metaCT]
	if ct == "" {
		ct = info.ContentType
	}
	return nopCloser(pt), Object{Key: key, ContentType: ct, Size: int64(len(pt))}, nil
}

// Delete implements Store. MinIO treats a missing key as success, which suits retried purges.
func (s *S3) Delete(ctx context.Context, key uuid.UUID) error {
	if err := s.client.RemoveObject(ctx, s.bucket, key.String(), minio.RemoveObjectOptions{}); err != nil {
		return fmt.Errorf("blob: delete: %w", err)
	}
	return nil
}

const metaCT = "Lh-Content-Type"

// When sealed, the object's own Content-Type would only describe ciphertext; keep the real one in
// metadata and store octet-stream so nothing (a browser, an indexer) tries to interpret it.
func storedContentType(env Envelope, ct string) string {
	if env != nil {
		return "application/octet-stream"
	}
	return ct
}

func withCT(meta map[string]string, ct string) map[string]string {
	meta[metaCT] = ct
	return meta
}

// normalizeMeta maps the X-Amz-Meta-* keys minio returns back to our canonical names.
func normalizeMeta(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		k = strings.TrimPrefix(http.CanonicalHeaderKey(k), "X-Amz-Meta-")
		out[http.CanonicalHeaderKey(k)] = v
	}
	if _, ok := out[metaSize]; ok {
		if _, err := strconv.Atoi(out[metaSize]); err != nil {
			delete(out, metaSize)
		}
	}
	return out
}

func mapErr(err error) error {
	switch minio.ToErrorResponse(err).Code {
	case "NoSuchKey", "NotFound":
		return ErrNotFound
	}
	return fmt.Errorf("blob: %w", err)
}
