package mail

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
)

// Synthetic fixtures only: no real mailbox content (§9.85 tests).

// mimeAttach is one attachment of mimeMail.
type mimeAttach struct {
	name, ctype string
	data        []byte
}

// mimeMail builds a multipart/mixed message with a text body and attachments (base64).
func mimeMail(from, subject, date, text string, atts ...mimeAttach) string {
	b := "B" + strings.ReplaceAll(subject, " ", "")[:min(8, len(strings.ReplaceAll(subject, " ", "")))] + "x42"
	var s strings.Builder
	s.WriteString("From: " + from + "\r\nTo: me@example.org\r\nSubject: " + subject + "\r\nDate: " + date + "\r\n")
	s.WriteString("MIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=\"" + b + "\"\r\n\r\n")
	s.WriteString("--" + b + "\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" + text + "\r\n")
	for _, a := range atts {
		s.WriteString("--" + b + "\r\nContent-Type: " + a.ctype + "\r\nContent-Disposition: attachment; filename=\"" + a.name + "\"\r\n" +
			"Content-Transfer-Encoding: base64\r\n\r\n" + base64.StdEncoding.EncodeToString(a.data) + "\r\n")
	}
	s.WriteString("--" + b + "--\r\n")
	return s.String()
}

func TestExpandNestedEML(t *testing.T) {
	deepest := rawMail("Deep <deep@example.com>", "Level three", "deepest text")
	inner := mimeMail("Desk Provider <noreply@desks.example>", "Buchung des gemeinsamen Arbeitsbereichs bestätigt für 22-07-2026 in Musterstraße 1",
		"Mon, 20 Jul 2026 08:00:00 +0200", "Ihr Arbeitsplatz ist gebucht.",
		mimeAttach{"Beleg.pdf", "application/pdf", pdfBytes},
		mimeAttach{"older.eml", "message/rfc822", []byte(deepest)})
	outer := mimeMail("Me <me@example.org>", "FW: Buchungen", "Sun, 22 Nov 2026 15:00:00 +0100", "",
		mimeAttach{"Buchung 22-07-2026.eml", "application/octet-stream", []byte(inner)},
		mimeAttach{"Rechnung.pdf", "application/pdf", pdfBytes},
		mimeAttach{"notes.bin", "application/octet-stream", []byte("\x00\x01 binary")})
	p, err := parseMessage([]byte(outer))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Attachments) != 3 {
		t.Fatalf("outer attachments = %d", len(p.Attachments))
	}
	msgs := expandNested(p)
	if len(msgs) != 2 {
		t.Fatalf("inner messages = %+v", msgs)
	}
	m := msgs[0]
	if m.Path != "0" || m.Format != FormatEML || m.FromAddr != "noreply@desks.example" || !strings.Contains(m.Subject, "22-07-2026") ||
		!m.Date.Equal(time.Date(2026, 7, 20, 6, 0, 0, 0, time.UTC)) || m.Text != "Ihr Arbeitsplatz ist gebucht." {
		t.Errorf("inner = %+v", m)
	}
	if len(m.Attachments) != 1 || m.Attachments[0].Filename != "Beleg.pdf" || !isPDF(m.Attachments[0]) || m.Attachments[0].Index != 0 {
		t.Errorf("inner attachments = %+v", m.Attachments)
	}
	if d := msgs[1]; d.Path != "0/1" || d.Subject != "Level three" || d.Text != "deepest text" {
		t.Errorf("nested = %+v", d)
	}
	if a, ok := innerAttachment(msgs, "0", 0); !ok || !isPDF(a) {
		t.Error("inner PDF not found by path")
	}
	if _, ok := innerAttachment(msgs, "0", 1); ok {
		t.Error("the nested message is not an attachment of its own")
	}
}

func TestExpandNestedLimits(t *testing.T) {
	// Depth: a chain of messages each attaching the next stops at maxNestedDepth.
	raw := rawMail("a@example.com", "level 5", "x")
	for i := 4; i >= 0; i-- {
		raw = mimeMail("a@example.com", "level "+string(rune('0'+i)), "Mon, 20 Jul 2026 08:00:00 +0200", "x",
			mimeAttach{"m.eml", "message/rfc822", []byte(raw)})
	}
	p, err := parseMessage([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if got := expandNested(p); len(got) != maxNestedDepth || got[len(got)-1].Path != "0/0/0" {
		t.Errorf("depth: %d messages, last %+v", len(got), got[len(got)-1].Path)
	}
	// Not messages: a PDF named .eml, a compound file that is not .msg, plain binary.
	for _, a := range []parsedAttachment{
		{Filename: "x.eml", MIMEType: "application/octet-stream", Data: pdfBytes},
		{Filename: "x.doc", MIMEType: "application/msword", Data: append(append([]byte{}, cfbMagic...), make([]byte, 600)...)},
		{Filename: "x.bin", MIMEType: "application/octet-stream", Data: []byte("\x00\x01\x02")},
		{Filename: "", MIMEType: "text/plain", Data: []byte("Hello: not a header block\n\njust text")},
	} {
		if f, ok := embeddedFormat(a); ok {
			t.Errorf("%s detected as %s", a.Filename, f)
		}
	}
	// A message labelled octet-stream without a name is found by its header lines.
	if f, ok := embeddedFormat(parsedAttachment{MIMEType: "application/octet-stream",
		Data: []byte(rawMail("a@example.com", "s", "b"))}); !ok || f != FormatEML {
		t.Error("header sniff failed")
	}
	// A broken .msg (magic, no streams) is skipped, not an error.
	bad := parsedMessage{Attachments: []parsedAttachment{{Filename: "x.msg", MIMEType: "application/vnd.ms-outlook",
		Data: append(append([]byte{}, cfbMagic...), make([]byte, 600)...)}}}
	if got := expandNested(bad); len(got) != 0 {
		t.Errorf("broken msg = %+v", got)
	}
}

// --- a minimal compound file writer for .msg fixtures (MS-CFB v3, no mini stream) ---

type cfbNode struct {
	name     string
	data     []byte // stream content (nil for a storage)
	children []*cfbNode
}

func cfbStream(name string, data []byte) *cfbNode {
	// Streams below the 4096-byte cutoff would live in the mini stream; padding keeps the writer
	// simple (the parser cuts string padding at the first NUL; PDFs ignore trailing bytes).
	if len(data) < 4096 {
		data = append(append([]byte{}, data...), make([]byte, 4096-len(data))...)
	}
	return &cfbNode{name: name, data: data}
}

func cfbStorage(name string, children ...*cfbNode) *cfbNode {
	return &cfbNode{name: name, children: children}
}

func utf16le(s string) []byte {
	var b bytes.Buffer
	for _, u := range utf16.Encode([]rune(s)) {
		_ = binary.Write(&b, binary.LittleEndian, u)
	}
	return b.Bytes()
}

// buildCFB writes root's children as a compound file.
func buildCFB(t *testing.T, root *cfbNode) []byte {
	t.Helper()
	const sec = 512
	const endOfChain, freeSect, fatSect, noStream = 0xFFFFFFFE, 0xFFFFFFFF, 0xFFFFFFFD, 0xFFFFFFFF
	// Flatten: entry 0 is the root.
	var nodes []*cfbNode
	var walk func(n *cfbNode)
	walk = func(n *cfbNode) {
		nodes = append(nodes, n)
		for _, c := range n.children {
			walk(c)
		}
	}
	root.name = "Root Entry"
	walk(root)
	idx := map[*cfbNode]int{}
	for i, n := range nodes {
		idx[n] = i
	}
	// Stream sectors first.
	var data []byte
	start := make([]uint32, len(nodes))
	var fat []uint32
	for i, n := range nodes {
		start[i] = endOfChain
		if n.data == nil {
			continue
		}
		first := uint32(len(data) / sec)
		start[i] = first
		k := (len(n.data) + sec - 1) / sec
		buf := make([]byte, k*sec)
		copy(buf, n.data)
		data = append(data, buf...)
		for j := 0; j < k; j++ {
			if j == k-1 {
				fat = append(fat, endOfChain)
			} else {
				fat = append(fat, first+uint32(j)+1)
			}
		}
	}
	// Directory sectors.
	dirStart := uint32(len(data) / sec)
	dirSecs := (len(nodes)*128 + sec - 1) / sec
	dir := make([]byte, dirSecs*sec)
	for i, n := range nodes {
		e := dir[i*128 : i*128+128]
		name := utf16le(n.name)
		copy(e, name)
		binary.LittleEndian.PutUint16(e[64:], uint16(len(name)+2))
		switch {
		case i == 0:
			e[66] = 5
		case n.data == nil:
			e[66] = 1
		default:
			e[66] = 2
		}
		e[67] = 1 // black
		binary.LittleEndian.PutUint32(e[68:], noStream)
		binary.LittleEndian.PutUint32(e[72:], noStream)
		binary.LittleEndian.PutUint32(e[76:], noStream)
		if len(n.children) > 0 {
			binary.LittleEndian.PutUint32(e[76:], uint32(idx[n.children[0]]))
			for j := 0; j+1 < len(n.children); j++ {
				c := dir[idx[n.children[j]]*128:]
				binary.LittleEndian.PutUint32(c[72:], uint32(idx[n.children[j+1]]))
			}
		}
		binary.LittleEndian.PutUint32(e[116:], start[i])
		binary.LittleEndian.PutUint32(e[120:], uint32(len(n.data)))
	}
	// Sibling links of children were written before their own entries were: rewrite them.
	for _, n := range nodes {
		for j := 0; j+1 < len(n.children); j++ {
			binary.LittleEndian.PutUint32(dir[idx[n.children[j]]*128+72:], uint32(idx[n.children[j+1]]))
		}
	}
	for j := 0; j < dirSecs; j++ {
		if j == dirSecs-1 {
			fat = append(fat, endOfChain)
		} else {
			fat = append(fat, dirStart+uint32(j)+1)
		}
	}
	data = append(data, dir...)
	// FAT sectors at the end.
	fatSecs := 1
	for (len(fat)+fatSecs)*4 > fatSecs*sec {
		fatSecs++
	}
	fatStart := uint32(len(data) / sec)
	for j := 0; j < fatSecs; j++ {
		fat = append(fat, fatSect)
	}
	fb := make([]byte, fatSecs*sec)
	for i := range fatSecs * sec / 4 {
		v := uint32(freeSect)
		if i < len(fat) {
			v = fat[i]
		}
		binary.LittleEndian.PutUint32(fb[i*4:], v)
	}
	data = append(data, fb...)
	h := make([]byte, sec)
	copy(h, cfbMagic)
	binary.LittleEndian.PutUint16(h[24:], 0x3E)
	binary.LittleEndian.PutUint16(h[26:], 3)
	binary.LittleEndian.PutUint16(h[28:], 0xFFFE)
	binary.LittleEndian.PutUint16(h[30:], 9)
	binary.LittleEndian.PutUint16(h[32:], 6)
	binary.LittleEndian.PutUint32(h[44:], uint32(fatSecs))
	binary.LittleEndian.PutUint32(h[48:], dirStart)
	binary.LittleEndian.PutUint32(h[56:], 4096)
	binary.LittleEndian.PutUint32(h[60:], endOfChain)
	binary.LittleEndian.PutUint32(h[68:], endOfChain)
	for i := range 109 {
		v := uint32(freeSect)
		if i < fatSecs {
			v = fatStart + uint32(i)
		}
		binary.LittleEndian.PutUint32(h[76+i*4:], v)
	}
	return append(h, data...)
}

// msgProps is a fixed-size properties stream with one PT_SYSTIME property.
func msgProps(header int, id uint16, at time.Time) []byte {
	b := make([]byte, header+16)
	binary.LittleEndian.PutUint32(b[header:], uint32(id)<<16|typeSysTime)
	ft := uint64(at.UnixNano()/100 + 116444736000000000)
	binary.LittleEndian.PutUint64(b[header+8:], ft)
	return b
}

// testMSG builds an Outlook message: subject, sender, submit time, body, a PDF and an attached
// Outlook message.
func testMSG(t *testing.T) []byte {
	sent := time.Date(2026, 3, 2, 9, 30, 0, 0, time.UTC)
	embedded := cfbStorage("__substg1.0_3701000D",
		cfbStream(substg(propSubject, typeUnicode), utf16le("Ihre Reiseübersicht 4711 ist abgerechnet")),
		cfbStream(substg(propSenderSMTP, typeUnicode), utf16le("travel@employer.example")),
		cfbStream(substg(propBody, typeUnicode), utf16le("Reise nach Hamburg vom 10.02.2026 bis 12.02.2026.\nErstattungsbetrag: 245,80 EUR")),
		cfbStream("__properties_version1.0", msgProps(24, propSubmitTime, sent.AddDate(0, 0, -5))),
	)
	root := cfbStorage("",
		cfbStream(substg(propSubject, typeUnicode), utf16le("Buchung des gemeinsamen Arbeitsbereichs bestätigt für 3-4-2026 in Berlin")),
		cfbStream(substg(propSenderName, typeUnicode), utf16le("Desk Provider")),
		cfbStream(substg(propSenderEmail, typeString8), []byte("noreply@desks.example")),
		cfbStream(substg(propBody, typeUnicode), utf16le("Datum: Freitag, 3. April 2026\nOrt: Berlin")),
		cfbStream("__properties_version1.0", msgProps(32, propSubmitTime, sent)),
		cfbStorage("__attach_version1.0_#00000000",
			cfbStream(substg(propAttachLongName, typeUnicode), utf16le("Beleg.pdf")),
			cfbStream(substg(propAttachMIME, typeUnicode), utf16le("application/pdf")),
			cfbStream(substg(propAttachData, typeBinary), pdfBytes),
		),
		cfbStorage("__attach_version1.0_#00000001",
			cfbStream(substg(propAttachLongName, typeUnicode), utf16le("Statement.msg")),
			embedded,
		),
	)
	return buildCFB(t, root)
}

func TestParseMSG(t *testing.T) {
	data := testMSG(t)
	m, err := parseMSG(data)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(m.Subject, "Buchung des gemeinsamen") || m.FromAddr != "noreply@desks.example" || m.FromName != "Desk Provider" ||
		!m.Date.Equal(time.Date(2026, 3, 2, 9, 30, 0, 0, time.UTC)) || !strings.Contains(m.Text, "3. April 2026") {
		t.Fatalf("msg = %+v", m)
	}
	if len(m.Attachments) != 2 || m.Attachments[0].Filename != "Beleg.pdf" || !isPDF(m.Attachments[0]) ||
		m.Attachments[1].MIMEType != "message/rfc822" {
		t.Fatalf("attachments = %+v", m.Attachments)
	}
	// Through expandNested from an outer mail: the .msg and the Outlook message inside it.
	outer := mimeMail("Me <me@example.org>", "FW: Belege", "Sun, 22 Nov 2026 15:00:00 +0100", "",
		mimeAttach{"Buchung.msg", "application/octet-stream", data})
	p, err := parseMessage([]byte(outer))
	if err != nil {
		t.Fatal(err)
	}
	msgs := expandNested(p)
	if len(msgs) != 2 || msgs[0].Path != "0" || msgs[0].Format != FormatMSG || len(msgs[0].Attachments) != 1 {
		t.Fatalf("expanded = %+v", msgs)
	}
	st := msgs[1]
	if st.Path != "0/1" || st.FromAddr != "travel@employer.example" || !strings.Contains(st.Subject, "Reiseübersicht") ||
		!strings.Contains(st.Text, "245,80 EUR") || !st.Date.Equal(time.Date(2026, 2, 25, 9, 30, 0, 0, time.UTC)) {
		t.Fatalf("statement = %+v", st)
	}
	// The desk booking inside the .msg gives its office day (the body's labelled date).
	in := mailInput{FromAddr: msgs[0].FromAddr, Subject: msgs[0].Subject, Body: msgs[0].Text, Sent: day(2026, 3, 2), Forwarded: true}
	if r := readDeskBooking(in); r.kind != port.WorkdayOffice || !r.from.Equal(day(2026, 4, 3)) || r.place != "Berlin" {
		t.Errorf("desk = %+v", r)
	}
}

// Inline forwards keep their content: the forwarded block is not quoted history (§9.85).
func TestForwardedInlineBodies(t *testing.T) {
	gmail := "---------- Forwarded message ---------\r\nFrom: Desk Provider <noreply@desks.example>\r\n" +
		"Date: Mon, Jul 20, 2026 at 8:00 AM\r\nSubject: Shared workspace booking confirmed for 7-22-2026 at Example Street 1, Berlin\r\n" +
		"To: <me@example.org>\r\n\r\nYour desk is booked for Wednesday, July 22, 2026."
	outlook := "\r\n\r\nVon: Reisekosten <travel@employer.example>\r\nGesendet: Dienstag, 3. März 2026 10:15\r\n" +
		"An: Ich <me@example.org>\r\nBetreff: Ihre Reiseübersicht 4711 ist abgerechnet\r\n\r\n" +
		"Ihre Reise nach Hamburg (10.02.2026 – 12.02.2026) wurde abgerechnet. Erstattung: 245,80 EUR"
	for _, tc := range []struct {
		name, subject, body string
		from                string
		sent                time.Time
		subj                string
	}{
		{"gmail", "Fwd: Shared workspace booking confirmed", gmail, "noreply@desks.example", day(2026, 7, 20), "Shared workspace"},
		{"outlook de", "WG: Ihre Reiseübersicht 4711 ist abgerechnet", outlook, "travel@employer.example", day(2026, 3, 3), "Ihre Reiseübersicht"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := parseMessage([]byte(rawMail("Me <me@example.org>", tc.subject, tc.body)))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(p.Text, "Betreff:") && !strings.Contains(p.Text, "Subject:") {
				t.Fatalf("forward block stripped: %q", p.Text)
			}
			in := effectiveMail("me@example.org", p.Subject, p.Text, day(2026, 11, 22), day(2026, 11, 22))
			if !in.Forwarded || in.FromAddr != tc.from || !in.Sent.Equal(tc.sent) || !strings.HasPrefix(in.Subject, tc.subj) {
				t.Fatalf("effective = %+v", in)
			}
			if tc.name == "gmail" {
				r := readDeskBooking(in)
				if r.kind != port.WorkdayOffice || !r.from.Equal(day(2026, 7, 22)) || r.place != "Berlin" {
					t.Errorf("desk = %+v", r)
				}
			}
		})
	}
	// A reply's quoted history is still stripped.
	p, _ := parseMessage([]byte(rawMail("a@example.com", "Re: Termin", "Passt.\r\n\r\nVon: B <b@example.com>\r\nGesendet: Montag\r\n\r\nalt")))
	if p.Text != "Passt." {
		t.Errorf("reply text = %q", p.Text)
	}
}

func TestReadDeskBooking(t *testing.T) {
	const de = "Buchung des gemeinsamen Arbeitsbereichs bestätigt für %s in Musterstraße 11"
	subj := func(d string) string { return strings.Replace(de, "%s", d, 1) }
	sent := day(2026, 7, 10)
	for _, tc := range []struct {
		name, subject, body string
		sent                time.Time
		want                time.Time // zero = no signal
	}{
		{"day-first by value", subj("22-07-2026"), "", sent, day(2026, 7, 22)},
		{"month-first by value", subj("7-15-2026"), "", sent, day(2026, 7, 15)},
		{"month-first May", subj("5-29-2026"), "", day(2026, 5, 20), day(2026, 5, 29)},
		{"ambiguous, the body decides", subj("09-11-2026"), "Ihre Buchung: Montag, 9. November 2026", day(2026, 9, 1), day(2026, 11, 9)},
		{"ambiguous, the body decides the other way", subj("09-11-2026"), "Datum: 11.09.2026", day(2026, 9, 1), day(2026, 9, 11)},
		{"ambiguous, one reading fits the sent date", subj("09-11-2026"), "", day(2026, 11, 2), day(2026, 11, 9)},
		{"ambiguous, both fit: nothing guessed", subj("09-11-2026"), "", day(2026, 9, 8), time.Time{}},
		{"english", "Shared workspace booking confirmed for 7-22-2026 at Example Street 1", "", sent, day(2026, 7, 22)},
		{"cancelled", "Stornierung: " + subj("22-07-2026"), "", sent, time.Time{}},
		{"no date anywhere", "Buchung des gemeinsamen Arbeitsbereichs bestätigt", "Danke!", sent, time.Time{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, _, ok := ReadDeskBooking(tc.subject, tc.body, tc.sent)
			if tc.want.IsZero() {
				if ok {
					t.Fatalf("signal %v, want none", got)
				}
				return
			}
			if !ok || !got.Equal(tc.want) {
				t.Fatalf("day = %v %v, want %v", got, ok, tc.want)
			}
		})
	}
	if !isDeskBooking(mailInput{Subject: subj("1-2-2026")}) || isDeskBooking(mailInput{Subject: "Your table booking"}) {
		t.Error("isDeskBooking")
	}
}

// An expense statement read by the travel extraction carries its reimbursement (R101's input).
func TestTripSignalExpenseStatement(t *testing.T) {
	s := func(v string) *string { return &v }
	a := tripAnswer{IsTrip: false, Purpose: "unknown", City: s("Hamburg"), Country: s("DE"), StartDate: s("2026-02-10"),
		EndDate: s("2026-02-12"), ExpenseStatement: true, Reimbursed: s("245.80"), Currency: s("EUR")}
	r := tripSignal(a, false, day(2026, 3, 3))
	if r.kind != port.WorkdayBusinessTrip || !r.from.Equal(day(2026, 2, 10)) || !r.to.Equal(day(2026, 2, 12)) ||
		r.reimbursed != "245.80" || r.currency != "EUR" {
		t.Fatalf("statement = %+v", r)
	}
	a.Reimbursed = s("245,80") // not a decimal with a dot: no amount, the trip stays
	if r := tripSignal(a, false, day(2026, 3, 3)); r.kind == "" || r.reimbursed != "" {
		t.Errorf("bad amount = %+v", r)
	}
	a.ExpenseStatement, a.Reimbursed = false, s("10.00") // a booking's price is no reimbursement
	if r := tripSignal(a, true, day(2026, 3, 3)); r.reimbursed != "" {
		t.Errorf("booking reimbursed = %+v", r)
	}
}
