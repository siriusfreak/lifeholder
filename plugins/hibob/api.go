package hibob

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/netguard"
	"github.com/siriusfreak/lifeholder/sdk/ports/calendar"
)

// HiBob's time-off log through the person's own HiBob session (ARCHITECTURE.md §9.73, roadmap X8):
// for the session's policy type, Holiday and Sick, GET
// /api/timeoff/employees/{id}/cycles-log/policy-types/{type} and older pages with
// ?forDate=<showMoreDate>. Its daysRequested rows become Leave rows with the export's ref scheme
// (calendar.HiBobRef: policy, dates, part of day; half first/last days split the same way), which
// the calendar stores under origin file, so the export and this read upsert onto each other and
// never count a day twice. The session (where, whose, with which headers) comes from a session
// adapter of another unit (calendar.TimeOffSession answering calendar.APISession with provider
// hibob); this plugin never sees how it was obtained and keeps nothing of it.

// HiBob read limits.
const (
	hibobMaxPagesPerType = 12
	hibobMaxPages        = 30
	hibobMaxPageBytes    = 4 << 20
	hibobPageTimeout     = 20 * time.Second
	hibobSyncTimeout     = 90 * time.Second
	hibobLookback        = 3 // years
)

// hibobError is a failed sync: a fixed code (calendar.HiBob*), never anything from the request or
// the response.
func hibobError(code string) error { return &calendar.HiBobError{Code: code} }

// hibobCycles is the part of a cycles-log response the sync reads.
type hibobCycles struct {
	TypeData struct {
		Name        string `json:"name"`
		DisplayName string `json:"displayName"`
		Unit        string `json:"unit"`
	} `json:"typeData"`
	Cycles []struct {
		Range struct {
			From string `json:"from"`
			To   string `json:"to"`
		} `json:"range"`
		MetricsContent []struct {
			MetricType string         `json:"metricType"`
			MetricRows []hibobRequest `json:"metricRows"`
		} `json:"metricsContent"`
	} `json:"cycles"`
	ShowMoreDate *string `json:"showMoreDate"`
}

// hibobRequest is one daysRequested row.
type hibobRequest struct {
	RequestID     json.RawMessage `json:"requestId"`
	Status        string          `json:"status"`
	RequestPeriod string          `json:"requestPeriod"`
	Duration      string          `json:"duration"`
	// CycleFrom / CycleTo are the ISO range of the cycle the request was listed in (set by the
	// fetch; it checks the display dates).
	CycleFrom, CycleTo string `json:"-"`
}

// hibobPolicyRequests are the requests of one policy type, deduplicated by request id.
type hibobPolicyRequests struct {
	Name, DisplayName, Unit string
	Requests                []hibobRequest
}

var (
	hibobDayRe   = regexp.MustCompile(`(\d{1,2})/(\d{1,2})/(\d{4})(?:\s*\(([^)]*)\))?`)
	hibobISORe   = regexp.MustCompile(`(\d{4})-(\d{2})-(\d{2})(?:\s*\(([^)]*)\))?`)
	hibobAmount  = regexp.MustCompile(`^\s*([0-9]+(?:[.,][0-9]+)?)\s*(\p{L}*)`)
	hibobGoneRe  = regexp.MustCompile(`(?i)^(cancel+ed|declined|rejected|withdrawn|deleted)$`)
	hibobOKRe    = regexp.MustCompile(`(?i)^approved$`)
	hibobHTMLish = regexp.MustCompile(`(?i)(<html|<!doctype|challenge-platform|cf-chl|just a moment)`)
)

// hibobPeriod reads a requestPeriod: «dd/mm/yyyy–dd/mm/yyyy» (EN DASH or hyphen), a single day, each
// with an optional part of day «(morning)» / «(afternoon)». startHalf / endHalf say whether the first
// / last day is half a day.
func hibobPeriod(s string) (from, to time.Time, startHalf, endHalf bool, ok bool) {
	return hibobPeriodAs(s, false)
}

// hibobPeriodAs is hibobPeriod with the numeric dates read month first (mm/dd/yyyy: HiBob shows dates
// in the person's date format) when monthFirst.
func hibobPeriodAs(s string, monthFirst bool) (from, to time.Time, startHalf, endHalf bool, ok bool) {
	ms := hibobDayRe.FindAllStringSubmatch(s, 3)
	order := [3]int{3, 2, 1}
	if monthFirst {
		order = [3]int{3, 1, 2}
	}
	if len(ms) == 0 {
		ms = hibobISORe.FindAllStringSubmatch(s, 3)
		order = [3]int{1, 2, 3}
	}
	if len(ms) == 0 || len(ms) > 2 {
		return time.Time{}, time.Time{}, false, false, false
	}
	day := func(m []string) (time.Time, bool, bool) {
		y, _ := strconv.Atoi(m[order[0]])
		mo, _ := strconv.Atoi(m[order[1]])
		d, _ := strconv.Atoi(m[order[2]])
		t := calendar.Date(y, time.Month(mo), d)
		return t, mo >= 1 && mo <= 12 && t.Day() == d && y >= 2000 && y <= 2100, m[4] != "" && calendar.IsHalfDayPortion(m[4])
	}
	f, ok1, h1 := day(ms[0])
	if !ok1 {
		return time.Time{}, time.Time{}, false, false, false
	}
	if len(ms) == 1 {
		// A half-day suffix after the only date («(afternoon)» outside the match) counts too.
		return f, f, h1 || calendar.IsHalfDayPortion(s[len(ms[0][0]):]), false, true
	}
	t, ok2, h2 := day(ms[1])
	if !ok2 || t.Before(f) {
		return time.Time{}, time.Time{}, false, false, false
	}
	if t.Equal(f) {
		return f, f, h1 || h2, false, true
	}
	return f, t, h1, h2, true
}

// hibobAmountOf reads a duration «3 days», «0.5 days», «4 hours»: the number and whether it is in
// hours.
func hibobAmountOf(s, unit string) (float64, bool, bool) {
	m := hibobAmount.FindStringSubmatch(s)
	if m == nil {
		return 0, false, false
	}
	n, err := strconv.ParseFloat(strings.Replace(m[1], ",", ".", 1), 64)
	if err != nil {
		return 0, false, false
	}
	u := strings.ToLower(m[2] + " " + unit)
	return n, strings.Contains(u, "hour") || strings.Contains(u, "stunde"), true
}

// hibobMonthFirst says whether the requests' numeric dates are month first: some request reads only
// as mm/dd/yyyy (a first number above 12) and none only as dd/mm/yyyy.
func hibobMonthFirst(policies []hibobPolicyRequests) bool {
	us, eu := false, false
	for _, p := range policies {
		for _, r := range p.Requests {
			_, _, _, _, d := hibobPeriodAs(r.RequestPeriod, false)
			_, _, _, _, m := hibobPeriodAs(r.RequestPeriod, true)
			us, eu = us || m && !d, eu || d && !m
		}
	}
	return us && !eu
}

// hibobPeriodFits checks the read dates against what else the row says: they overlap the cycle the
// request was listed in, and a duration in days fits the calendar span (HiBob counts work days).
func hibobPeriodFits(r hibobRequest, from, to time.Time, amount float64, hours, amountOK bool) bool {
	cf, err1 := time.Parse(time.DateOnly, strings.TrimSpace(r.CycleFrom))
	ct, err2 := time.Parse(time.DateOnly, strings.TrimSpace(r.CycleTo))
	if err1 == nil && err2 == nil && (to.Before(calendar.Date(cf.Year(), cf.Month(), cf.Day())) || from.After(calendar.Date(ct.Year(), ct.Month(), ct.Day()))) {
		return false
	}
	if amountOK && !hours && amount > 0 {
		span := to.Sub(from).Hours()/24 + 1
		need := float64(int(amount + 0.999))
		if amount > span || span > 2*need+5 {
			return false
		}
	}
	return true
}

// HiBobLeaves is what the requests of the read policy types amount to.
type HiBobLeaves struct {
	Leaves []calendar.Leave
	// Alias holds, per Leaves ref, the same row keyed by the policy's name when the primary key is
	// its display name: an export naming the policy the other way wrote that ref, and the sync
	// upserts onto whichever is stored.
	Alias map[string]calendar.Leave
	// Gone are refs of cancelled or declined requests (an earlier import's row goes), never one an
	// approved request also has. Requests counts distinct requests, Skipped those neither imported
	// nor removing anything (pending, zero days, unreadable, public holiday).
	Gone              []string
	Requests, Skipped int
}

// hibobLeaves maps the requests to Leave rows. Refs are calendar.HiBobRef's (the export's), keyed by the
// policy's display name (what the export shows), with the name as an alias; kind and label follow
// the same string, so either path writes the same row. A request with a half first or last day
// becomes a full-day range plus half-day rows (refs derived from the request's). Numeric dates are
// read in the account's date format (hibobMonthFirst) and checked against the cycle and the
// duration; a request no reading fits is skipped.
func hibobLeaves(policies []hibobPolicyRequests) HiBobLeaves {
	out := HiBobLeaves{Alias: map[string]calendar.Leave{}}
	approved := map[string]bool{}
	var gone []string
	monthFirst := hibobMonthFirst(policies)
	for _, p := range policies {
		primary := p.DisplayName
		if strings.TrimSpace(primary) == "" {
			primary = p.Name
		}
		names := []string{primary}
		if p.Name != "" && calendar.HiBobPolicyKey(p.Name) != calendar.HiBobPolicyKey(primary) {
			names = append(names, p.Name)
		}
		for _, r := range p.Requests {
			out.Requests++
			amount, hours, amountOK := hibobAmountOf(r.Duration, p.Unit)
			var from, to time.Time
			var sh, eh, ok bool
			for _, mf := range []bool{monthFirst, !monthFirst} {
				f, t, h1, h2, parsed := hibobPeriodAs(r.RequestPeriod, mf)
				if parsed && t.Sub(f) <= 400*24*time.Hour && hibobPeriodFits(r, f, t, amount, hours, amountOK) {
					from, to, sh, eh, ok = f, t, h1, h2, true
					break
				}
			}
			if !ok {
				out.Skipped++
				continue
			}
			if from.Equal(to) && amountOK && amount > 0 && (amount <= 0.5 && !hours || hours && amount <= 4) {
				sh = true
			}
			variants := make([][]calendar.Leave, 0, len(names))
			kindOK := true
			for i, name := range names {
				kind, kOK := calendar.HiBobKind(name)
				if i == 0 {
					kindOK = kOK
				} else if !kOK {
					break
				}
				ref := calendar.HiBobRef(name, from, to, sh || eh, r.RequestPeriod)
				variants = append(variants, calendar.SplitHalfDays(calendar.Leave{Ref: ref, Kind: kind, From: from, To: to, Label: truncate(name, 120)}, sh, eh))
			}
			status := strings.TrimSpace(r.Status)
			switch {
			case hibobGoneRe.MatchString(status):
				out.Skipped++
				for _, rows := range variants {
					for _, l := range rows {
						gone = append(gone, l.Ref)
					}
				}
			case !hibobOKRe.MatchString(status), !kindOK, amountOK && amount == 0:
				out.Skipped++
			default:
				for i, l := range variants[0] {
					if approved[l.Ref] {
						continue
					}
					approved[l.Ref] = true
					out.Leaves = append(out.Leaves, l)
					if len(variants) > 1 {
						a := variants[1][i]
						approved[a.Ref] = true
						out.Alias[l.Ref] = a
					}
				}
			}
		}
	}
	seen := map[string]bool{}
	for _, r := range gone {
		if !approved[r] && !seen[r] {
			seen[r] = true
			out.Gone = append(out.Gone, r)
		}
	}
	return out
}

// DefaultAPIHost is the host a session may name unless HIBOB_API_HOSTS says otherwise.
const DefaultAPIHost = "app.hibob.com"

// Config configures the reader.
type Config struct {
	// APIHosts are the hosts a session may name (exact match); default DefaultAPIHost. AllowHTTP
	// is for tests only.
	APIHosts  []string
	AllowHTTP bool
	// HTTP reads the time-off log; its transport must dial public addresses only (the plugin's
	// client); nil = a netguard client. Each page has its own timeout and no redirect is followed
	// (a signed-out session redirects to the login page).
	HTTP *http.Client
}

// Reader reads HiBob's time-off log through a session: calendar.TimeOffSource.ReadAPI.
type Reader struct{ cfg Config }

// NewReader returns the reader.
func NewReader(cfg Config) *Reader {
	if len(cfg.APIHosts) == 0 {
		cfg.APIHosts = []string{DefaultAPIHost}
	}
	return &Reader{cfg: cfg}
}

// APIHosts are the hosts a session may name.
func (r *Reader) APIHosts() []string { return slices.Clone(r.cfg.APIHosts) }

// session is what one read needs of the credentials.
type session struct {
	base, employeeID, policyType string
	header                       http.Header
}

// allowed checks the session's base against the configured hosts: https (http only in tests), a
// listed host, no port but 443, no path or credentials.
func (r *Reader) allowed(base string) bool {
	u, err := url.Parse(base)
	if err != nil || u.User != nil || u.Path != "" && u.Path != "/" || u.RawQuery != "" {
		return false
	}
	if u.Scheme != "https" && !(r.cfg.AllowHTTP && u.Scheme == "http") {
		return false
	}
	if p := u.Port(); p != "" && p != "443" && !r.cfg.AllowHTTP {
		return false
	}
	return slices.ContainsFunc(r.cfg.APIHosts, func(h string) bool { return strings.EqualFold(strings.TrimSpace(h), u.Hostname()) })
}

// Read implements calendar.TimeOffSource.ReadAPI: the session's policy type, Holiday and Sick, back
// hibobLookback years from now. A session for another host than APIHosts is blocked_address.
func (r *Reader) Read(ctx context.Context, cred calendar.TimeOffCredentials, now time.Time) (calendar.TimeOffSync, error) {
	if cred.Provider != ID || !r.allowed(cred.Base) || !employeeIDRe.MatchString(cred.Account) {
		return calendar.TimeOffSync{}, hibobError(calendar.HiBobBlocked)
	}
	sess := session{base: strings.TrimRight(cred.Base, "/"), employeeID: cred.Account, policyType: cred.Scope, header: cred.Header}
	policies, pages, err := r.fetchHiBobTimeOff(ctx, sess, now)
	if err != nil {
		return calendar.TimeOffSync{}, err
	}
	hl := hibobLeaves(policies)
	out := calendar.TimeOffSync{Leaves: hl.Leaves, Alias: hl.Alias, Gone: hl.Gone, Pages: pages, Requests: hl.Requests,
		Skipped: hl.Skipped, Policies: make([]string, 0, len(policies))}
	for _, p := range policies {
		out.Policies = append(out.Policies, truncate(p.Name, 80))
	}
	return out, nil
}

// employeeIDRe is a HiBob employee id.
var employeeIDRe = regexp.MustCompile(`^[0-9A-Za-z_-]{1,64}$`)

// truncate cuts s to at most n runes.
func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// fetchHiBobTimeOff reads the cycles log of the pasted policy type, Holiday and Sick (a type the
// company does not have is a 404 and skipped), each back to hibobLookback years.
func (r *Reader) fetchHiBobTimeOff(ctx context.Context, sess session, now time.Time) ([]hibobPolicyRequests, int, error) {
	ctx, cancel := context.WithTimeout(ctx, hibobSyncTimeout)
	defer cancel()
	client := &http.Client{Timeout: hibobPageTimeout, Transport: netguard.Transport()}
	if r.cfg.HTTP != nil {
		c := *r.cfg.HTTP
		client = &c
		client.Timeout = hibobPageTimeout
	}
	// No redirects: a signed-out session redirects to the login page.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	var types []string
	for _, t := range []string{sess.policyType, "Holiday", "Sick"} {
		if t != "" && !slices.ContainsFunc(types, func(x string) bool { return strings.EqualFold(x, t) }) {
			types = append(types, t)
		}
	}
	cutoff := now.AddDate(-hibobLookback, 0, 0).Format(time.DateOnly)
	var out []hibobPolicyRequests
	pages := 0
	for _, typ := range types {
		pr := hibobPolicyRequests{Name: typ}
		seenReq, seenCycle, seenDate := map[string]bool{}, map[string]bool{}, map[string]bool{}
		forDate, found := "", false
		for n := 0; n < hibobMaxPagesPerType && pages < hibobMaxPages; n++ {
			page, status, err := r.hibobPage(ctx, client, sess, typ, forDate)
			if err != nil {
				return nil, pages, err
			}
			if status == http.StatusNotFound {
				break
			}
			pages++
			found = true
			if page.TypeData.Name != "" {
				pr.Name = page.TypeData.Name
			}
			pr.DisplayName, pr.Unit = page.TypeData.DisplayName, page.TypeData.Unit
			newCycle := false
			for _, c := range page.Cycles {
				key := c.Range.From + "|" + c.Range.To
				if !seenCycle[key] {
					seenCycle[key], newCycle = true, true
				}
				for _, m := range c.MetricsContent {
					if m.MetricType != "daysRequested" {
						continue
					}
					for _, r := range m.MetricRows {
						id := strings.Trim(string(bytes.TrimSpace(r.RequestID)), `"`)
						if id == "" || id == "null" {
							id = "period:" + r.RequestPeriod + "|" + r.Status
						}
						if seenReq[id] {
							continue
						}
						seenReq[id] = true
						r.CycleFrom, r.CycleTo = c.Range.From, c.Range.To
						pr.Requests = append(pr.Requests, r)
					}
				}
			}
			if page.ShowMoreDate == nil || !newCycle {
				break
			}
			next := strings.TrimSpace(*page.ShowMoreDate)
			if _, err := time.Parse(time.DateOnly, next); err != nil || seenDate[next] || next < cutoff {
				break
			}
			seenDate[next], forDate = true, next
		}
		if found {
			out = append(out, pr)
		}
	}
	if len(out) == 0 {
		return nil, pages, hibobError(calendar.HiBobNoPolicies)
	}
	return out, pages, nil
}

// hibobPage GETs one cycles-log page. A 404 returns its status and no error (the type does not
// exist); 401/403, a redirect, a Cloudflare challenge or an HTML page is an expired session.
func (r *Reader) hibobPage(ctx context.Context, client *http.Client, sess session, typ, forDate string) (hibobCycles, int, error) {
	u := sess.base + "/api/timeoff/employees/" + url.PathEscape(sess.employeeID) + "/cycles-log/policy-types/" + url.PathEscape(typ)
	if forDate != "" {
		u += "?forDate=" + url.QueryEscape(forDate)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return hibobCycles{}, 0, hibobError(calendar.HiBobBadResponse)
	}
	for k, vs := range sess.header {
		req.Header[http.CanonicalHeaderKey(k)] = slices.Clone(vs)
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", "Mozilla/5.0")
	}
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Referer", sess.base+"/time-off/my-time-off")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	resp, err := client.Do(req)
	if err != nil {
		switch {
		case errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) || isTimeout(err):
			return hibobCycles{}, 0, hibobError(calendar.HiBobTimeout)
		case errors.Is(err, netguard.ErrBlocked):
			return hibobCycles{}, 0, hibobError(calendar.HiBobBlocked)
		}
		return hibobCycles{}, 0, hibobError(calendar.HiBobUnreachable)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, hibobMaxPageBytes+1))
	if err != nil {
		return hibobCycles{}, 0, hibobError(calendar.HiBobUnreachable)
	}
	if len(body) > hibobMaxPageBytes {
		return hibobCycles{}, 0, hibobError(calendar.HiBobTooLarge)
	}
	ct, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	challenge := resp.Header.Get("Cf-Mitigated") != "" || ct == "text/html" || hibobHTMLish.Match(body[:min(len(body), 4096)])
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden,
		resp.StatusCode >= 300 && resp.StatusCode < 400, challenge && resp.StatusCode != http.StatusNotFound:
		return hibobCycles{}, resp.StatusCode, hibobError(calendar.HiBobSessionExpired)
	case resp.StatusCode == http.StatusNotFound:
		return hibobCycles{}, resp.StatusCode, nil
	case resp.StatusCode == http.StatusTooManyRequests:
		return hibobCycles{}, resp.StatusCode, hibobError(calendar.HiBobThrottled)
	case resp.StatusCode != http.StatusOK:
		return hibobCycles{}, resp.StatusCode, hibobError(calendar.HiBobUnreachable)
	}
	var page hibobCycles
	if err := json.Unmarshal(body, &page); err != nil {
		return hibobCycles{}, resp.StatusCode, hibobError(calendar.HiBobBadResponse)
	}
	return page, resp.StatusCode, nil
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}
