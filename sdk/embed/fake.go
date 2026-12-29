package embed

import (
	"context"
	"hash/fnv"
	"math"
	"strings"
	"sync/atomic"
	"unicode"
)

// Fake is a deterministic Embedder for tests: a normalized bag of hashed lower-case words. Texts
// sharing words get similar vectors, so retrieval tests can assert ranking without a model.
type Fake struct {
	dim   int
	calls atomic.Int64
}

// NewFake returns a Fake producing dim-sized vectors.
func NewFake(dim int) *Fake { return &Fake{dim: dim} }

// Calls counts EmbedDocuments and EmbedQuery calls.
func (f *Fake) Calls() int { return int(f.calls.Load()) }

// Model names the fake vector space.
func (f *Fake) Model() string { return "fake-bow" }

// Dim is the vector size.
func (f *Fake) Dim() int { return f.dim }

// EmbedDocuments embeds each text.
func (f *Fake) EmbedDocuments(ctx context.Context, texts []string) ([][]float32, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.calls.Add(1)
	out := make([][]float32, len(texts))
	for i, s := range texts {
		out[i] = f.vector(s)
	}
	return out, nil
}

// EmbedQuery embeds a query the same way as a document.
func (f *Fake) EmbedQuery(ctx context.Context, text string) ([]float32, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.calls.Add(1)
	return f.vector(text), nil
}

func (f *Fake) vector(s string) []float32 {
	v := make([]float32, f.dim)
	words := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for _, w := range words {
		h := fnv.New32a()
		_, _ = h.Write([]byte(w))
		v[h.Sum32()%uint32(f.dim)]++
	}
	var norm float64
	for _, x := range v {
		norm += float64(x) * float64(x)
	}
	if norm == 0 {
		return v
	}
	n := float32(math.Sqrt(norm))
	for i := range v {
		v[i] /= n
	}
	return v
}

// Cosine is the cosine similarity of two vectors of equal length; tests use it with Fake.
func Cosine(a, b []float32) float64 {
	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}
