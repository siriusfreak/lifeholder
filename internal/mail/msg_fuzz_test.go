package mail

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"
)

// FuzzParseMSG: a malformed compound file never panics or hangs the parser (§9.85 limits). The
// seeds are a valid .msg and a bare header; `go test -fuzz FuzzParseMSG` explores from there.
func FuzzParseMSG(f *testing.F) {
	f.Add(testMSG(&testing.T{}))
	f.Add(append(append([]byte{}, cfbMagic...), make([]byte, 600)...))
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = parseMSG(data)
		p := parsedMessage{Attachments: []parsedAttachment{{Filename: "x.msg", MIMEType: "application/vnd.ms-outlook", Data: data}}}
		_ = expandNested(p)
	})
}

// A directory entry's size is only a claim: thousands of entries claiming 16 MB each in a small
// file are read for what their sector chains hold, not allocated at the claimed size.
func TestParseMSGClaimedSizes(t *testing.T) {
	kids := []*cfbNode{cfbStream(substg(propSubject, typeUnicode), utf16le("s"))}
	const n = 300
	for j := range n {
		kids = append(kids, cfbStream(substg(uint16(0x8000+j), typeBinary), []byte("x")))
	}
	data := buildCFB(t, cfbStorage("", kids...))
	for j := range n {
		k := bytes.Index(data, utf16le(substg(uint16(0x8000+j), typeBinary)))
		binary.LittleEndian.PutUint32(data[k+120:], maxMSGStream)
	}
	var before, after uint64
	st := time.Now()
	before = totalAlloc()
	m, err := parseMSG(data)
	after = totalAlloc()
	if err != nil || m.Subject != "s" {
		t.Fatalf("msg = %+v, %v", m, err)
	}
	if got := after - before; got > 64<<20 {
		t.Errorf("allocated %d MB for a %d KB file", got>>20, len(data)>>10)
	}
	if d := time.Since(st); d > 5*time.Second {
		t.Errorf("took %v", d)
	}
}

// A panic inside the compound-file reader skips the attachment instead of failing the mail.
func TestParseMSGRecovers(t *testing.T) {
	// Every byte of a valid file flipped in turn: no panic escapes, whatever the reader does.
	data := testMSG(t)
	for i := 0; i < 512; i++ {
		d := append([]byte{}, data...)
		d[i] ^= 0xFF
		_, _ = parseMSG(d)
	}
}

// Deeply nested multiparts are refused before enmime reads them (its cost is the depth times the
// size), so one hostile inner .eml cannot keep the worker busy; wide mail still parses.
func TestParseMessageDeepMultipart(t *testing.T) {
	deep := func(n int, param string, leaf string) string {
		var b strings.Builder
		b.WriteString("From: a@example.com\r\nSubject: deep\r\nDate: Mon, 20 Jul 2026 08:00:00 +0200\r\nMIME-Version: 1.0\r\n")
		for i := range n {
			fmt.Fprintf(&b, "Content-Type: multipart/mixed; %s=\"b%d\"\r\n\r\n--b%d\r\n", param, i, i)
		}
		b.WriteString("Content-Type: text/plain\r\n\r\n" + leaf + "\r\n")
		for i := n - 1; i >= 0; i-- {
			fmt.Fprintf(&b, "--b%d--\r\n", i)
		}
		return b.String()
	}
	big := strings.Repeat("hello world line of text\r\n", (1<<20)/26)
	st := time.Now()
	for _, raw := range []string{deep(5000, "boundary", "hi"), deep(maxMIMEDepth+1, "BOUNDARY", big), deep(maxMIMEDepth+1, "Boundary ", "hi")} {
		if d, _ := mimeDepth([]byte(raw)); d <= maxMIMEDepth && d != 0 {
			t.Errorf("depth = %d", d)
		}
		if _, err := parseMessage([]byte(raw)); err == nil {
			t.Errorf("%d bytes of nesting parsed", len(raw))
		}
	}
	if d := time.Since(st); d > 20*time.Second { // generous for -race
		t.Errorf("refusing took %v", d)
	}
	if p, err := parseMessage([]byte(deep(maxMIMEDepth, "Boundary", "hi"))); err != nil || p.Text != "hi" {
		t.Errorf("%d nested parts: %q, %v", maxMIMEDepth, p.Text, err)
	}
	// Wide is fine: 64 forwarded messages, unencoded, each with its own multipart/alternative.
	var atts []mimeAttach
	for i := range 64 {
		in := "From: d@example.com\r\nSubject: booking " + fmt.Sprint(i) + "\r\nMIME-Version: 1.0\r\n" +
			"Content-Type: multipart/alternative; boundary=\"alt" + fmt.Sprint(i) + "\"\r\n\r\n--alt" + fmt.Sprint(i) +
			"\r\nContent-Type: text/plain\r\n\r\nbooked\r\n--alt" + fmt.Sprint(i) + "\r\nContent-Type: text/html\r\n\r\n<p>booked</p>\r\n--alt" +
			fmt.Sprint(i) + "--\r\n"
		atts = append(atts, mimeAttach{"b.eml", "message/rfc822", []byte(in)})
	}
	wide := mimeMail("Me <me@example.org>", "FW: bookings", "Sun, 22 Nov 2026 15:00:00 +0100", "see attached", atts...)
	if d, ok := mimeDepth([]byte(wide)); !ok || d > 2 {
		t.Errorf("wide depth = %d, %v", d, ok)
	}
	inner := deep(5000, "boundary", "hi")
	outer := mimeMail("Me <me@example.org>", "FW: x", "Sun, 22 Nov 2026 15:00:00 +0100", "see attached",
		mimeAttach{"a.eml", "message/rfc822", []byte(inner)}, mimeAttach{"b.eml", "message/rfc822", []byte(deep(maxMIMEDepth+1, "boundary", big))})
	p, err := parseMessage([]byte(outer))
	if err != nil {
		t.Fatal(err)
	}
	st = time.Now()
	if got := expandNested(p); len(got) != 0 {
		t.Errorf("hostile inner messages = %d", len(got))
	}
	if d := time.Since(st); d > 20*time.Second { // generous for -race
		t.Errorf("expandNested took %v", d)
	}
}

func totalAlloc() uint64 {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return ms.TotalAlloc
}
