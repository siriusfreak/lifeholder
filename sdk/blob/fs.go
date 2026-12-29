package blob

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"

	"github.com/google/uuid"
)

// FS stores blobs as files under one directory (BLOB_BACKEND=fs, BLOB_FS_DIR), for an install
// without an S3 service. Every object is one file, <dir>/<first two hex digits of the key>/<key>:
// a short header with the content type and the metadata S3 keeps next to an object (the sealed
// DEK and the plaintext size), then the stored bytes. A write goes to a temporary file in the
// same directory, is synced and renamed into place, so a reader sees the whole object or none.
//
// Semantics match S3: Get of a missing key is ErrNotFound, Delete of a missing key succeeds, and
// with an Envelope the file holds ciphertext only.
type FS struct {
	dir string
	env Envelope
}

var _ Store = (*FS)(nil)

// fsMagic starts every object file; the version digit changes with the layout.
const fsMagic = "LHBLOB1\n"

// maxFSHeader bounds the JSON header (content type and two metadata values).
const maxFSHeader = 64 << 10

// fsName is the only file name an object may have: a canonical lower-case UUID.
var fsName = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

type fsHeader struct {
	ContentType string            `json:"content_type"`
	Meta        map[string]string `json:"meta"`
}

// NewFS opens the store at dir (an absolute path), creating it with mode 0700 when missing. env
// nil disables envelope encryption (BLOB_SEAL=false).
func NewFS(dir string, env Envelope) (*FS, error) {
	if dir == "" || !filepath.IsAbs(dir) {
		return nil, errors.New("blob: BLOB_FS_DIR must be an absolute path")
	}
	dir = filepath.Clean(dir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("blob: create BLOB_FS_DIR: %w", err)
	}
	return &FS{dir: dir, env: env}, nil
}

// Check verifies the directory exists and is writable; used at startup like the S3 bucket check.
func (f *FS) Check(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	st, err := os.Stat(f.dir)
	if err != nil {
		return fmt.Errorf("blob: BLOB_FS_DIR: %w", err)
	}
	if !st.IsDir() {
		return fmt.Errorf("blob: BLOB_FS_DIR %s is not a directory", f.dir)
	}
	tmp, err := os.CreateTemp(f.dir, ".check-*")
	if err != nil {
		return fmt.Errorf("blob: BLOB_FS_DIR is not writable: %w", err)
	}
	name := tmp.Name()
	_ = tmp.Close()
	if err := os.Remove(name); err != nil {
		return fmt.Errorf("blob: BLOB_FS_DIR: %w", err)
	}
	return nil
}

// path is where key lives. The key is a UUID, so it cannot name another directory; the check
// still refuses anything but a canonical UUID inside the store's directory.
func (f *FS) path(key uuid.UUID) (dir, file string, err error) {
	name := key.String()
	if key == uuid.Nil || !fsName.MatchString(name) {
		return "", "", fmt.Errorf("blob: invalid key %q", name)
	}
	rel := filepath.Join(name[:2], name)
	if !filepath.IsLocal(rel) {
		return "", "", fmt.Errorf("blob: invalid key %q", name)
	}
	return filepath.Join(f.dir, name[:2]), filepath.Join(f.dir, rel), nil
}

// Put implements Store.
func (f *FS) Put(ctx context.Context, r io.Reader, contentType string) (Object, error) {
	data, err := readLimited(r)
	if err != nil {
		return Object{}, err
	}
	key := uuid.New()
	stored, meta, err := encode(f.env, key, data)
	if err != nil {
		return Object{}, err
	}
	if err := f.write(ctx, key, fsHeader{ContentType: contentType, Meta: meta}, stored); err != nil {
		return Object{}, err
	}
	return Object{Key: key, ContentType: contentType, Size: int64(len(data))}, nil
}

// write puts the object file in place atomically: temp file in the target directory, fsync,
// rename, fsync of the directory.
func (f *FS) write(ctx context.Context, key uuid.UUID, h fsHeader, stored []byte) (err error) {
	dir, file, err := f.path(key)
	if err != nil {
		return err
	}
	hdr, err := json.Marshal(h)
	if err != nil {
		return fmt.Errorf("blob: header: %w", err)
	}
	if len(hdr) > maxFSHeader {
		return errors.New("blob: header too large")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("blob: put: %w", err)
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(file)+".tmp-*")
	if err != nil {
		return fmt.Errorf("blob: put: %w", err)
	}
	tmpName := tmp.Name()
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	var buf bytes.Buffer
	buf.Grow(len(fsMagic) + 4 + len(hdr) + len(stored))
	buf.WriteString(fsMagic)
	_ = binary.Write(&buf, binary.BigEndian, uint32(len(hdr)))
	buf.Write(hdr)
	buf.Write(stored)
	if _, err = tmp.Write(buf.Bytes()); err != nil {
		return fmt.Errorf("blob: put: %w", err)
	}
	if err = tmp.Sync(); err != nil {
		return fmt.Errorf("blob: put: %w", err)
	}
	if err = tmp.Close(); err != nil {
		return fmt.Errorf("blob: put: %w", err)
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = os.Rename(tmpName, file); err != nil {
		return fmt.Errorf("blob: put: %w", err)
	}
	syncDir(dir)
	return nil
}

// syncDir makes a rename in dir durable. Best effort: some filesystems refuse to sync a directory.
func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}

// Get implements Store.
func (f *FS) Get(ctx context.Context, key uuid.UUID) (io.ReadCloser, Object, error) {
	if err := ctx.Err(); err != nil {
		return nil, Object{}, err
	}
	_, file, err := f.path(key)
	if err != nil {
		return nil, Object{}, err
	}
	fh, err := os.Open(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, Object{}, ErrNotFound
	}
	if err != nil {
		return nil, Object{}, fmt.Errorf("blob: get: %w", err)
	}
	defer fh.Close()
	raw, err := io.ReadAll(io.LimitReader(fh, int64(len(fsMagic)+4+maxFSHeader+MaxSize+1024)))
	if err != nil {
		return nil, Object{}, fmt.Errorf("blob: get: %w", err)
	}
	h, stored, err := parseFSObject(raw)
	if err != nil {
		return nil, Object{}, fmt.Errorf("blob: get %s: %w", key, err)
	}
	pt, err := decode(f.env, key, stored, h.Meta)
	if err != nil {
		return nil, Object{}, err
	}
	return nopCloser(pt), Object{Key: key, ContentType: h.ContentType, Size: int64(len(pt))}, nil
}

func parseFSObject(raw []byte) (fsHeader, []byte, error) {
	var h fsHeader
	if len(raw) < len(fsMagic)+4 || string(raw[:len(fsMagic)]) != fsMagic {
		return h, nil, errors.New("not a blob file")
	}
	n := binary.BigEndian.Uint32(raw[len(fsMagic):])
	rest := raw[len(fsMagic)+4:]
	if n > maxFSHeader || int(n) > len(rest) {
		return h, nil, errors.New("blob file header is damaged")
	}
	if err := json.Unmarshal(rest[:n], &h); err != nil {
		return h, nil, errors.New("blob file header is damaged")
	}
	if h.Meta == nil {
		h.Meta = map[string]string{}
	}
	return h, rest[n:], nil
}

// Delete implements Store. Deleting a missing key is not an error (purges are retried).
func (f *FS) Delete(ctx context.Context, key uuid.UUID) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dir, file, err := f.path(key)
	if err != nil {
		return err
	}
	if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("blob: delete: %w", err)
	}
	syncDir(dir)
	return nil
}
