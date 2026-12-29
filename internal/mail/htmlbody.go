package mail

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jhillyerd/enmime/v2"
	"github.com/microcosm-cc/bluemonday"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// HTMLBody is a message's HTML part made safe to show the mailbox owner in a sandboxed frame. It
// is read from the stored .eml when the message is opened and never stored, indexed, logged or
// handed to an LLM.
type HTMLBody struct {
	// HTML is the sanitised markup of the body (no document around it); empty when the message
	// has no HTML part.
	HTML string
	// RemoteImages counts the images from the web the markup refers to: left out (their src
	// removed) unless they were asked for, since they are mostly tracking pixels.
	RemoteImages int
	// Height guesses how tall the page is in pixels at a mail's usual width (600 px): the app's
	// frame cannot measure it (no same origin), so it is sized by this.
	Height int
}

// Bounds of one rendering: a marketing mail's HTML is tens of KB; inline (cid:) images go into
// the page as data: URIs.
const (
	maxHTMLInput   = 2 << 20
	maxInlineImage = 1 << 20
	maxInlineTotal = 6 << 20
	// maxRawForHTML: a larger message (its attachments, as Gmail takes 25 MB of them) shows its
	// stored text; parsing it decodes every attachment.
	maxRawForHTML = 32 << 20
)

// LinkPath is the app's page that asks before it opens an address from a mail: every link in a
// rendered mail goes there (?url=<address>) in a new tab.
const LinkPath = "/inbox/link"

// WithBlobs gives the service the blob store the raw messages are in (EmailHTML reads them).
func (s *Service) WithBlobs(b Blobs) *Service {
	s.blobs = b
	return s
}

// EmailHTML renders the HTML part of one of the caller's own emails (ErrNotFound for anyone
// else's); images=true keeps the images from the web. Opening a message asks for it twice (what
// the frame will show, then the frame's page), and «Показать картинки» once more: the parsed
// message is kept a short while (parsedCache), so its .eml is read and decoded once.
func (s *Service) EmailHTML(ctx context.Context, sc scope.Scope, id uuid.UUID, images bool) (HTMLBody, error) {
	var key *uuid.UUID
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		e, err := getEmail(ctx, tx, id, false)
		key = e.RawBlobKey
		return err
	}); err != nil {
		return HTMLBody{}, err
	}
	if key == nil || s.blobs == nil {
		return HTMLBody{}, nil
	}
	p, ok := s.parsed.get(*key, s.now())
	if !ok {
		var err error
		if p, err = s.parseHTML(ctx, *key); err != nil {
			return HTMLBody{}, err
		}
		s.parsed.put(*key, p, s.now())
	}
	if p.html == "" {
		return HTMLBody{}, nil
	}
	return renderMailHTML(p.html, p.inline, images), nil
}

// parseHTML reads a stored message's HTML part and inline images (none for a message too large or
// unparsable: it shows its stored text, as it always did).
func (s *Service) parseHTML(ctx context.Context, key uuid.UUID) (parsedHTML, error) {
	r, obj, err := s.blobs.Get(ctx, key)
	if err != nil {
		return parsedHTML{}, fmt.Errorf("mail: read raw message: %w", err)
	}
	defer func() { _ = r.Close() }()
	if obj.Size > maxRawForHTML {
		return parsedHTML{}, nil
	}
	raw, err := io.ReadAll(io.LimitReader(r, maxRawForHTML+1))
	if err != nil {
		return parsedHTML{}, fmt.Errorf("mail: read raw message: %w", err)
	}
	if len(raw) > maxRawForHTML {
		return parsedHTML{}, nil
	}
	env, err := readEnvelope(raw)
	if err != nil || strings.TrimSpace(env.HTML) == "" {
		return parsedHTML{}, nil //nolint:nilerr // no HTML to show is not a failure of the page
	}
	h := env.HTML
	if len(h) > maxHTMLInput {
		h = strings.ToValidUTF8(h[:maxHTMLInput], "")
	}
	return parsedHTML{html: h, inline: inlineImages(env)}, nil
}

// parsedHTML is what rendering needs of a message: its HTML part (bounded) and the data: URIs of
// its inline images by Content-ID.
type parsedHTML struct {
	html   string
	inline map[string]string
}

func (p parsedHTML) size() int {
	n := len(p.html)
	for k, v := range p.inline {
		n += len(k) + len(v)
	}
	return n
}

// parsedCache keeps the last few parsed messages for a minute or two, by blob key: only
// EmailHTML reads it, after the message's own row was read in the caller's scope, so it answers
// no one the database would not. It lives in memory only and is never logged.
type parsedCache struct {
	mu      sync.Mutex
	entries []parsedEntry // oldest first
	bytes   int
}

type parsedEntry struct {
	key uuid.UUID
	at  time.Time
	p   parsedHTML
}

const (
	parsedTTL      = 2 * time.Minute
	parsedMaxCount = 8
	parsedMaxBytes = 24 << 20
)

func (c *parsedCache) get(key uuid.UUID, now time.Time) (parsedHTML, bool) {
	if c == nil {
		return parsedHTML{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expire(now)
	for _, e := range c.entries {
		if e.key == key {
			return e.p, true
		}
	}
	return parsedHTML{}, false
}

func (c *parsedCache) put(key uuid.UUID, p parsedHTML, now time.Time) {
	n := p.size()
	if c == nil || n > parsedMaxBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expire(now)
	kept := c.entries[:0]
	for _, e := range c.entries {
		if e.key != key {
			kept = append(kept, e)
		} else {
			c.bytes -= e.p.size()
		}
	}
	c.entries = append(kept, parsedEntry{key: key, at: now, p: p})
	c.bytes += n
	for len(c.entries) > parsedMaxCount || c.bytes > parsedMaxBytes {
		c.bytes -= c.entries[0].p.size()
		c.entries = c.entries[1:]
	}
}

// expire drops the entries older than parsedTTL (and any from a clock that went back).
func (c *parsedCache) expire(now time.Time) {
	kept := c.entries[:0]
	for _, e := range c.entries {
		if age := now.Sub(e.at); age >= 0 && age < parsedTTL {
			kept = append(kept, e)
		} else {
			c.bytes -= e.p.size()
		}
	}
	c.entries = kept
}

// inlineImages maps the Content-IDs of a message's image parts to data: URIs, for cid: sources.
// Only raster images whose bytes say so are taken (never SVG), within the size bounds.
func inlineImages(env *enmime.Envelope) map[string]string {
	out := map[string]string{}
	total := 0
	for _, list := range [][]*enmime.Part{env.Inlines, env.Attachments, env.OtherParts} {
		for _, p := range list {
			id := strings.Trim(strings.TrimSpace(p.ContentID), "<>")
			if id == "" || len(p.Content) == 0 || len(p.Content) > maxInlineImage || total+len(p.Content) > maxInlineTotal {
				continue
			}
			ct := http.DetectContentType(p.Content)
			if !rasterImage[ct] {
				continue
			}
			if _, dup := out[id]; dup {
				continue
			}
			total += len(p.Content)
			out[id] = "data:" + ct + ";base64," + base64.StdEncoding.EncodeToString(p.Content)
		}
	}
	return out
}

var rasterImage = map[string]bool{"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true}

// dataImage is a data: URI of a raster image (what a mail may carry in an img src itself).
var dataImage = regexp.MustCompile(`^data:image/(?:png|jpeg|gif|webp);base64,[A-Za-z0-9+/=\s]+$`)

// mailPolicy keeps what a mail needs to look like itself: text, tables, images, links and a
// whitelist of inline styles whose values bluemonday checks (no url(), no expression()). Scripts,
// event handlers, forms, frames, objects, SVG, <style>, <meta>, <base> and <link> never survive;
// URLs are absolute http(s), mailto, cid or a raster data: image only.
var mailPolicy = func() *bluemonday.Policy {
	p := bluemonday.UGCPolicy()
	p.AllowRelativeURLs(false)
	p.RequireNoFollowOnLinks(false)
	p.AllowURLSchemes("cid")
	p.AllowURLSchemeWithCustomPolicy("data", func(u *url.URL) bool { return dataImage.MatchString(u.String()) })
	p.AllowElements("center", "font", "u", "s", "small", "big", "wbr")
	p.AllowAttrs("color").Matching(cssColor).OnElements("font")
	p.AllowAttrs("face").Matching(bluemonday.Paragraph).OnElements("font")
	p.AllowAttrs("size").Matching(regexp.MustCompile(`^[+-]?[1-7]$`)).OnElements("font")
	p.AllowAttrs("bgcolor").Matching(cssColor).OnElements("table", "tr", "td", "th", "tbody", "thead", "tfoot")
	p.AllowAttrs("align").Matching(regexp.MustCompile(`(?i)^(left|right|center|justify)$`)).
		OnElements("table", "div", "p", "h1", "h2", "h3", "h4", "h5", "h6", "center")
	p.AllowAttrs("border", "cellpadding", "cellspacing").Matching(bluemonday.Integer).OnElements("table")
	p.AllowAttrs("width", "height").Matching(bluemonday.NumberOrPercent).OnElements("img")
	p.AllowStyles(mailStyles...).Globally()
	// The background shorthand marketing mail sets its buttons' and bands' colour with (white text
	// on it): only a plain colour, never an image.
	p.AllowStyles("background").Matching(cssPlainColor).Globally()
	p.SkipElementsContent("head", "title", "template", "textarea", "select", "svg", "math")
	return p
}()

var cssColor = regexp.MustCompile(`(?i)^(#[0-9a-f]{3,8}|[a-z]{3,20})$`)

// cssPlainColor is a CSS colour value alone: a name, #hex, or rgb()/rgba()/hsl()/hsla() of numbers.
var cssPlainColor = regexp.MustCompile(`(?i)^\s*(#[0-9a-f]{3,8}|[a-z]{3,20}|(rgb|hsl)a?\(\s*[0-9.%,/\s-]{1,60}\))\s*$`)

// mailStyles are the inline style properties kept, each checked by bluemonday's handler for it.
var mailStyles = []string{
	"color", "background-color", "font-size", "font-weight", "font-style", "font-family", "text-align",
	"text-decoration", "text-transform", "line-height", "letter-spacing", "vertical-align", "white-space",
	"word-break", "width", "max-width", "min-width", "height", "max-height", "padding", "padding-top",
	"padding-right", "padding-bottom", "padding-left", "margin", "margin-top", "margin-right", "margin-bottom",
	"margin-left", "border", "border-top", "border-right", "border-bottom", "border-left", "border-color",
	"border-style", "border-width", "border-radius", "border-collapse", "display", "table-layout",
}

// renderMailHTML sanitises src and then rewrites what the policy let through: a cid: image
// becomes the inline part's data: URI (or nothing), an image from the web loses its src unless
// images is set, and a link (an <a>, or an image map's <area>) goes to the app's confirmation page
// in a new tab.
func renderMailHTML(src string, inline map[string]string, images bool) HTMLBody {
	if len(src) > maxHTMLInput {
		src = strings.ToValidUTF8(src[:maxHTMLInput], "")
	}
	clean := mailPolicy.Sanitize(src)
	body := &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body}
	nodes, err := html.ParseFragment(strings.NewReader(clean), body)
	if err != nil {
		return HTMLBody{}
	}
	var out HTMLBody
	var buf bytes.Buffer
	for _, n := range nodes {
		rewrite(n, inline, images, &out.RemoteImages)
		if err := html.Render(&buf, n); err != nil {
			return HTMLBody{}
		}
	}
	out.HTML = buf.String()
	h := framePadding
	for _, n := range nodes {
		h += blockHeight(n)
	}
	out.Height = min(h, maxHeightGuess)
	return out
}

// The guess of a page's height: lines of text of about charsPerLine at lineHeight, a paragraph's
// margins, images at their stated size (scaled to the width), table cells side by side.
const (
	guessWidth     = 600
	charsPerLine   = 80
	lineHeight     = 21
	blockMargin    = 14
	framePadding   = 32
	maxHeightGuess = 20000
)

// blockHeight guesses the height of n laid out as a block: runs of inline content become lines,
// block children stack, a table row is as tall as its tallest cell.
func blockHeight(n *html.Node) int {
	switch n.Type {
	case html.TextNode:
		return textHeight(len(strings.TrimSpace(n.Data)))
	case html.ElementNode:
	default:
		return 0
	}
	switch n.DataAtom {
	case atom.Img:
		return imageHeight(n)
	case atom.Br:
		return lineHeight
	case atom.Hr:
		return blockMargin
	case atom.Tr:
		tallest := 0
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			tallest = max(tallest, blockHeight(c))
		}
		return tallest
	}
	h, chars := 0, 0
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		switch {
		case c.Type == html.TextNode:
			chars += len(strings.TrimSpace(c.Data))
		case c.Type == html.ElementNode && inlineElement[c.DataAtom]:
			chars += inlineChars(c)
			if img := inlineImageHeight(c); img > lineHeight {
				h += img
			}
		default:
			h += textHeight(chars)
			chars = 0
			h += blockHeight(c)
		}
	}
	h += textHeight(chars)
	switch n.DataAtom {
	case atom.P, atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6, atom.Ul, atom.Ol, atom.Blockquote:
		h += blockMargin
	}
	return h
}

var inlineElement = map[atom.Atom]bool{
	atom.A: true, atom.B: true, atom.I: true, atom.U: true, atom.S: true, atom.Em: true, atom.Strong: true,
	atom.Span: true, atom.Font: true, atom.Small: true, atom.Big: true, atom.Sub: true, atom.Sup: true,
	atom.Code: true, atom.Abbr: true, atom.Wbr: true, atom.Img: true,
}

func textHeight(chars int) int {
	if chars == 0 {
		return 0
	}
	return (chars + charsPerLine - 1) / charsPerLine * lineHeight
}

// inlineChars counts the text inside an inline element.
func inlineChars(n *html.Node) int {
	if n.Type == html.TextNode {
		return len(strings.TrimSpace(n.Data))
	}
	k := 0
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		k += inlineChars(c)
	}
	return k
}

// inlineImageHeight is the tallest image inside an inline element (a linked banner).
func inlineImageHeight(n *html.Node) int {
	if n.Type == html.ElementNode && n.DataAtom == atom.Img {
		return imageHeight(n)
	}
	h := 0
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		h = max(h, inlineImageHeight(c))
	}
	return h
}

// imageHeight is an image's stated height, scaled down when it is wider than the guess's width;
// an image without one counts as a modest block.
func imageHeight(n *html.Node) int {
	h, w := pixels(attr(n, "height")), pixels(attr(n, "width"))
	switch {
	case h == 0:
		return 120
	case w > guessWidth:
		return h * guessWidth / w
	default:
		return h
	}
}

func rewrite(n *html.Node, inline map[string]string, images bool, remote *int) {
	if n.Type == html.ElementNode {
		switch n.DataAtom {
		case atom.Img:
			src := attr(n, "src")
			switch {
			case hasScheme(src, "cid:"):
				setAttr(n, "src", inline[strings.Trim(src[len("cid:"):], "<>")])
			case hasScheme(src, "http://") || hasScheme(src, "https://"):
				*remote++
				if images {
					setAttr(n, "src", "https://"+src[strings.Index(src, "//")+2:])
				} else {
					setAttr(n, "src", "")
				}
			case !dataImage.MatchString(src):
				setAttr(n, "src", "")
			}
		case atom.Table:
			fluidTable(n)
		case atom.A, atom.Area:
			href := attr(n, "href")
			if hasScheme(href, "http://") || hasScheme(href, "https://") {
				setAttr(n, "href", LinkPath+"?url="+url.QueryEscape(href))
				setAttr(n, "target", "_blank")
				setAttr(n, "rel", "noopener noreferrer")
			} else {
				setAttr(n, "href", "")
				setAttr(n, "target", "")
				setAttr(n, "rel", "")
			}
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		rewrite(c, inline, images, remote)
	}
}

// fluidTable makes a table of a fixed width in pixels (width="600", or style width: 600px, as
// newsletters are laid out) as wide as the frame up to that width, so it fits a phone: a table
// keeps its width attribute over max-width.
func fluidTable(n *html.Node) {
	px := pixels(attr(n, "width"))
	var decls []string
	maxSet := false
	for d := range strings.SplitSeq(attr(n, "style"), ";") {
		name, val, ok := strings.Cut(d, ":")
		name = strings.ToLower(strings.TrimSpace(name))
		if !ok || name == "" {
			continue
		}
		if name == "width" {
			if w := pixels(val); w > 0 {
				px = w
				continue
			}
		}
		maxSet = maxSet || name == "max-width"
		decls = append(decls, name+": "+strings.TrimSpace(val))
	}
	if px == 0 {
		return
	}
	setAttr(n, "width", "")
	decls = append(decls, "width: 100%")
	if !maxSet {
		decls = append(decls, "max-width: "+strconv.Itoa(px)+"px")
	}
	setAttr(n, "style", strings.Join(decls, "; "))
}

// pixels is a width in pixels ("600", "600px"), 0 for anything else.
func pixels(v string) int {
	v = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(v)), "px")
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n <= 0 || n > 10000 {
		return 0
	}
	return n
}

func hasScheme(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return strings.TrimSpace(a.Val)
		}
	}
	return ""
}

// setAttr sets key to val, or removes it when val is empty.
func setAttr(n *html.Node, key, val string) {
	kept := n.Attr[:0]
	for _, a := range n.Attr {
		if a.Key != key {
			kept = append(kept, a)
		}
	}
	if val != "" {
		kept = append(kept, html.Attribute{Key: key, Val: val})
	}
	n.Attr = kept
}

// MailFrameCSP is the policy of the page that shows a rendered mail in the app's sandboxed frame:
// no scripts, no forms, no plugins, nothing fetched but inline styles and data: images (and https
// images once asked for); a link may open a new tab that leaves the sandbox (the app's
// confirmation page); only the app itself may frame it.
func MailFrameCSP(images bool) string {
	img := "data:"
	if images {
		img += " https:"
	}
	return "sandbox allow-popups allow-popups-to-escape-sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src " +
		img + "; form-action 'none'; base-uri 'none'; frame-ancestors 'self'"
}

// MailFramePage is the document the frame loads: the rendered body on a light page (mail is
// designed for one), with images and tables kept within its width (on a phone the cells' fixed
// widths give way too).
func MailFramePage(b HTMLBody) string {
	return `<!doctype html><html><head><meta charset="utf-8"><meta name="color-scheme" content="light">` +
		`<meta name="referrer" content="no-referrer"><style>` +
		`html{background:#fff;color:#1f2328}body{margin:0;padding:16px;font:14px/1.5 system-ui,-apple-system,` +
		`"Segoe UI",Roboto,sans-serif;overflow-wrap:anywhere}img{max-width:100%;height:auto}` +
		`table{max-width:100%}a{color:#0b57d0}` +
		`@media (max-width:480px){td,th{width:auto!important;min-width:0!important}}` +
		`</style></head><body>` + b.HTML + `</body></html>`
}

// readEnvelope parses a raw message within parseMessage's bounds.
func readEnvelope(raw []byte) (*enmime.Envelope, error) {
	if d, ok := mimeDepth(raw); !ok || d > maxMIMEDepth {
		return nil, errMIMETooComplex
	}
	return mimeParser.ReadEnvelope(bytes.NewReader(raw))
}
