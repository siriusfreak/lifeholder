package shipments

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/siriusfreak/lifeholder/sdk/catalog"
)

// The carriers' number formats, the sender domains that speak for them, the tracking-number labels
// of mails and the carriers' tracking pages are the country pack's (ADR 0004 §3,
// packs/<id>/data/shipments): they take no household, so they are the installation's pack's (one
// country per installation, owner decision 2), bound at the start by UseCatalogs. Without a pack no
// number is recognised in a mail and the user names the carrier.
//
//   - shipments.numbers: the published or widely observed number formats, in order (among
//     ambiguous formats the more common carrier for that length comes first). unique formats
//     belong to exactly one carrier; in_text formats identify themselves and are found anywhere
//     in a mail; the others (plain digits) only after a label, ranked by order and the sender.
//   - shipments.senders: mail sender domains (key) and the carrier they speak for. Shops are not
//     senders: an Amazon or Zalando mail usually carries another carrier's number.
//   - shipments.labels: the labels before a tracking number in a mail (label: one group, the number).
//   - shipments.links: each carrier's tracking page; url with {number}, escaped as a query value
//     or, with escape: path, as a path segment; its source is the page.
var (
	numbersKind = catalog.Kind[numbersFile, *numbersFile]{ID: "shipments.numbers", Schema: 1, UniqueKeys: true,
		Check: checkNumbers}
	sendersKind = catalog.Kind[sendersFile, *sendersFile]{ID: "shipments.senders", Schema: 1, UniqueKeys: true,
		Check: checkSenders}
	labelsKind = catalog.Kind[labelsFile, *labelsFile]{ID: "shipments.labels", Schema: 1, UniqueKeys: true,
		Check: checkLabels}
	linksKind = catalog.Kind[linksFile, *linksFile]{ID: "shipments.links", Schema: 1, UniqueKeys: true,
		RequireSource: true, Check: checkLinks}
)

func init() {
	catalog.Declare(numbersKind)
	catalog.Declare(sendersKind)
	catalog.Declare(labelsKind)
	catalog.Declare(linksKind)
	UseNumberDetector(Detect)
	UseTrackingLinks(trackingURL)
}

type numberEntry struct {
	catalog.Entry `yaml:",inline"`
	Carrier       CarrierID `yaml:"carrier"`
	Pattern       string    `yaml:"pattern"`
	Unique        bool      `yaml:"unique,omitempty"`
	InText        bool      `yaml:"in_text,omitempty"`
}

type numbersFile = catalog.File[numberEntry, *numberEntry]

type senderEntry struct {
	catalog.Entry `yaml:",inline"`
	Carrier       CarrierID `yaml:"carrier"`
}

type sendersFile = catalog.File[senderEntry, *senderEntry]

type labelEntry struct {
	catalog.Entry `yaml:",inline"`
	Label         string `yaml:"label"`
}

type labelsFile = catalog.File[labelEntry, *labelEntry]

type linkEntry struct {
	catalog.Entry `yaml:",inline"`
	URL           string `yaml:"url"`
	Escape        string `yaml:"escape,omitempty"`
}

type linksFile = catalog.File[linkEntry, *linkEntry]

func checkCarrier(c CarrierID) error {
	if !c.Valid() || c == OtherCarrier {
		return fmt.Errorf("carrier %q is not one of %v", c, AllCarriers[:len(AllCarriers)-1])
	}
	return nil
}

func checkNumbers(f *numbersFile) error {
	var errs []error
	for _, e := range f.Entries {
		_, err := regexp.Compile(e.Pattern)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("entry %q: %w", e.Key, err))
		case !strings.HasPrefix(e.Pattern, "^") || !strings.HasSuffix(e.Pattern, "$"):
			errs = append(errs, fmt.Errorf("entry %q: a number format is anchored, ^...$", e.Key))
		case e.InText && !e.Unique:
			errs = append(errs, fmt.Errorf("entry %q: only a unique format is found in a text", e.Key))
		}
		if err := checkCarrier(e.Carrier); err != nil {
			errs = append(errs, fmt.Errorf("entry %q: %w", e.Key, err))
		}
	}
	return errors.Join(errs...)
}

func checkSenders(f *sendersFile) error {
	var errs []error
	for _, e := range f.Entries {
		if err := checkCarrier(e.Carrier); err != nil {
			errs = append(errs, fmt.Errorf("entry %q: %w", e.Key, err))
		}
	}
	return errors.Join(errs...)
}

func checkLabels(f *labelsFile) error {
	var errs []error
	for _, e := range f.Entries {
		re, err := regexp.Compile(e.Label)
		if err != nil || re.NumSubexp() != 1 {
			errs = append(errs, fmt.Errorf("entry %q: a label pattern with one group, the number (%v)", e.Key, err))
		}
	}
	return errors.Join(errs...)
}

func checkLinks(f *linksFile) error {
	var errs []error
	for _, e := range f.Entries {
		if err := checkCarrier(CarrierID(e.Key)); err != nil {
			errs = append(errs, fmt.Errorf("entry %q: the key is the carrier: %w", e.Key, err))
		}
		if !strings.HasPrefix(e.URL, "https://") || !strings.Contains(e.URL, "{number}") {
			errs = append(errs, fmt.Errorf("entry %q: url needs https and {number}", e.Key))
		}
		if e.Escape != "" && e.Escape != "path" && e.Escape != "query" {
			errs = append(errs, fmt.Errorf("entry %q: escape %q is query or path", e.Key, e.Escape))
		}
	}
	return errors.Join(errs...)
}

// pattern is one number format and the carrier it belongs to. unique formats belong to exactly one
// carrier; ambiguous ones (plain digits) are shared and ranked by order and by the sender hint.
type pattern struct {
	carrier CarrierID
	re      *regexp.Regexp
	unique  bool
}

type trackingLink struct{ url, escape string }

// lexicon is the installation's pack's shipments data, compiled.
type lexicon struct {
	patterns     []pattern
	senders      map[string]CarrierID
	uniqueInText *regexp.Regexp
	labelled     []*regexp.Regexp
	links        map[CarrierID]trackingLink
}

var active atomic.Pointer[lexicon]

func lex() *lexicon {
	if l := active.Load(); l != nil {
		return l
	}
	return &lexicon{}
}

// UseCatalogs binds the shipments catalogues of the installation's country pack (its catalogue set;
// nil for an installation without a pack). The composition root calls it once at the start, after
// the packs are enabled.
func UseCatalogs(s *catalog.Set) error {
	l := &lexicon{senders: map[string]CarrierID{}, links: map[CarrierID]trackingLink{}}
	var inText []string
	seen := map[string]bool{}
	for _, f := range catalog.Docs(s, numbersKind) {
		for _, e := range f.Entries {
			if seen[e.Key] {
				return fmt.Errorf("shipments.numbers: %q is in two files", e.Key)
			}
			seen[e.Key] = true
			l.patterns = append(l.patterns, pattern{carrier: e.Carrier, re: regexp.MustCompile(e.Pattern), unique: e.Unique})
			if e.InText {
				inText = append(inText, `(?:`+strings.TrimSuffix(strings.TrimPrefix(e.Pattern, "^"), "$")+`)`)
			}
		}
	}
	if len(inText) > 0 {
		l.uniqueInText = regexp.MustCompile(`\b(` + strings.Join(inText, "|") + `)\b`)
	}
	for _, f := range catalog.Docs(s, sendersKind) {
		for _, e := range f.Entries {
			if _, dup := l.senders[e.Key]; dup {
				return fmt.Errorf("shipments.senders: %q is in two files", e.Key)
			}
			l.senders[e.Key] = e.Carrier
		}
	}
	for _, f := range catalog.Docs(s, labelsKind) {
		for _, e := range f.Entries {
			l.labelled = append(l.labelled, regexp.MustCompile(e.Label))
		}
	}
	for _, f := range catalog.Docs(s, linksKind) {
		for _, e := range f.Entries {
			if _, dup := l.links[CarrierID(e.Key)]; dup {
				return fmt.Errorf("shipments.links: %q is in two files", e.Key)
			}
			l.links[CarrierID(e.Key)] = trackingLink{url: e.URL, escape: e.Escape}
		}
	}
	active.Store(l)
	return nil
}

// Detect lists the carriers a normalised number may belong to, best guess first. A number in a
// format unique to one carrier yields just that carrier. hint (from the mail sender or the user's
// choice, "" if none) moves a matching ambiguous candidate to the front; it never adds a carrier
// the format rules out.
func Detect(number string, hint CarrierID) []CarrierID {
	var out []CarrierID
	for _, p := range lex().patterns {
		if !p.re.MatchString(number) {
			continue
		}
		if p.unique {
			return []CarrierID{p.carrier}
		}
		if !slices.Contains(out, p.carrier) {
			out = append(out, p.carrier)
		}
	}
	if i := slices.Index(out, hint); i > 0 {
		out = slices.Insert(slices.Delete(out, i, i+1), 0, hint)
	}
	return out
}

// detects reports whether c is among the carriers number may belong to.
func detects(c CarrierID, number string) bool { return slices.Contains(Detect(number, ""), c) }

// SenderHint returns the carrier a sender address speaks for, or "".
func SenderHint(from string) CarrierID {
	at := strings.LastIndexByte(from, '@')
	if at < 0 {
		return ""
	}
	host := strings.ToLower(strings.Trim(from[at+1:], "> "))
	senders := lex().senders
	for host != "" {
		if c, ok := senders[host]; ok {
			return c
		}
		_, rest, found := strings.Cut(host, ".")
		if !found {
			break
		}
		host = rest
	}
	return ""
}

// Candidate is a tracking number found in a mail.
type Candidate struct {
	Number  string
	Carrier CarrierID
}

// FindInText extracts tracking numbers from a shop or carrier mail (subject + plain-text body)
// deterministically, so no LLM is needed for the common case. Self-identifying formats are taken
// anywhere; ambiguous all-digit numbers only after a tracking-number label, and their carrier is
// the sender's when the format allows it.
func FindInText(sender, text string) []Candidate {
	hint := SenderHint(sender)
	var out []Candidate
	add := func(raw string) {
		n, ok := NormalizeNumber(raw)
		if !ok {
			return
		}
		cs := Detect(n, hint)
		if len(cs) == 0 {
			return
		}
		for _, c := range out {
			if c.Number == n {
				return
			}
		}
		out = append(out, Candidate{Number: n, Carrier: cs[0]})
	}
	l := lex()
	if l.uniqueInText != nil {
		for _, m := range l.uniqueInText.FindAllString(strings.ToUpper(text), -1) {
			add(m)
		}
	}
	for _, re := range l.labelled {
		for _, m := range re.FindAllStringSubmatch(text, -1) {
			add(m[1])
		}
	}
	return out
}
