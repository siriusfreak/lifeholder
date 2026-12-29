package mail

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"mime"
	"net/mail"
	"slices"
	"strings"
	"time"
	"unicode/utf16"

	htmltomarkdown "github.com/JohannesKaufmann/html-to-markdown/v2"
	"github.com/richardlehane/mscfb"
	"golang.org/x/text/encoding/charmap"
)

// Outlook .msg (MS-OXMSG): a compound file whose streams are MAPI properties
// "__substg1.0_<id><type>", fixed-size ones in "__properties_version1.0", attachments in
// "__attach_version1.0_#<n>" storages, an attached message in their "__substg1.0_3701000D"
// storage. Only what the extractors need is read — subject, sender, sent time, plain or HTML body,
// attachments — and every stream and the whole file are bounded (§9.85). Nothing here resolves
// links or loads anything from outside the file.

// errNotMSG: the compound file has no MAPI message streams (a .doc or .xls, or damaged).
var errNotMSG = errors.New("mail: not an Outlook message")

// Bounds of one .msg: directory entries and bytes of one stream read.
const (
	maxMSGEntries   = 4096
	maxMSGStream    = 16 << 20
	maxMSGTotalRead = 48 << 20
)

// MAPI property ids and types.
const (
	propSubject         = 0x0037
	propSubmitTime      = 0x0039
	propTransportHeader = 0x007D
	propSenderName      = 0x0C1A
	propSenderEmail     = 0x0C1F
	propDeliveryTime    = 0x0E06
	propBody            = 0x1000
	propHTML            = 0x1013
	propSenderSMTP      = 0x5D01
	propAttachData      = 0x3701
	propAttachFilename  = 0x3704
	propAttachLongName  = 0x3707
	propAttachMIME      = 0x370E
	typeUnicode         = 0x001F
	typeString8         = 0x001E
	typeBinary          = 0x0102
	typeSysTime         = 0x0040
	typeObject          = 0x000D
)

// msgTree is the compound file's streams by storage path ("" = root, "a/b" nested).
type msgTree map[string]map[string][]byte

// parseMSG reads an Outlook message. An Outlook message attached inside it comes back as an
// message/rfc822 attachment (expandNested recurses into it).
func parseMSG(data []byte) (m innerMessage, err error) {
	// The compound-file reader is third-party code fed untrusted bytes: a panic in it must skip this
	// attachment, not fail the sync (or the retro job) of the whole mail on every retry.
	defer func() {
		if recover() != nil {
			m, err = innerMessage{}, errNotMSG
		}
	}()
	r, err := mscfb.New(bytes.NewReader(data))
	if err != nil {
		return innerMessage{}, errNotMSG
	}
	tree := msgTree{}
	total, entries := 0, 0
	for f, err := r.Next(); err == nil; f, err = r.Next() {
		if entries++; entries > maxMSGEntries {
			break
		}
		if f.FileInfo().IsDir() || f.Size <= 0 {
			continue
		}
		dir := strings.Join(f.Path, "/")
		if strings.Count(dir, "__substg1.0_3701000D") > maxNestedDepth {
			continue
		}
		n := min(f.Size, maxMSGStream)
		if total+int(n) > maxMSGTotalRead {
			break
		}
		// The directory's size is a claim: read what the sector chain really holds (a 600-byte file
		// can declare thousands of 16 MB streams), growing the buffer only as bytes arrive.
		buf, err := io.ReadAll(io.LimitReader(f, n))
		if err != nil && len(buf) == 0 {
			continue
		}
		total += len(buf)
		if tree[dir] == nil {
			tree[dir] = map[string][]byte{}
		}
		tree[dir][f.Name] = buf
	}
	msg, ok := tree.message("", 32)
	if !ok {
		return innerMessage{}, errNotMSG
	}
	return msg, nil
}

// message builds the message stored in storage dir; propsHeader is the fixed-size properties
// stream's header length (32 at the root, 24 for an attached message).
func (t msgTree) message(dir string, propsHeader int) (innerMessage, bool) {
	streams := t[dir]
	if streams == nil {
		return innerMessage{}, false
	}
	str := func(id uint16) string { return msgString(streams, id) }
	m := innerMessage{Subject: truncateRunes(clean(str(propSubject)), maxSubjectRunes)}
	if m.Subject == "" && str(propBody) == "" && streams[substg(propHTML, typeBinary)] == nil {
		return innerMessage{}, false
	}
	m.FromName = truncateRunes(clean(str(propSenderName)), 300)
	addr := str(propSenderSMTP)
	if !strings.Contains(addr, "@") {
		addr = str(propSenderEmail)
	}
	if strings.Contains(addr, "@") {
		m.FromAddr = strings.ToLower(truncateRunes(strings.TrimSpace(addr), 320))
	}
	props := streams["__properties_version1.0"]
	for _, id := range []uint16{propSubmitTime, propDeliveryTime} {
		if at, ok := msgTime(props, propsHeader, id); ok {
			m.Date = at
			break
		}
	}
	if m.Date.IsZero() {
		if h := str(propTransportHeader); h != "" {
			if msg, err := mail.ReadMessage(strings.NewReader(h + "\r\n\r\n")); err == nil {
				if d, err := msg.Header.Date(); err == nil {
					m.Date = d
				}
				if m.FromAddr == "" {
					if a, err := mail.ParseAddress(msg.Header.Get("From")); err == nil {
						m.FromAddr = strings.ToLower(a.Address)
					}
				}
			}
		}
	}
	body := str(propBody)
	if strings.TrimSpace(body) == "" {
		if html := streams[substg(propHTML, typeBinary)]; len(html) > 0 {
			if md, err := htmltomarkdown.ConvertString(string(bytes.TrimRight(html, "\x00"))); err == nil {
				body = stripImages(md)
			}
		}
	}
	m.Text = truncateRunes(bodyWithoutQuotes(m.Subject, strings.ToValidUTF8(body, "")), maxInnerBodyRunes)
	// Attachments: the storages directly below dir named __attach_version1.0_#n, in order.
	prefix := dir
	if prefix != "" {
		prefix += "/"
	}
	var names []string
	for k := range t {
		rest, ok := strings.CutPrefix(k, prefix)
		if !ok {
			continue
		}
		seg, _, _ := strings.Cut(rest, "/")
		if strings.HasPrefix(seg, "__attach_version1.0_#") && !slices.Contains(names, seg) {
			names = append(names, seg)
		}
	}
	slices.Sort(names)
	for _, n := range names {
		name := prefix + n
		as := t[name]
		embedded := name + "/__substg1.0_3701000D"
		fn := msgString(as, propAttachLongName)
		if fn == "" {
			fn = msgString(as, propAttachFilename)
		}
		a := parsedAttachment{Index: len(m.Attachments), Filename: truncateRunes(clean(fn), 255),
			MIMEType: strings.ToLower(truncateRunes(clean(msgString(as, propAttachMIME)), 100))}
		if _, isMsg := t[embedded]; isMsg {
			// An attached Outlook message: rebuilt as an RFC 5322 message so expandNested parses it
			// like any .eml (headers and text; its own attachments are not carried over).
			inner, ok := t.message(embedded, 24)
			if !ok {
				continue
			}
			a.Data, a.MIMEType = renderEML(inner), "message/rfc822"
			if a.Filename == "" {
				a.Filename = "message.eml"
			}
		} else {
			a.Data = as[substg(propAttachData, typeBinary)]
			if a.MIMEType == "" {
				a.MIMEType = "application/octet-stream"
			}
		}
		if len(a.Data) == 0 {
			continue
		}
		m.Attachments = append(m.Attachments, a)
	}
	return m, true
}

func substg(id, typ uint16) string {
	const hex = "0123456789ABCDEF"
	v := uint32(id)<<16 | uint32(typ)
	b := []byte("__substg1.0_00000000")
	for p := len(b) - 1; p >= len(b)-8; p-- {
		b[p] = hex[v%16]
		v /= 16
	}
	return string(b)
}

// msgString reads a string property: UTF-16LE (001F) or 8-bit (001E, Windows-1252 unless it is
// valid UTF-8); the padding NULs are cut.
func msgString(streams map[string][]byte, id uint16) string {
	if streams == nil {
		return ""
	}
	if b := streams[substg(id, typeUnicode)]; len(b) >= 2 {
		u := make([]uint16, 0, len(b)/2)
		for i := 0; i+1 < len(b); i += 2 {
			c := binary.LittleEndian.Uint16(b[i:])
			if c == 0 {
				break
			}
			u = append(u, c)
		}
		return string(utf16.Decode(u))
	}
	if b := streams[substg(id, typeString8)]; len(b) > 0 {
		if i := bytes.IndexByte(b, 0); i >= 0 {
			b = b[:i]
		}
		if s := string(b); strings.ToValidUTF8(s, "") == s {
			return s
		}
		if s, err := charmap.Windows1252.NewDecoder().Bytes(b); err == nil {
			return string(s)
		}
	}
	return ""
}

// msgTime reads a PT_SYSTIME property from the fixed-size properties stream: a header, then
// 16-byte entries (tag, flags, 8-byte value); a FILETIME counts 100 ns since 1601.
func msgTime(props []byte, header int, id uint16) (time.Time, bool) {
	want := uint32(id)<<16 | typeSysTime
	for off := header; off+16 <= len(props); off += 16 {
		if binary.LittleEndian.Uint32(props[off:]) != want {
			continue
		}
		ft := int64(binary.LittleEndian.Uint64(props[off+8:]))
		if ft <= 0 {
			return time.Time{}, false
		}
		const epochDiff = 116444736000000000 // 1601-01-01 to 1970-01-01 in 100 ns
		t := time.Unix(0, 0).Add(time.Duration(ft-epochDiff) * 100).UTC()
		if t.Year() < 1990 || t.Year() > 2100 {
			return time.Time{}, false
		}
		return t, true
	}
	return time.Time{}, false
}

// renderEML writes an inner Outlook message as a minimal RFC 5322 message (headers and the text),
// for an Outlook message attached inside another one.
func renderEML(m innerMessage) []byte {
	var b strings.Builder
	if m.FromAddr != "" {
		b.WriteString("From: " + (&mail.Address{Name: m.FromName, Address: m.FromAddr}).String() + "\r\n")
	}
	if !m.Date.IsZero() {
		b.WriteString("Date: " + m.Date.Format(time.RFC1123Z) + "\r\n")
	}
	b.WriteString("Subject: " + mimeWord(m.Subject) + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n")
	b.WriteString(strings.ReplaceAll(m.Text, "\n", "\r\n"))
	return []byte(b.String())
}

func mimeWord(s string) string { return mime.BEncoding.Encode("utf-8", s) }
