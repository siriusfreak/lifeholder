package mail

import (
	"bytes"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Messages inside a mail (ARCHITECTURE.md §9.85). A person forwards mail «as attachment»: the
// outer mail has no text of its own and carries the original messages as .eml (message/rfc822,
// often labelled application/octet-stream) or Outlook .msg (a CFB/OLE compound file). The inner
// messages are parsed recursively — headers, text and their own attachments — and stored as
// email_parts rows of the outer mail (owner-only, like the mail), so the extractors see them as if
// they were part of it: PDFs inside become documents, the workday scan reads their bookings and
// travel statements, the classifier reads their text. Path names where an inner message sits:
// "3" is the outer mail's attachment 3, "3/1" attachment 1 of that message.

// NestedParseVersion is the version of the nested-message parsing (and of the forward-aware body
// text); raising it makes the retro job (mail.reparse_nested) re-read the stored raw mails.
const NestedParseVersion = 1

// Limits keep a hostile or huge attachment from exhausting the worker: nesting depth, messages per
// mail, the size of one embedded message and the text stored per inner message.
const (
	maxNestedDepth    = 3
	maxInnerMessages  = 64
	maxInnerBytes     = 32 << 20
	maxInnerBodyRunes = 30_000
)

// Embedded message formats.
const (
	FormatEML = "eml"
	FormatMSG = "msg"
)

// innerMessage is one message found inside a mail. Everything here is untrusted content.
type innerMessage struct {
	// Path is the attachment path from the outer mail ("3", "3/1").
	Path     string
	Format   string
	FromAddr string
	FromName string
	Subject  string
	// Date is when the inner message was sent (zero when it does not say).
	Date time.Time
	Text string
	// Attachments are the inner message's own non-message attachments; Index counts within it.
	Attachments []parsedAttachment
}

// cfbMagic starts every compound file (Outlook .msg, but also legacy .doc/.xls).
var cfbMagic = []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}

// emlHeader matches a header line an RFC 5322 message starts with.
var emlHeader = regexp.MustCompile(`(?im)^(received|from|to|subject|date|message-id|mime-version|return-path|delivered-to|` +
	`x-[a-z0-9-]+|content-type|reply-to|thread-topic|thread-index|dkim-signature|arc-[a-z-]+|authentication-results|cc):[ \t]`)

// embeddedFormat says whether an attachment is a message, by declared type, file name and content:
// senders label .eml as application/octet-stream, so the extension and the header sniff decide too.
// A compound file counts only as .msg (by name or Outlook type): the parser then checks for the
// MAPI streams.
func embeddedFormat(a parsedAttachment) (string, bool) {
	ext := strings.ToLower(path.Ext(a.Filename))
	mt := strings.ToLower(a.MIMEType)
	if bytes.HasPrefix(a.Data, cfbMagic) {
		if ext == ".msg" || mt == "application/vnd.ms-outlook" || mt == "application/x-msg" {
			return FormatMSG, true
		}
		return "", false
	}
	if bytes.HasPrefix(a.Data, []byte("%PDF-")) {
		return "", false
	}
	switch {
	case mt == "message/rfc822", mt == "message/global", ext == ".eml":
		return FormatEML, looksLikeEML(a.Data)
	case mt == "application/octet-stream", mt == "text/plain", mt == "":
		if ext == "" || ext == ".txt" || ext == ".mht" || ext == ".mail" {
			return FormatEML, looksLikeEML(a.Data)
		}
	}
	return "", false
}

// looksLikeEML: the first lines are header lines (two distinct known ones, among them From, Date
// or Subject) before the first blank line.
func looksLikeEML(data []byte) bool {
	head := data[:min(len(data), 8192)]
	if i := bytes.Index(head, []byte("\r\n\r\n")); i >= 0 {
		head = head[:i]
	} else if i := bytes.Index(head, []byte("\n\n")); i >= 0 {
		head = head[:i]
	}
	seen := map[string]bool{}
	for _, m := range emlHeader.FindAllSubmatch(head, -1) {
		seen[strings.ToLower(string(m[1]))] = true
	}
	return len(seen) >= 2 && (seen["from"] || seen["date"] || seen["subject"])
}

// expandNested finds the messages inside a parsed mail, depth first, within the limits. Inner
// messages that cannot be parsed are skipped (their attachment row stays as it is).
func expandNested(p parsedMessage) []innerMessage {
	var out []innerMessage
	var walk func(atts []parsedAttachment, prefix string, depth int)
	walk = func(atts []parsedAttachment, prefix string, depth int) {
		for _, a := range atts {
			if len(out) >= maxInnerMessages {
				return
			}
			format, ok := embeddedFormat(a)
			if !ok || len(a.Data) > maxInnerBytes {
				continue
			}
			var m innerMessage
			var err error
			switch format {
			case FormatMSG:
				m, err = parseMSG(a.Data)
			default:
				m, err = parseInnerEML(a.Data)
			}
			if err != nil {
				continue
			}
			m.Path = prefix + strconv.Itoa(a.Index)
			m.Format = format
			own := m.Attachments
			m.Attachments = nil
			var nested []parsedAttachment
			for _, x := range own {
				if _, isMsg := embeddedFormat(x); isMsg {
					nested = append(nested, x)
					continue
				}
				m.Attachments = append(m.Attachments, x)
			}
			out = append(out, m)
			if depth+1 < maxNestedDepth {
				walk(nested, m.Path+"/", depth+1)
			}
		}
	}
	walk(p.Attachments, "", 0)
	return out
}

// parseInnerEML parses an embedded RFC 5322 message like an outer one.
func parseInnerEML(raw []byte) (innerMessage, error) {
	p, err := parseMessage(raw)
	if err != nil {
		return innerMessage{}, err
	}
	return innerMessage{FromAddr: p.FromAddr, FromName: p.FromName, Subject: p.Subject, Date: p.Date,
		Text: truncateRunes(p.Text, maxInnerBodyRunes), Attachments: p.Attachments}, nil
}

// innerPart finds an inner message by path and the attachment with index among its own.
func innerAttachment(msgs []innerMessage, msgPath string, index int) (parsedAttachment, bool) {
	for _, m := range msgs {
		if m.Path != msgPath {
			continue
		}
		for _, a := range m.Attachments {
			if a.Index == index {
				return a, true
			}
		}
	}
	return parsedAttachment{}, false
}

// withParts appends an email's inner messages to its text as forwarded blocks (classifier input
// and search text), within the body limit.
func withParts(body string, parts []Part) string {
	if len(parts) == 0 {
		return body
	}
	var b strings.Builder
	b.WriteString(body)
	for _, p := range parts {
		m := innerMessage{FromAddr: p.FromAddr, FromName: p.FromName, Subject: p.Subject, Text: p.BodyText}
		if p.SentAt != nil {
			m.Date = *p.SentAt
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(forwardBlock(m))
		if b.Len() > maxBodyRunes*2 {
			break
		}
	}
	return truncateRunes(b.String(), maxBodyRunes)
}

// forwardBlock renders an inner message the way a mail client quotes a forwarded message (Gmail's
// layout), so the readers that understand inline forwards (unwrapForward) read it the same way.
func forwardBlock(m innerMessage) string {
	var b strings.Builder
	b.WriteString("---------- Forwarded message ---------\n")
	from := m.FromAddr
	if m.FromName != "" {
		from = m.FromName + " <" + m.FromAddr + ">"
	}
	b.WriteString("From: " + from + "\n")
	if !m.Date.IsZero() {
		b.WriteString("Date: " + m.Date.Format("2006-01-02 15:04") + "\n")
	}
	b.WriteString("Subject: " + m.Subject + "\n\n")
	b.WriteString(m.Text)
	return b.String()
}
