package embed

import "context"

// Embedder turns text into vectors. Model and Dim identify the vector space; the index stores
// them so a model change is detected instead of silently mixing spaces.
type Embedder interface {
	Model() string
	Dim() int
	// EmbedDocuments embeds passages, one vector per input, in input order.
	EmbedDocuments(ctx context.Context, texts []string) ([][]float32, error)
	// EmbedQuery embeds a search query. bge-m3 needs no query prefix, but models that do (Qwen3,
	// e5) add it here, which is why queries and documents have separate methods.
	EmbedQuery(ctx context.Context, text string) ([]float32, error)
}

// EstimateTokens is a cheap upper-bound guess of a text's token count for batching: about three
// bytes per token for Latin and Cyrillic text under XLM-R-style tokenizers (Cyrillic is two bytes
// per rune and tokenizes denser than English, so bytes overestimate rather than under).
func EstimateTokens(s string) int {
	return len(s)/3 + 1
}
