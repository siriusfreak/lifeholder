package blob

import (
	"context"
	"io"
	"maps"
	"sync"

	"github.com/google/uuid"
)

// Memory is an in-memory Store for tests. With an Envelope it stores ciphertext exactly like S3
// does, so tests exercise the encryption path too.
type Memory struct {
	mu      sync.Mutex
	env     Envelope
	objects map[uuid.UUID]memObject
}

type memObject struct {
	data        []byte
	contentType string
	meta        map[string]string
}

var _ Store = (*Memory)(nil)

// NewMemory returns an empty store; env may be nil.
func NewMemory(env Envelope) *Memory {
	return &Memory{env: env, objects: map[uuid.UUID]memObject{}}
}

// Put implements Store.
func (m *Memory) Put(ctx context.Context, r io.Reader, contentType string) (Object, error) {
	data, err := readLimited(r)
	if err != nil {
		return Object{}, err
	}
	key := uuid.New()
	stored, meta, err := encode(m.env, key, data)
	if err != nil {
		return Object{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.objects[key] = memObject{data: stored, contentType: contentType, meta: meta}
	return Object{Key: key, ContentType: contentType, Size: int64(len(data))}, nil
}

// Get implements Store.
func (m *Memory) Get(ctx context.Context, key uuid.UUID) (io.ReadCloser, Object, error) {
	m.mu.Lock()
	o, ok := m.objects[key]
	m.mu.Unlock()
	if !ok {
		return nil, Object{}, ErrNotFound
	}
	pt, err := decode(m.env, key, o.data, o.meta)
	if err != nil {
		return nil, Object{}, err
	}
	return nopCloser(pt), Object{Key: key, ContentType: o.contentType, Size: int64(len(pt))}, nil
}

// Delete implements Store. Deleting a missing key is not an error (purges are retried).
func (m *Memory) Delete(ctx context.Context, key uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.objects, key)
	return nil
}

// Raw returns the stored bytes and metadata of key, for tests asserting what reaches storage.
func (m *Memory) Raw(key uuid.UUID) ([]byte, map[string]string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.objects[key]
	return o.data, maps.Clone(o.meta), ok
}

// Len returns the number of stored objects.
func (m *Memory) Len() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.objects)
}
