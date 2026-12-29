package ibkr

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/time/rate"

	invest "github.com/siriusfreak/lifeholder/sdk/ports/invest"
)

// IBKR Flex Web Service (banks report §2): SendRequest?t=TOKEN&q=QUERY_ID&v=3 answers a reference
// code; GetStatement?t=TOKEN&q=REF&v=3 answers the statement XML once it is generated (until
// then an error document with a "try again" code). Pacing: 1 request/s, 10/min.
//
// SendRequest also takes fd=YYYYMMDD and td=YYYYMMDD, which override the period saved with the
// query (at most 365 days). lifeholder always asks for explicit ranges, so a query saved as
// "LastBusinessDay" still backfills; such a response holds one FlexStatement per business day.

// DefaultBaseURL is the Flex Web Service host since 2024-10.
const DefaultBaseURL = "https://ndcdyn.interactivebrokers.com/AccountManagement/FlexWebService"

// FlexClient is the client of the Flex Web Service (invest.FlexFetcher).
type FlexClient struct {
	baseURL string
	http    *http.Client
	limiter *rate.Limiter
	// polls and pollWait bound the GetStatement loop of one run; the job retries later after that.
	polls    int
	pollWait func(attempt int) time.Duration
	sleep    func(ctx context.Context, d time.Duration) error
}

// FlexOption adjusts a FlexClient (tests).
type FlexOption func(*FlexClient)

// WithFlexPolling sets the GetStatement attempts and the wait before each retry.
func WithFlexPolling(polls int, wait func(attempt int) time.Duration) FlexOption {
	return func(c *FlexClient) { c.polls, c.pollWait = polls, wait }
}

// NewFlexClient builds the client; baseURL "" means DefaultBaseURL.
func NewFlexClient(baseURL string, hc *http.Client, opts ...FlexOption) *FlexClient {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	c := &FlexClient{
		baseURL: strings.TrimRight(baseURL, "/"), http: hc,
		// 1 request/s and 10/min: a burst of 1 refilled every 6 s keeps both.
		limiter: rate.NewLimiter(rate.Every(6*time.Second), 1),
		// A year of daily statements takes IBKR ~25 s and sometimes minutes: up to ~3 minutes
		// of polls (5, 10, ..., 30, 30, ... s) before the job gives the attempt up.
		polls:    10,
		pollWait: func(attempt int) time.Duration { return time.Duration(min(5*attempt, 30)) * time.Second },
		sleep:    sleepCtx,
	}
	for _, o := range opts {
		o(c)
	}
	return c
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Fetch implements invest.FlexFetcher: SendRequest, then GetStatement until ready or out of polls.
func (c *FlexClient) Fetch(ctx context.Context, token, queryID string, r invest.FlexRange) ([]byte, error) {
	extra := url.Values{}
	if !r.IsZero() {
		if r.To.Before(r.From) || r.Days() > invest.MaxFlexRangeDays {
			return nil, fmt.Errorf("ibkr flex: range of %d days: %w", r.Days(), invest.ErrInvalid)
		}
		extra.Set("fd", r.From.Format("20060102"))
		extra.Set("td", r.To.Format("20060102"))
	}
	ref, err := c.send(ctx, token, queryID, extra)
	if err != nil {
		return nil, err
	}
	for attempt := 1; ; attempt++ {
		body, err := c.get(ctx, "GetStatement", token, ref, nil)
		if err != nil {
			return nil, err
		}
		ferr := flexErrorIn(body)
		if ferr != nil {
			ferr.Op = "GetStatement"
		}
		if ferr == nil {
			return body, nil
		}
		if !ferr.Pending() {
			return nil, ferr
		}
		if attempt >= c.polls {
			return nil, fmt.Errorf("%w (code %s)", invest.ErrFlexPending, ferr.Code)
		}
		if err := c.sleep(ctx, c.pollWait(attempt)); err != nil {
			return nil, err
		}
	}
}

// sendAttempts bounds the SendRequest tries of one Fetch when IBKR asks to retry later (1018 too
// many requests, 1009 heavy load, ...).
const sendAttempts = 4

// send issues SendRequest and returns the reference code, retrying "try again later" answers.
func (c *FlexClient) send(ctx context.Context, token, queryID string, extra url.Values) (string, error) {
	for attempt := 1; ; attempt++ {
		body, err := c.get(ctx, "SendRequest", token, queryID, extra)
		if err != nil {
			return "", err
		}
		var sr struct {
			XMLName       xml.Name `xml:"FlexStatementResponse"`
			Status        string   `xml:"Status"`
			ReferenceCode string   `xml:"ReferenceCode"`
			ErrorCode     string   `xml:"ErrorCode"`
			ErrorMessage  string   `xml:"ErrorMessage"`
		}
		if err := xml.Unmarshal(body, &sr); err != nil {
			return "", fmt.Errorf("ibkr flex: SendRequest answer is not a FlexStatementResponse: %w", err)
		}
		if strings.EqualFold(sr.Status, "Success") && sr.ReferenceCode != "" {
			return sr.ReferenceCode, nil
		}
		ferr := &invest.FlexError{Op: "SendRequest", Code: sr.ErrorCode, Message: sr.ErrorMessage}
		if !ferr.Pending() || attempt >= sendAttempts {
			return "", ferr
		}
		if err := c.sleep(ctx, c.pollWait(attempt)); err != nil {
			return "", err
		}
	}
}

// flexErrorIn returns the error document in body, or nil when body is a statement.
func flexErrorIn(body []byte) *invest.FlexError {
	if !bytes.Contains(body[:min(len(body), 512)], []byte("FlexStatementResponse")) {
		return nil
	}
	var r struct {
		Status       string `xml:"Status"`
		ErrorCode    string `xml:"ErrorCode"`
		ErrorMessage string `xml:"ErrorMessage"`
	}
	if err := xml.Unmarshal(body, &r); err != nil {
		return &invest.FlexError{Code: "unreadable"}
	}
	return &invest.FlexError{Code: r.ErrorCode, Message: r.ErrorMessage}
}

func (c *FlexClient) get(ctx context.Context, op, token, q string, extra url.Values) ([]byte, error) {
	if err := c.limiter.Wait(ctx); err != nil {
		return nil, err
	}
	params := url.Values{"t": {token}, "q": {q}, "v": {"3"}}
	for k, v := range extra {
		params[k] = v
	}
	u := c.baseURL + "/" + op + "?" + params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		// The parse error quotes the URL, which carries the token: name the operation only.
		return nil, fmt.Errorf("ibkr flex: %s: invalid service URL", op)
	}
	// IBKR rejects requests without a User-Agent.
	req.Header.Set("User-Agent", "lifeholder/1")
	resp, err := c.http.Do(req)
	if err != nil {
		// The URL carries the token: never let it reach an error message or a log.
		var uerr *url.Error
		if errors.As(err, &uerr) {
			return nil, fmt.Errorf("ibkr flex: %s: %w", op, uerr.Err)
		}
		return nil, fmt.Errorf("ibkr flex: %s failed", op)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, fmt.Errorf("ibkr flex: %s: read: %w", op, err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ibkr flex: %s: HTTP %d", op, resp.StatusCode)
	}
	return body, nil
}
