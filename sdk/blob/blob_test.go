package blob

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"

	"github.com/siriusfreak/lifeholder/sdk/crypto"
)

func sealer(t *testing.T) *crypto.Sealer {
	t.Helper()
	s, err := crypto.NewSealer(map[string][]byte{"k1": bytes.Repeat([]byte{7}, 32)}, "k1")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// exerciseStore is the shared contract every Store implementation must pass.
func exerciseStore(t *testing.T, s Store) {
	t.Helper()
	ctx := context.Background()
	body := []byte("%PDF-1.7 scanned Steuerbescheid")
	obj, err := s.Put(ctx, bytes.NewReader(body), "application/pdf")
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if obj.Key == uuid.Nil || obj.Size != int64(len(body)) || obj.ContentType != "application/pdf" {
		t.Fatalf("Put object = %+v", obj)
	}
	rc, got, err := s.Get(ctx, obj.Key)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	data, _ := io.ReadAll(rc)
	_ = rc.Close()
	if !bytes.Equal(data, body) || got.Size != obj.Size || got.ContentType != "application/pdf" {
		t.Fatalf("Get = %q %+v", data, got)
	}
	if err := s.Delete(ctx, obj.Key); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, _, err := s.Get(ctx, obj.Key); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after delete: %v", err)
	}
	if err := s.Delete(ctx, obj.Key); err != nil {
		t.Fatalf("Delete twice: %v", err)
	}
	if _, _, err := s.Get(ctx, uuid.New()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get unknown: %v", err)
	}
}

func TestMemoryContract(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  Envelope
	}{{"plain", nil}, {"sealed", sealer(t)}} {
		t.Run(tc.name, func(t *testing.T) { exerciseStore(t, NewMemory(tc.env)) })
	}
}

func TestMemorySealedAtRest(t *testing.T) {
	m := NewMemory(sealer(t))
	obj, err := m.Put(context.Background(), strings.NewReader("private mail body"), "message/rfc822")
	if err != nil {
		t.Fatal(err)
	}
	raw, meta, _ := m.Raw(obj.Key)
	if bytes.Contains(raw, []byte("private mail")) || !strings.HasPrefix(meta[metaDEK], "v1:k1:") {
		t.Fatalf("stored plaintext or no DEK: %q %v", raw, meta)
	}
	// A sealed object read without the key ring must fail, not return ciphertext as content.
	plain := NewMemory(nil)
	plain.objects = m.objects
	if _, _, err := plain.Get(context.Background(), obj.Key); err == nil {
		t.Fatal("sealed object returned without key ring")
	}
}

func TestEnvelopeBoundToKey(t *testing.T) {
	env := sealer(t)
	k1, k2 := uuid.New(), uuid.New()
	stored, meta, err := encode(env, k1, []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decode(env, k2, stored, meta); !errors.Is(err, crypto.ErrOpen) {
		t.Fatalf("object copied to another key decrypted: %v", err)
	}
}

func TestTooLarge(t *testing.T) {
	m := NewMemory(nil)
	_, err := m.Put(context.Background(), io.LimitReader(zeroReader{}, MaxSize+1), "application/octet-stream")
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v", err)
	}
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestNormalizeMeta(t *testing.T) {
	got := normalizeMeta(map[string]string{"X-Amz-Meta-Lh-Dek": "v1:k", "lh-size": "12", "X-Amz-Meta-Lh-Content-Type": "a/b"})
	if got[metaDEK] != "v1:k" || got[metaSize] != "12" || got[metaCT] != "a/b" {
		t.Fatalf("normalizeMeta = %v", got)
	}
}

func TestTransportWithCA(t *testing.T) {
	if _, err := transportWithCA("/nonexistent/ca.pem"); err == nil {
		t.Error("missing file accepted")
	}
	f := t.TempDir() + "/ca.pem"
	if err := os.WriteFile(f, []byte("not pem"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := transportWithCA(f); err == nil {
		t.Error("non-PEM accepted")
	}
}

// TestS3Contract runs against a real MinIO when LIFEHOLDER_TEST_S3_ENDPOINT is set
// (e.g. `docker compose up -d minio`), with the bucket already created.
func TestS3Contract(t *testing.T) {
	endpoint := os.Getenv("LIFEHOLDER_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("LIFEHOLDER_TEST_S3_ENDPOINT is not set")
	}
	cfg := S3Config{
		Endpoint:  endpoint,
		Bucket:    envOr("LIFEHOLDER_TEST_S3_BUCKET", "lifeholder"),
		AccessKey: os.Getenv("LIFEHOLDER_TEST_S3_ACCESS_KEY"),
		SecretKey: os.Getenv("LIFEHOLDER_TEST_S3_SECRET_KEY"),
		Region:    "us-east-1",
		PathStyle: true,
	}
	for _, tc := range []struct {
		name string
		env  Envelope
	}{{"plain", nil}, {"sealed", sealer(t)}} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := NewS3(cfg, tc.env)
			if err != nil {
				t.Fatal(err)
			}
			if ok, _ := s.client.BucketExists(context.Background(), cfg.Bucket); !ok {
				if err := s.client.MakeBucket(context.Background(), cfg.Bucket, minio.MakeBucketOptions{Region: cfg.Region}); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.Check(context.Background()); err != nil {
				t.Fatal(err)
			}
			exerciseStore(t, s)
		})
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func TestSealedStoreRefusesUnsealedObject(t *testing.T) {
	plain := NewMemory(nil)
	obj, err := plain.Put(context.Background(), strings.NewReader("forged"), "application/pdf")
	if err != nil {
		t.Fatal(err)
	}
	sealed := NewMemory(sealer(t))
	sealed.objects = plain.objects
	if _, _, err := sealed.Get(context.Background(), obj.Key); !errors.Is(err, ErrUnsealed) {
		t.Fatalf("unsealed object served by a sealing store: %v", err)
	}
}
