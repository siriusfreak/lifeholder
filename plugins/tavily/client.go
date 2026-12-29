package tavily

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"golang.org/x/time/rate"
)

// DefaultBaseURL is Tavily's API root.
const DefaultBaseURL = "https://api.tavily.com"

// Op is one outgoing call, as the Guard sees it: exactly what would leave the house.
type Op struct {
	Kind  string   // "search" or "extract"
	Query string   // search only
	URLs  []string // extract only
}

// Guard decides whether an outgoing call may go out. The agent layer implements it: a turn that
// touched private retrieval must get the user's confirmation of the exact query or URL first
// (§9.3), so injected mail text cannot exfiltrate data through a search query.
type Guard interface {
	Check(ctx context.Context, op Op) error
}

// GuardFunc adapts a function to Guard.
type GuardFunc func(ctx context.Context, op Op) error

// Check calls f.
func (f GuardFunc) Check(ctx context.Context, op Op) error { return f(ctx, op) }

// ConfirmationRequiredError is what a Guard returns to ask for confirmation; the agent turns it
// into a confirmation prompt showing Op.
type ConfirmationRequiredError struct{ Op Op }

func (e *ConfirmationRequiredError) Error() string {
	return "tavily: " + e.Op.Kind + " needs the user's confirmation"
}

// SearchRequest is a /search call.
type SearchRequest struct {
	Query      string
	MaxResults int    // 0 means 5
	Depth      string // "basic" (default) or "advanced"
	Topic      string // "general" (default) or "news"
}

// SearchResult is one hit.
type SearchResult struct {
	Title   string  `json:"title"`
	URL     string  `json:"url"`
	Content string  `json:"content"`
	Score   float64 `json:"score"`
}

// ExtractResult is one extracted page, in markdown.
type ExtractResult struct {
	URL        string `json:"url"`
	RawContent string `json:"raw_content"`
}

// ExtractResponse holds the pages Tavily extracted and the URLs it could not.
type ExtractResponse struct {
	Results []ExtractResult
	Failed  []string
}

// Client calls Tavily with a shared rate limit and retries.
type Client struct {
	apiKey   string
	baseURL  string
	http     *http.Client
	limiter  *rate.Limiter
	guard    Guard
	attempts int
	backoff  time.Duration
}

// Option configures a Client.
type Option func(*Client)

// WithBaseURL points the client elsewhere (tests).
func WithBaseURL(u string) Option { return func(c *Client) { c.baseURL = u } }

// WithHTTPClient replaces the HTTP client.
func WithHTTPClient(h *http.Client) Option { return func(c *Client) { c.http = h } }

// WithLimiter replaces the rate limiter (default one call per second, burst 1).
func WithLimiter(l *rate.Limiter) Option { return func(c *Client) { c.limiter = l } }

// WithGuard installs the confirmation hook consulted before every call.
func WithGuard(g Guard) Option { return func(c *Client) { c.guard = g } }

// WithRetry sets attempts per call and the first backoff (doubling).
func WithRetry(attempts int, backoff time.Duration) Option {
	return func(c *Client) {
		if attempts > 0 {
			c.attempts = attempts
		}
		c.backoff = backoff
	}
}

// New builds a client.
func New(apiKey string, opts ...Option) *Client {
	c := &Client{
		apiKey:   apiKey,
		baseURL:  DefaultBaseURL,
		http:     &http.Client{Timeout: 60 * time.Second},
		limiter:  rate.NewLimiter(rate.Every(time.Second), 1),
		attempts: 3,
		backoff:  time.Second,
	}
	for _, o := range opts {
		o(c)
	}
	return c
}

type searchBody struct {
	Query       string `json:"query"`
	SearchDepth string `json:"search_depth"`
	Topic       string `json:"topic,omitempty"`
	MaxResults  int    `json:"max_results"`
}

// Search runs a web search.
func (c *Client) Search(ctx context.Context, req SearchRequest) ([]SearchResult, error) {
	if req.Query == "" {
		return nil, errors.New("tavily: empty query")
	}
	if err := c.check(ctx, Op{Kind: "search", Query: req.Query}); err != nil {
		return nil, err
	}
	body := searchBody{Query: req.Query, SearchDepth: req.Depth, Topic: req.Topic, MaxResults: req.MaxResults}
	if body.SearchDepth == "" {
		body.SearchDepth = "basic"
	}
	if body.MaxResults <= 0 {
		body.MaxResults = 5
	}
	var out struct {
		Results []SearchResult `json:"results"`
	}
	if err := c.post(ctx, "/search", body, &out); err != nil {
		return nil, err
	}
	return out.Results, nil
}

type extractBody struct {
	URLs         []string `json:"urls"`
	ExtractDepth string   `json:"extract_depth"`
	Format       string   `json:"format"`
}

// Extract fetches pages as markdown.
func (c *Client) Extract(ctx context.Context, urls []string) (*ExtractResponse, error) {
	if len(urls) == 0 {
		return nil, errors.New("tavily: no urls")
	}
	if err := c.check(ctx, Op{Kind: "extract", URLs: urls}); err != nil {
		return nil, err
	}
	var out struct {
		Results       []ExtractResult `json:"results"`
		FailedResults []struct {
			URL string `json:"url"`
		} `json:"failed_results"`
	}
	if err := c.post(ctx, "/extract", extractBody{URLs: urls, ExtractDepth: "basic", Format: "markdown"}, &out); err != nil {
		return nil, err
	}
	resp := &ExtractResponse{Results: out.Results}
	for _, f := range out.FailedResults {
		resp.Failed = append(resp.Failed, f.URL)
	}
	return resp, nil
}

func (c *Client) check(ctx context.Context, op Op) error {
	if c.guard == nil {
		return nil
	}
	return c.guard.Check(ctx, op)
}

// StatusError is a non-2xx answer. The body is dropped: it can echo the query.
type StatusError struct{ StatusCode int }

func (e *StatusError) Error() string { return fmt.Sprintf("tavily: HTTP %d", e.StatusCode) }

// post sends one call with rate limiting and retries on 429, 5xx and transport errors. Every
// attempt waits for the limiter: retries must not exceed the plan's rate either.
func (c *Client) post(ctx context.Context, path string, body, out any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	backoff := c.backoff
	var lastErr error
	for attempt := range c.attempts {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(backoff):
			}
			backoff *= 2
		}
		if err := c.limiter.Wait(ctx); err != nil {
			return err
		}
		err := c.do(ctx, path, data, out)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		lastErr = err
		var se *StatusError
		if errors.As(err, &se) && se.StatusCode != http.StatusTooManyRequests && se.StatusCode < 500 {
			return err
		}
	}
	return fmt.Errorf("tavily: %d attempts: %w", c.attempts, lastErr)
}

func (c *Client) do(ctx context.Context, path string, data []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	// The key goes in the header, not the body, so request bodies can be logged by proxies
	// without leaking it.
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("tavily: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		return &StatusError{StatusCode: resp.StatusCode}
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("tavily: decode: %w", err)
	}
	return nil
}
