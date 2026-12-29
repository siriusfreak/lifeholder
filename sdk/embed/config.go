package embed

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// SchemaDim is the vector size the search index stores: chunks.embedding is halfvec(1024)
// (migrations/20261120080000_search_chunks.sql). Another size needs a migration of that column
// and its HNSW index first.
const SchemaDim = 1024

// DefaultModel is the model EMBED_MODEL names by default: multilingual (German, English,
// Russian) and SchemaDim-sized.
const DefaultModel = "BAAI/bge-m3"

// Config is the embedding server's environment.
type Config struct {
	// URL is the text-embeddings-inference server (EMBED_URL); empty = no embeddings, the search
	// is full-text only.
	URL string
	// Model names what the server serves (EMBED_MODEL). The index records it with every vector,
	// so switching models re-embeds instead of mixing vector spaces.
	Model string
	// Dim is the vector size (EMBED_DIM); every answer is checked against it.
	Dim int
}

// LoadConfig reads EMBED_URL, EMBED_MODEL (default DefaultModel) and EMBED_DIM (default
// SchemaDim). A size other than SchemaDim is refused: the index could not store its vectors.
func LoadConfig(getenv func(string) string) (Config, error) {
	env := func(k string) string { return strings.TrimSpace(getenv(k)) }
	c := Config{URL: env("EMBED_URL"), Model: env("EMBED_MODEL"), Dim: SchemaDim}
	if c.Model == "" {
		c.Model = DefaultModel
	}
	if v := env("EMBED_DIM"); v != "" {
		d, err := strconv.Atoi(v)
		if err != nil || d <= 0 {
			return Config{}, fmt.Errorf("EMBED_DIM: not a positive integer: %q", v)
		}
		if d != SchemaDim {
			return Config{}, fmt.Errorf("EMBED_DIM: %d is not supported: the search index stores %d-dimension vectors "+
				"(chunks.embedding halfvec(%d)); pick a %d-dimension model or migrate that column first", d, SchemaDim, SchemaDim, SchemaDim)
		}
		c.Dim = d
	}
	if c.URL != "" {
		if u, err := url.Parse(c.URL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return Config{}, fmt.Errorf("EMBED_URL: must be an http(s) URL")
		}
	}
	return c, nil
}
