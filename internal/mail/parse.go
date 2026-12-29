package mail

import (
	"bytes"
	"cmp"
	"errors"
	"net/mail"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	htmltomarkdown "github.com/JohannesKaufmann/html-to-markdown/v2"
	"github.com/jhillyerd/enmime/v2"

	"github.com/siriusfreak/lifeholder/sdk/index"
)

// parsedMessage is what ingest keeps from a raw message. Everything here is untrusted content.
type parsedMessage struct {
	FromAddr        string
	FromName        string
	To              string
	Subject         string
	Date            time.Time
	Text            string // quote-stripped plain text (HTML converted to Markdown)
	ListUnsubscribe bool
	// SenderVerified: Gmail's Authentication-Results reports DMARC pass for the From domain.
	SenderVerified bool
	Attachments    []parsedAttachment
}

// parsedAttachment is one attachment part; Index is its position among the message's
// attachments and identifies it again when the raw message is re-read.
type parsedAttachment struct {
	Index    int
	Filename string
	MIMEType string
	Data     []byte
}

// Limits keep one message from bloating the database (bodies are chunked for search anyway).
const (
	maxBodyRunes    = 100_000
	maxSubjectRunes = 1000
	maxSnippetRunes = 300
)

// parseMessage parses a raw RFC 5322 message. Parse errors inside parts (bad charsets, broken
// base64) are tolerated: enmime records them and keeps what it could decode.
// Bounds of one message's MIME structure. enmime scans every byte once per enclosing multipart, so
// its cost is the nesting depth times the size (200 levels over a 5 MB text took 8 s, 10 000 levels
// in 700 KB half a minute, and stopping at its part limit still read the rest through every open
// level), and every inner .eml is parsed again (§9.85). mimeDepth measures the depth before enmime
// starts; real mail nests a handful of levels.
const (
	maxMIMEParts    = 1000
	maxMIMEDeclared = 500
	maxMIMEDepth    = 24
)

var (
	mimeParser        = enmime.NewParser(enmime.MaxMIMEParts(maxMIMEParts))
	errMIMETooComplex = errors.New("mail: MIME structure nested too deeply")
	boundaryDecl      = regexp.MustCompile(`(?i)boundary\s*=\s*(?:"([^"\r\n]{1,200})"|([^\s;"]{1,200}))`)
)

// mimeDepth bounds a message's multipart nesting from above: every boundary declaration opens a
// level that ends at its closing delimiter ("--b--", or the end of the message when it never
// closes), and the depth is the most levels open at once. ok is false past maxMIMEDeclared
// declarations.
func mimeDepth(raw []byte) (depth int, ok bool) {
	decls := boundaryDecl.FindAllSubmatchIndex(raw, maxMIMEDeclared+1)
	if len(decls) > maxMIMEDeclared {
		return 0, false
	}
	type edge struct{ at, d int }
	edges := make([]edge, 0, 2*len(decls))
	for _, m := range decls {
		v := m[2:4]
		if v[0] < 0 {
			v = m[4:6]
		}
		closing := append(append([]byte("--"), raw[v[0]:v[1]]...), "--"...)
		end := len(raw)
		if k := bytes.Index(raw[m[1]:], closing); k >= 0 {
			end = m[1] + k
		}
		edges = append(edges, edge{m[0], 1}, edge{end, -1})
	}
	slices.SortFunc(edges, func(a, b edge) int { return cmp.Or(cmp.Compare(a.at, b.at), cmp.Compare(a.d, b.d)) })
	open := 0
	for _, e := range edges {
		open += e.d
		depth = max(depth, open)
	}
	return depth, true
}

func parseMessage(raw []byte) (parsedMessage, error) {
	env, err := readEnvelope(raw)
	if err != nil {
		return parsedMessage{}, err
	}
	p := parsedMessage{
		Subject:         truncateRunes(clean(env.GetHeader("Subject")), maxSubjectRunes),
		To:              truncateRunes(clean(env.GetHeader("To")), 2000),
		ListUnsubscribe: strings.TrimSpace(env.GetHeader("List-Unsubscribe")) != "",
	}
	if from, err := env.AddressList("From"); err == nil && len(from) > 0 {
		p.FromAddr = strings.ToLower(truncateRunes(from[0].Address, 320))
		p.FromName = truncateRunes(clean(from[0].Name), 300)
	} else if a, err := mail.ParseAddress(env.GetHeader("From")); err == nil {
		p.FromAddr, p.FromName = strings.ToLower(a.Address), clean(a.Name)
	}
	if d, err := env.Date(); err == nil {
		p.Date = d
	}
	p.SenderVerified = dmarcPass(env.GetHeaderValues("Authentication-Results"), p.FromAddr)
	p.Text = truncateRunes(bodyWithoutQuotes(p.Subject, bodyText(env)), maxBodyRunes)
	for i, part := range env.Attachments {
		p.Attachments = append(p.Attachments, parsedAttachment{Index: i, Filename: truncateRunes(clean(part.FileName), 255),
			MIMEType: strings.ToLower(part.ContentType), Data: part.Content})
	}
	// A message forwarded inline (Content-Disposition inline, or none) is a leaf part enmime keeps
	// outside Attachments; it counts as an attachment after the real ones (§9.85), so the indexes of
	// the real ones stay what they always were.
	for _, part := range append(append([]*enmime.Part{}, env.Inlines...), env.OtherParts...) {
		if ct := strings.ToLower(part.ContentType); ct == "message/rfc822" || ct == "application/vnd.ms-outlook" {
			p.Attachments = append(p.Attachments, parsedAttachment{Index: len(p.Attachments),
				Filename: truncateRunes(clean(part.FileName), 255), MIMEType: ct, Data: part.Content})
		}
	}
	return p, nil
}

// bodyWithoutQuotes strips quoted history from a reply, but not from a forward: there the quoted
// block («---------- Forwarded message ---------», «Von: … Gesendet: …») is the content, and
// cutting at its From:/Date: lines left a forwarded booking with nothing but the marker (§9.85).
func bodyWithoutQuotes(subject, body string) string {
	if forwardSubject.MatchString(subject) || forwardOnlyMarker.MatchString(body) {
		return strings.TrimSpace(body)
	}
	return index.StripQuotes(body)
}

// forwardOnlyMarker is the part of forwardMarker that only a forward writes (an «Original Message»
// line also starts the quoted history of a reply).
var forwardOnlyMarker = regexp.MustCompile(`(?im)^[>\s]*(?:-{2,}\s*(?:forwarded message|weitergeleitete nachricht|` +
	`пересылаемое сообщение|message transféré|mensaje reenviado)\s*-{2,}|begin forwarded message:|` +
	`anfang der weitergeleiteten (?:nachricht|e-mail):|начало переадресованного сообщения:)\s*$`)

// bodyText prefers a real text/plain part; otherwise the HTML is converted to Markdown, which
// keeps receipt tables and links readable for the classifier and search.
func bodyText(env *enmime.Envelope) string {
	if env.HTML == "" || hasTextPart(env.Root) {
		return env.Text
	}
	md, err := htmltomarkdown.ConvertString(env.HTML)
	if err != nil || strings.TrimSpace(md) == "" {
		return env.Text
	}
	return stripImages(md)
}

func hasTextPart(p *enmime.Part) bool {
	for ; p != nil; p = p.NextSibling {
		if p.ContentType == "text/plain" && p.Disposition != "attachment" && len(bytes.TrimSpace(p.Content)) > 0 {
			return true
		}
		if hasTextPart(p.FirstChild) {
			return true
		}
	}
	return false
}

// imageRe matches Markdown images: tracking pixels and inline images carry no text.
var imageRe = regexp.MustCompile(`!\[[^\]]*\]\([^)]*\)`)

func stripImages(s string) string { return imageRe.ReplaceAllString(s, "") }

// clean makes header text one line of valid UTF-8.
func clean(s string) string {
	s = strings.ToValidUTF8(s, "")
	return strings.Join(strings.Fields(s), " ")
}

func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n])
}

// snippetOf is the list preview: the first words of the body.
func snippetOf(body string) string {
	return truncateRunes(clean(body), maxSnippetRunes)
}

// isPDF reports whether an attachment is a PDF by its magic bytes; senders label PDFs as
// application/octet-stream often enough that the declared type is not trusted either way.
func isPDF(a parsedAttachment) bool {
	return bytes.HasPrefix(a.Data, []byte("%PDF-"))
}

// gmailAuthServ is the authserv-id Gmail stamps on its Authentication-Results header.
const gmailAuthServ = "mx.google.com"

// dmarcPass reports whether the topmost Authentication-Results header (the one Gmail added on
// receipt; anything below it came with the message and may be forged) is Gmail's and records
// dmarc=pass for the From address's domain. DMARC pass means SPF or DKIM passed aligned with it.
func dmarcPass(results []string, fromAddr string) bool {
	_, domain, ok := strings.Cut(fromAddr, "@")
	if !ok || domain == "" || len(results) == 0 {
		return false
	}
	authserv, rest, ok := strings.Cut(results[0], ";")
	if !ok || !strings.EqualFold(strings.TrimSpace(authserv), gmailAuthServ) {
		return false
	}
	for res := range strings.SplitSeq(rest, ";") {
		f := strings.Fields(strings.ToLower(res))
		if len(f) == 0 || f[0] != "dmarc=pass" {
			continue
		}
		for _, prop := range f[1:] {
			if v, ok := strings.CutPrefix(prop, "header.from="); ok && v == strings.ToLower(domain) {
				return true
			}
		}
	}
	return false
}
