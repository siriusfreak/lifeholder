package blob

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

// fakeS3 is just enough of the S3 REST API for minio-go's BucketExists, PutObject, GetObject and
// RemoveObject on one path-style bucket. It runs over TLS so the adapter's S3_CA_FILE path is
// exercised too, and it records what reached "storage" so tests can assert ciphertext at rest.
type fakeS3 struct {
	bucket  string
	mu      sync.Mutex
	objects map[string]fakeObject
}

type fakeObject struct {
	body        []byte
	contentType string
	meta        http.Header // X-Amz-Meta-* only
}

func newFakeS3(t *testing.T, bucket string) (*fakeS3, S3Config) {
	t.Helper()
	f := &fakeS3{bucket: bucket, objects: map[string]fakeObject{}}
	srv := httptest.NewTLSServer(f)
	t.Cleanup(srv.Close)
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.WriteFile(caFile, pemBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	return f, S3Config{
		Endpoint: strings.TrimPrefix(srv.URL, "https://"), Bucket: bucket,
		AccessKey: "test", SecretKey: "test-secret", Region: "us-east-1",
		UseSSL: true, PathStyle: true, CAFile: caFile,
	}
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") {
		f.fail(w, http.StatusForbidden, "AccessDenied")
		return
	}
	bucket, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if bucket != f.bucket {
		f.fail(w, http.StatusNotFound, "NoSuchBucket")
		return
	}
	if key == "" {
		// HEAD bucket (BucketExists) and anything else on the bucket itself.
		w.WriteHeader(http.StatusOK)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.Method {
	case http.MethodPut:
		body, err := io.ReadAll(r.Body)
		if err != nil {
			f.fail(w, http.StatusBadRequest, "IncompleteBody")
			return
		}
		meta := http.Header{}
		for k, v := range r.Header {
			if strings.HasPrefix(k, "X-Amz-Meta-") {
				meta[k] = v
			}
		}
		f.objects[key] = fakeObject{body: body, contentType: r.Header.Get("Content-Type"), meta: meta}
		sum := sha256.Sum256(body)
		w.Header().Set("ETag", `"`+hex.EncodeToString(sum[:16])+`"`)
		w.WriteHeader(http.StatusOK)
	case http.MethodGet, http.MethodHead:
		o, ok := f.objects[key]
		if !ok {
			f.fail(w, http.StatusNotFound, "NoSuchKey")
			return
		}
		h := w.Header()
		for k, v := range o.meta {
			h[k] = v
		}
		sum := sha256.Sum256(o.body)
		h.Set("ETag", `"`+hex.EncodeToString(sum[:16])+`"`)
		h.Set("Content-Type", o.contentType)
		h.Set("Content-Length", fmt.Sprint(len(o.body)))
		h.Set("Last-Modified", time.Now().UTC().Format(http.TimeFormat))
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write(o.body)
		}
	case http.MethodDelete:
		delete(f.objects, key)
		w.WriteHeader(http.StatusNoContent)
	default:
		f.fail(w, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

func (f *fakeS3) fail(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>%s</Code><Message>%s</Message></Error>`, code, code)
}

func (f *fakeS3) object(key uuid.UUID) (fakeObject, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.objects[key.String()]
	return o, ok
}

func (f *fakeS3) replace(key uuid.UUID, o fakeObject) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objects[key.String()] = o
}

func TestS3AgainstFake(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  Envelope
	}{{"plain", nil}, {"sealed", sealer(t)}} {
		t.Run(tc.name, func(t *testing.T) {
			_, cfg := newFakeS3(t, "lifeholder")
			s, err := NewS3(cfg, tc.env)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Check(context.Background()); err != nil {
				t.Fatal(err)
			}
			exerciseStore(t, s)
		})
	}
}

func TestS3CheckMissingBucket(t *testing.T) {
	_, cfg := newFakeS3(t, "lifeholder")
	cfg.Bucket = "other"
	s, err := NewS3(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Check(context.Background()); err == nil {
		t.Fatal("missing bucket passed the check")
	}
}

func TestS3SealedAtRest(t *testing.T) {
	fake, cfg := newFakeS3(t, "lifeholder")
	s, err := NewS3(cfg, sealer(t))
	if err != nil {
		t.Fatal(err)
	}
	obj, err := s.Put(context.Background(), strings.NewReader("Lohnsteuerbescheinigung 2025"), "application/pdf")
	if err != nil {
		t.Fatal(err)
	}
	stored, ok := fake.object(obj.Key)
	if !ok {
		t.Fatal("object not stored")
	}
	// The object's own Content-Type describes ciphertext; the real one travels in metadata.
	if bytes.Contains(stored.body, []byte("Lohnsteuer")) || stored.contentType != "application/octet-stream" ||
		stored.meta.Get("X-Amz-Meta-Lh-Content-Type") != "application/pdf" || stored.meta.Get("X-Amz-Meta-Lh-Dek") == "" {
		t.Fatalf("stored = %q ct=%q meta=%v", stored.body, stored.contentType, stored.meta)
	}

	// Someone with bucket write access swaps the bytes for an unsealed object: refuse, never serve it.
	fake.replace(obj.Key, fakeObject{body: []byte("%PDF forged"), contentType: "application/pdf", meta: http.Header{}})
	if _, _, err := s.Get(context.Background(), obj.Key); !errors.Is(err, ErrUnsealed) {
		t.Fatalf("unsealed swap: %v", err)
	}
}

func TestS3PlainKeepsContentType(t *testing.T) {
	fake, cfg := newFakeS3(t, "lifeholder")
	s, err := NewS3(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	obj, err := s.Put(context.Background(), strings.NewReader("a,b"), "text/csv")
	if err != nil {
		t.Fatal(err)
	}
	if o, _ := fake.object(obj.Key); o.contentType != "text/csv" {
		t.Fatalf("content type = %q", o.contentType)
	}
}

func TestMapErr(t *testing.T) {
	if err := mapErr(errors.New("boom")); errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("mapErr(other) = %v", err)
	}
}
