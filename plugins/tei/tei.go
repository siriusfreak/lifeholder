// Package tei is the text-embeddings-inference plugin (X3): the embedding server of the search
// index (POST /embed of a TEI server), registered with the platform's embed registry. EMBED_URL
// sets it up; EMBED_MODEL and EMBED_DIM say what the server serves (the platform's embed.Config).
package tei

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/embed"
)

// TEI defaults, matching the server's own (--max-client-batch-size 32, --max-batch-tokens 16384).
const (
	DefaultMaxBatchSize   = 32
	DefaultMaxBatchTokens = 16384
	defaultAttempts       = 4
)

// TEI calls a text-embeddings-inference server's POST /embed.
type TEI struct {
	baseURL        string
	model          string
	dim            int
	maxBatchSize   int
	maxBatchTokens int
	attempts       int
	backoff        time.Duration
	http           *http.Client
}

// TEIOption configures a TEI client.
type TEIOption func(*TEI)

// WithBatchLimits sets how many inputs and estimated tokens go into one request. TEI rejects a
// request above its --max-client-batch-size with 422 and queues by --max-batch-tokens, so these
// should not exceed the server's flags.
func WithBatchLimits(size, tokens int) TEIOption {
	return func(t *TEI) {
		if size > 0 {
			t.maxBatchSize = size
		}
		if tokens > 0 {
			t.maxBatchTokens = tokens
		}
	}
}

// WithRetry sets the number of attempts per batch and the first backoff (doubling).
func WithRetry(attempts int, backoff time.Duration) TEIOption {
	return func(t *TEI) {
		if attempts > 0 {
			t.attempts = attempts
		}
		t.backoff = backoff
	}
}

// WithHTTPClient replaces the HTTP client.
func WithHTTPClient(c *http.Client) TEIOption { return func(t *TEI) { t.http = c } }

// NewTEI builds a client for baseURL (e.g. http://embeddings:8080). model and dim describe what
// the server serves (EMBED_MODEL and EMBED_DIM, by default BAAI/bge-m3 and 1024); every vector is
// checked against dim so a redeployed server with another model fails loudly.
func NewTEI(baseURL, model string, dim int, opts ...TEIOption) *TEI {
	t := &TEI{
		baseURL:        baseURL,
		model:          model,
		dim:            dim,
		maxBatchSize:   DefaultMaxBatchSize,
		maxBatchTokens: DefaultMaxBatchTokens,
		attempts:       defaultAttempts,
		backoff:        time.Second,
		// CPU TEI on a few cores needs seconds per full batch; a minute leaves room for a queue.
		http: &http.Client{Timeout: 60 * time.Second},
	}
	for _, o := range opts {
		o(t)
	}
	return t
}

// Model is the served model's name.
func (t *TEI) Model() string { return t.model }

// Dim is the vector size.
func (t *TEI) Dim() int { return t.dim }

// EmbedQuery embeds one query; bge-m3 uses no query instruction.
func (t *TEI) EmbedQuery(ctx context.Context, text string) ([]float32, error) {
	vs, err := t.EmbedDocuments(ctx, []string{text})
	if err != nil {
		return nil, err
	}
	return vs[0], nil
}

// EmbedDocuments embeds texts in batches bounded by count and estimated tokens.
func (t *TEI) EmbedDocuments(ctx context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, 0, len(texts))
	for _, batch := range batches(texts, t.maxBatchSize, t.maxBatchTokens) {
		vs, err := t.embedWithRetry(ctx, batch)
		if err != nil {
			return nil, err
		}
		out = append(out, vs...)
	}
	return out, nil
}

// batches splits texts into consecutive groups of at most size inputs and tokens estimated
// tokens; a single text over the token limit forms its own batch (TEI truncates it).
func batches(texts []string, size, tokens int) [][]string {
	var out [][]string
	var cur []string
	curTokens := 0
	for _, s := range texts {
		n := embed.EstimateTokens(s)
		if len(cur) > 0 && (len(cur) >= size || curTokens+n > tokens) {
			out = append(out, cur)
			cur, curTokens = nil, 0
		}
		cur = append(cur, s)
		curTokens += n
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

// transportError is a failed round trip (connection refused while TEI restarts, reset).
type transportError struct{ err error }

func (e *transportError) Error() string { return "tei: " + e.err.Error() }
func (e *transportError) Unwrap() error { return e.err }

// retryable: 429 is TEI's "model is overloaded" (queue full), 5xx and transport errors a restart
// or OOM. A malformed answer or a dimension mismatch will not fix itself.
func retryable(err error) bool {
	var se *embed.StatusError
	if errors.As(err, &se) {
		return se.StatusCode == http.StatusTooManyRequests || se.StatusCode >= 500
	}
	var te *transportError
	return errors.As(err, &te)
}

func (t *TEI) embedWithRetry(ctx context.Context, batch []string) ([][]float32, error) {
	backoff := t.backoff
	var lastErr error
	for attempt := range t.attempts {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(backoff):
			}
			backoff *= 2
		}
		vs, err := t.embed(ctx, batch)
		if err == nil {
			return vs, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		lastErr = err
		if !retryable(err) {
			return nil, err
		}
	}
	return nil, fmt.Errorf("tei: %d attempts: %w", t.attempts, lastErr)
}

type embedRequest struct {
	Inputs    []string `json:"inputs"`
	Truncate  bool     `json:"truncate"`
	Normalize bool     `json:"normalize"`
}

func (t *TEI) embed(ctx context.Context, batch []string) ([][]float32, error) {
	// Normalized vectors make cosine distance a dot product; truncation keeps an over-long chunk
	// from failing the whole batch.
	data, err := json.Marshal(embedRequest{Inputs: batch, Truncate: true, Normalize: true})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.baseURL+"/embed", bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.http.Do(req)
	if err != nil {
		return nil, &transportError{err}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		return nil, &embed.StatusError{StatusCode: resp.StatusCode}
	}
	var vs [][]float32
	if err := json.NewDecoder(resp.Body).Decode(&vs); err != nil {
		return nil, fmt.Errorf("tei: decode: %w", err)
	}
	if len(vs) != len(batch) {
		return nil, fmt.Errorf("tei: %d vectors for %d inputs", len(vs), len(batch))
	}
	for _, v := range vs {
		if len(v) != t.dim {
			return nil, fmt.Errorf("tei: vector has %d dimensions, want %d (is %s still the served model?)", len(v), t.dim, t.model)
		}
	}
	return vs, nil
}
