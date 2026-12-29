package blob

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/crypto"
)

func newTestFS(t *testing.T, env Envelope) *FS {
	t.Helper()
	f, err := NewFS(filepath.Join(t.TempDir(), "blobs"), env)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestFSContract(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  Envelope
	}{{"plain", nil}, {"sealed", sealer(t)}} {
		t.Run(tc.name, func(t *testing.T) { exerciseStore(t, newTestFS(t, tc.env)) })
	}
}

// objectFiles lists every file under the store, temporary ones included.
func objectFiles(t *testing.T, f *FS) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(f.dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			rel, _ := filepath.Rel(f.dir, p)
			out = append(out, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestFSLayoutAndSealedAtRest(t *testing.T) {
	f := newTestFS(t, sealer(t))
	obj, err := f.Put(context.Background(), strings.NewReader("private mail body"), "message/rfc822")
	if err != nil {
		t.Fatal(err)
	}
	name := obj.Key.String()
	files := objectFiles(t, f)
	if len(files) != 1 || files[0] != filepath.Join(name[:2], name) {
		t.Fatalf("files = %v, want only the object at <shard>/<key> (no temp files left)", files)
	}
	raw, err := os.ReadFile(filepath.Join(f.dir, files[0]))
	if err != nil {
		t.Fatal(err)
	}
	// Like S3's object metadata, the header keeps the content type in clear; the body is sealed.
	if bytes.Contains(raw, []byte("private mail")) {
		t.Fatalf("plaintext at rest: %q", raw)
	}
	h, _, err := parseFSObject(raw)
	if err != nil || !strings.HasPrefix(h.Meta[metaDEK], "v1:k1:") || h.Meta[metaSize] != "17" {
		t.Fatalf("header = %+v, %v", h, err)
	}
	if runtime.GOOS != "windows" {
		st, _ := os.Stat(filepath.Join(f.dir, files[0]))
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("object mode = %v, want 0600", st.Mode().Perm())
		}
	}
	// A sealed object read without the key ring must fail, not return ciphertext as content.
	plain := &FS{dir: f.dir}
	if _, _, err := plain.Get(context.Background(), obj.Key); err == nil {
		t.Fatal("sealed object returned without key ring")
	}
}

func TestFSSealedStoreRefusesUnsealedObject(t *testing.T) {
	plain := newTestFS(t, nil)
	obj, err := plain.Put(context.Background(), strings.NewReader("forged"), "application/pdf")
	if err != nil {
		t.Fatal(err)
	}
	sealed := &FS{dir: plain.dir, env: sealer(t)}
	if _, _, err := sealed.Get(context.Background(), obj.Key); !errors.Is(err, ErrUnsealed) {
		t.Fatalf("unsealed object served by a sealing store: %v", err)
	}
}

// A file copied to another key's name does not decrypt: the envelope is bound to the key.
func TestFSEnvelopeBoundToKey(t *testing.T) {
	f := newTestFS(t, sealer(t))
	obj, err := f.Put(context.Background(), strings.NewReader("x"), "text/plain")
	if err != nil {
		t.Fatal(err)
	}
	_, src, _ := f.path(obj.Key)
	other := uuid.New()
	dir, dst, _ := f.path(other)
	raw, _ := os.ReadFile(src)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.Get(context.Background(), other); !errors.Is(err, crypto.ErrOpen) {
		t.Fatalf("object copied to another key decrypted: %v", err)
	}
}

type failingReader struct{ n int }

func (r *failingReader) Read(p []byte) (int, error) {
	if r.n > 0 {
		r.n--
		clear(p)
		return len(p), nil
	}
	return 0, errors.New("connection reset")
}

// A Put that fails (reader error, too large, cancelled) leaves no file behind.
func TestFSFailedPutLeavesNothing(t *testing.T) {
	f := newTestFS(t, nil)
	if _, err := f.Put(context.Background(), &failingReader{n: 3}, "application/pdf"); err == nil {
		t.Fatal("reader error ignored")
	}
	if _, err := f.Put(context.Background(), io.LimitReader(zeroReader{}, MaxSize+1), "application/octet-stream"); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("too large: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := f.Put(ctx, strings.NewReader("late"), "text/plain"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled put: %v", err)
	}
	if files := objectFiles(t, f); len(files) != 0 {
		t.Fatalf("files left: %v", files)
	}
}

func TestFSDamagedFile(t *testing.T) {
	f := newTestFS(t, nil)
	obj, err := f.Put(context.Background(), strings.NewReader("body"), "text/plain")
	if err != nil {
		t.Fatal(err)
	}
	_, file, _ := f.path(obj.Key)
	for name, content := range map[string][]byte{
		"empty":         nil,
		"no magic":      []byte("just bytes"),
		"short header":  append([]byte(fsMagic), 0, 0, 1, 0, '{'),
		"bad json":      append([]byte(fsMagic), 0, 0, 0, 2, 'x', 'y'),
		"huge length":   append([]byte(fsMagic), 0xff, 0xff, 0xff, 0xff),
		"truncated hdr": append([]byte(fsMagic), 0, 0),
	} {
		if err := os.WriteFile(file, content, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := f.Get(context.Background(), obj.Key); err == nil || errors.Is(err, ErrNotFound) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestFSKeysStayInside(t *testing.T) {
	f := newTestFS(t, nil)
	if _, _, err := f.path(uuid.Nil); err == nil {
		t.Error("nil key accepted")
	}
	if _, _, err := f.Get(context.Background(), uuid.Nil); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("Get(nil) = %v", err)
	}
	if err := f.Delete(context.Background(), uuid.Nil); err == nil {
		t.Error("Delete(nil) accepted")
	}
	k := uuid.New()
	dir, file, err := f.path(k)
	if err != nil {
		t.Fatal(err)
	}
	if rel, err := filepath.Rel(f.dir, file); err != nil || !filepath.IsLocal(rel) || filepath.Dir(file) != dir {
		t.Fatalf("path %s escapes %s", file, f.dir)
	}
}

func TestNewFSRefusesRelativeDir(t *testing.T) {
	for _, d := range []string{"", "blobs", "./blobs", "../blobs"} {
		if _, err := NewFS(d, nil); err == nil {
			t.Errorf("NewFS(%q) accepted", d)
		}
	}
}

func TestFSCheck(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := (&FS{dir: file}).Check(context.Background()); err == nil {
		t.Error("a file accepted as BLOB_FS_DIR")
	}
	if err := (&FS{dir: filepath.Join(dir, "missing")}).Check(context.Background()); err == nil {
		t.Error("a missing directory passed the check")
	}
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		return
	}
	ro := filepath.Join(dir, "ro")
	if err := os.Mkdir(ro, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o700) })
	if err := (&FS{dir: ro}).Check(context.Background()); err == nil {
		t.Error("a read-only directory passed the check")
	}
	if files, _ := os.ReadDir(dir); len(files) != 2 {
		t.Errorf("check left files: %v", files)
	}
}

func TestFSConcurrent(t *testing.T) {
	f := newTestFS(t, sealer(t))
	var wg sync.WaitGroup
	keys := make([]uuid.UUID, 16)
	for i := range keys {
		wg.Go(func() {
			obj, err := f.Put(context.Background(), strings.NewReader(strings.Repeat("a", i+1)), "text/plain")
			if err != nil {
				t.Error(err)
				return
			}
			keys[i] = obj.Key
		})
	}
	wg.Wait()
	for i, k := range keys {
		rc, obj, err := f.Get(context.Background(), k)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(rc)
		if len(b) != i+1 || obj.Size != int64(i+1) {
			t.Fatalf("object %d = %d bytes", i, len(b))
		}
	}
}
