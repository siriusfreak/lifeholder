package calendar

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Time-off sources (roadmap X8, ADR 0001 §4): the integrations that tell the workday log about a
// person's time off contribute a TimeOffSource to the calendar's extension point (the composition
// root's Bind, UseTimeOffSources). The calendar keeps what is common to all of them: the person's
// feed URL (sealed), the uploaded export, the pasted-session sync's rate limit, the rows in
// workday_evidence and the log they rewrite. A source brings only its readers: a calendar feed's
// body, an export file, an HR system's API behind a parsed session. Its Source key is what its
// rows store in workday_evidence.source (the workday_evidence.source vocabulary).
//
// Without any source the feed answers not_configured, the export import and the session sync
// answer not_configured (ErrSourceOff), and mail evidence works as before.

// DefaultFileSource is the source an export import names when the request names none (the HiBob
// export of the workday page).
const DefaultFileSource = "hibob"

// UseTimeOffSources adds the sources plugins contributed (the composition root's Bind, before the
// module starts), after those of EvidenceDeps. A name contributed twice is a wiring bug.
func (s *Service) UseTimeOffSources(srcs ...TimeOffSource) error {
	for _, src := range srcs {
		if strings.TrimSpace(src.Name) == "" || src.Source == "" {
			return errors.New("calendar: a time-off source needs a name and a source key")
		}
		if _, dup := s.timeOffSource(src.Name); dup {
			return fmt.Errorf("calendar: time-off source %q contributed twice", src.Name)
		}
		s.evidence.Sources = append(s.evidence.Sources, src)
	}
	return nil
}

// timeOffSource is the source named name.
func (s *Service) timeOffSource(name string) (TimeOffSource, bool) {
	for _, src := range s.evidence.Sources {
		if src.Name == name {
			return src, true
		}
	}
	return TimeOffSource{}, false
}

// feedHosts are the hosts a feed URL may name: EvidenceDeps.FeedHosts and every source's.
func (s *Service) feedHosts() []string {
	out := append([]string(nil), s.evidence.FeedHosts...)
	for _, src := range s.evidence.Sources {
		if src.ParseFeed != nil {
			out = append(out, src.FeedHosts...)
		}
	}
	return out
}

// hostUnder reports whether host is h or a subdomain of it.
func hostUnder(host, h string) bool {
	host, h = strings.ToLower(host), strings.ToLower(strings.TrimSpace(h))
	return h != "" && (host == h || strings.HasSuffix(host, "."+h))
}

// feedSource is the source that reads a feed on host: the first whose FeedHosts list it, else the
// first with a feed reader and no hosts of its own (EvidenceDeps.FeedHosts are any source's).
func (s *Service) feedSource(host string) (TimeOffSource, bool) {
	var fallback *TimeOffSource
	for i, src := range s.evidence.Sources {
		if src.ParseFeed == nil {
			continue
		}
		for _, h := range src.FeedHosts {
			if hostUnder(host, h) {
				return src, true
			}
		}
		if fallback == nil && len(src.FeedHosts) == 0 {
			fallback = &s.evidence.Sources[i]
		}
	}
	if fallback == nil {
		for i, src := range s.evidence.Sources {
			if src.ParseFeed != nil {
				fallback = &s.evidence.Sources[i]
				break
			}
		}
	}
	if fallback == nil {
		return TimeOffSource{}, false
	}
	return *fallback, true
}

// fileSource is the source an export import names ("" = DefaultFileSource).
func (s *Service) fileSource(name string) (TimeOffSource, error) {
	if strings.TrimSpace(name) == "" {
		name = DefaultFileSource
	}
	src, ok := s.timeOffSource(name)
	if !ok || src.ParseFile == nil {
		return TimeOffSource{}, ErrSourceOff
	}
	return src, nil
}

// FileSources are the names of the sources that read an export, in order.
func (s *Service) FileSources() []string {
	var out []string
	for _, src := range s.evidence.Sources {
		if src.ParseFile != nil {
			out = append(out, src.Name)
		}
	}
	return out
}

// Uploads takes the files members sent to the generic upload endpoint (POST /api/uploads, ADR 0001
// §9) by their token: once, only for the member who uploaded.
type Uploads interface {
	Take(ctx context.Context, sc scope.Scope, token string) (filename string, data []byte, err error)
}

// ImportTimeOffUpload imports a file of the generic upload endpoint with the named source's export
// reader ("" = DefaultFileSource), as ImportTimeOffFile does a posted file.
func (s *Service) ImportTimeOffUpload(ctx context.Context, sc scope.Scope, source, token string) (ImportResult, error) {
	if s.evidence.Uploads == nil {
		return ImportResult{}, ErrUploadsOff
	}
	if _, err := s.fileSource(source); err != nil {
		return ImportResult{}, err
	}
	name, data, err := s.evidence.Uploads.Take(ctx, sc, token)
	if err != nil {
		return ImportResult{}, ErrNotFound
	}
	return s.ImportTimeOffFile(ctx, sc, source, name, data)
}
