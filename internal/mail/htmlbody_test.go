package mail

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// TestRenderMailHTMLDropsActiveContent: nothing that runs, loads, submits, navigates the frame or
// styles with a URL survives the sanitiser, whatever spelling it comes in.
func TestRenderMailHTMLDropsActiveContent(t *testing.T) {
	corpus := []struct{ name, in string }{
		{"script", `<p>Hallo</p><script>alert(1)</script>`},
		{"script uppercase", `<SCRIPT SRC=//evil.example/x.js></SCRIPT>`},
		{"onerror", `<img src="https://t.example/x.gif" onerror="alert(1)">`},
		{"onload body", `<body onload="alert(1)"><p>x</p></body>`},
		{"onclick", `<div onclick="alert(1)">x</div><a href="https://muster.example" onmouseover="alert(1)">x</a>`},
		{"svg", `<svg onload="alert(1)"><script>alert(1)</script><a xlink:href="javascript:alert(1)">x</a></svg>`},
		{"svg image", `<img src="data:image/svg+xml;base64,PHN2ZyBvbmxvYWQ9YWxlcnQoMSk+">`},
		{"javascript href", `<a href="javascript:alert(1)">x</a><a href=" JaVaScRiPt:alert(1)">y</a>`},
		{"javascript entity href", `<a href="jav&#x09;ascript:alert(1)">x</a><a href="&#106;avascript:alert(1)">y</a>`},
		{"vbscript", `<a href="vbscript:msgbox(1)">x</a>`},
		{"data html href", `<a href="data:text/html;base64,PHNjcmlwdD5hbGVydCgxKTwvc2NyaXB0Pg==">x</a>`},
		{"data html img", `<img src="data:text/html,<script>alert(1)</script>">`},
		{"css expression", `<div style="width: expression(alert(1))">x</div>`},
		{"css url", `<div style="background-image: url(https://t.example/p.gif)">x</div><p style="background: url('javascript:alert(1)')">y</p>`},
		{"css import", `<div style="color: red; @import 'https://t.example/x.css'">x</div>`},
		{"css behavior", `<div style="behavior: url(x.htc); -moz-binding: url(x.xml#xss)">x</div>`},
		{"css position overlay", `<div style="position: fixed; top: 0; left: 0; z-index: 9999">x</div>`},
		{"style element", `<style>body{background:url(https://t.example/p.gif)}</style><p>x</p>`},
		{"link stylesheet", `<link rel="stylesheet" href="https://t.example/x.css">`},
		{"meta refresh", `<meta http-equiv="refresh" content="0;url=https://evil.example/">`},
		{"base", `<base href="https://evil.example/"><a href="/login">x</a>`},
		{"form", `<form action="https://evil.example/" method="post"><input name="iban"><button formaction="https://evil.example/">Senden</button></form>`},
		{"iframe", `<iframe src="https://evil.example/"></iframe><frame src="https://evil.example/">`},
		{"object embed", `<object data="https://evil.example/x.swf"></object><embed src="https://evil.example/x.swf">`},
		{"srcset", `<img srcset="https://t.example/a.gif 1x" src="https://t.example/b.gif">`},
		{"background attribute", `<table background="https://t.example/p.gif"><tr><td background="https://t.example/q.gif">x</td></tr></table>`},
		{"relative url", `<a href="/api/mail/emails">x</a><img src="/api/documents/1/content">`},
		{"protocol relative", `<a href="//evil.example/">x</a><img src="//t.example/p.gif">`},
		{"mxss noscript", `<noscript><p title="</noscript><img src=x onerror=alert(1)>">`},
		{"template", `<template><script>alert(1)</script></template>`},
		{"math", `<math><mtext><table><mglyph><style><img src=x onerror=alert(1)>`},
	}
	banned := []string{
		"<script", "onerror", "onload", "onclick", "onmouseover", "javascript:", "vbscript:", "<svg", "svg+xml",
		"data:text", "expression", "url(", "@import", "behavior", "binding", "position", "z-index", "<style", "<link",
		"<meta", "<base", "<form", "<input", "<button", "formaction", "<iframe", "<frame", "<object", "<embed",
		"srcset", "background=", "evil.example", "t.example", "/api/", "<template", "<math", "alert(1)",
	}
	for _, c := range corpus {
		t.Run(c.name, func(t *testing.T) {
			for _, images := range []bool{false, true} {
				got := strings.ToLower(renderMailHTML(c.in, nil, images).HTML)
				for _, b := range banned {
					// An image from the web is what images=true asks for.
					if strings.Contains(got, b) && (b != "t.example" || !images || !strings.HasPrefix(got, `<img src="https://t.example/`)) {
						t.Errorf("images=%v: %q survived in %q", images, b, got)
					}
				}
			}
		})
	}
}

func TestRenderMailHTMLKeepsTheLook(t *testing.T) {
	in := `<table width="600" cellpadding="0" bgcolor="#ffffff" style="border-collapse: collapse; max-width: 600px">` +
		`<tr><td align="center" style="padding: 12px 24px; color: #1a73e8; font-size: 18px; font-weight: bold">` +
		`<font color="red">Angebot</font> der <b>Muster GmbH</b></td></tr></table><p style="text-align: center">Gruß, Anna</p>`
	got := renderMailHTML(in, nil, false).HTML
	for _, want := range []string{"width: 100%", `bgcolor="#ffffff"`, "border-collapse: collapse", "max-width: 600px",
		"padding: 12px 24px", "color: #1a73e8", "font-size: 18px", `<font color="red">`, "<b>Muster GmbH</b>",
		"text-align: center", "Gruß, Anna"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q lost from %q", want, got)
		}
	}
}

func TestRenderMailHTMLLinksAskFirst(t *testing.T) {
	in := `<a href="https://c.gle/AbC?x=1&amp;y=2" target="_self" rel="opener">Mehr</a> <a href="mailto:anna@muster.example">Mail</a> <a href="#top">Oben</a>`
	got := renderMailHTML(in, nil, false).HTML
	want := `<a href="/inbox/link?url=https%3A%2F%2Fc.gle%2FAbC%3Fx%3D1%26y%3D2" target="_blank" rel="noopener noreferrer">Mehr</a>`
	if !strings.Contains(got, want) {
		t.Errorf("link = %q, want %q", got, want)
	}
	if strings.Contains(got, "mailto:") || strings.Contains(got, "#top") || strings.Count(got, "href=") != 1 {
		t.Errorf("only http(s) links are links: %q", got)
	}
}

// TestRenderMailHTMLImageMapAsksFirst: an image map's areas are links too; a cmd-click on the
// banner must not open the sender's address past the confirmation page.
func TestRenderMailHTMLImageMapAsksFirst(t *testing.T) {
	in := `<map name="m"><area shape="rect" coords="0,0,600,300" href="https://c.gle/x?u=1" target="_top">` +
		`<area shape="rect" coords="0,300,600,400" href="javascript:alert(1)"></map><img usemap="#m" src="cid:banner">`
	got := renderMailHTML(in, nil, false).HTML
	want := `href="/inbox/link?url=https%3A%2F%2Fc.gle%2Fx%3Fu%3D1" target="_blank" rel="noopener noreferrer"`
	if !strings.Contains(got, want) || strings.Count(got, "href=") != 1 || strings.Contains(got, "_top") ||
		strings.Contains(got, "javascript") {
		t.Errorf("areas: %q", got)
	}
}

// TestRenderMailHTMLButtonColour: a button coloured with the background shorthand keeps its
// colour (its text is white); a background with an image loses it all.
func TestRenderMailHTMLButtonColour(t *testing.T) {
	in := `<a href="https://muster.example/sale" style="background:#1a73e8;color:#fff;padding:10px 20px">Zum Angebot</a>` +
		`<table><tr><td style="background: rgb(244, 244, 244)">a</td>` +
		`<td style="background: #fff url(https://t.example/p.gif) no-repeat">b</td></tr></table>`
	got := renderMailHTML(in, nil, false).HTML
	for _, want := range []string{"background: #1a73e8", "color: #fff", "background: rgb(244, 244, 244)"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q lost from %q", want, got)
		}
	}
	if strings.Contains(got, "url(") || strings.Contains(got, "t.example") {
		t.Errorf("an image survived: %q", got)
	}
}

// TestRenderMailHTMLFluidTables: a newsletter's table of a fixed width becomes as wide as the frame
// up to that width (a table's width attribute wins over max-width, so it would not fit a phone).
func TestRenderMailHTMLFluidTables(t *testing.T) {
	cases := []struct{ in, want string }{
		{`<table width="600"><tr><td>x</td></tr></table>`, `<table style="width: 100%; max-width: 600px">`},
		{`<table width="600" style="background-color: #fff"><tr><td>x</td></tr></table>`,
			`<table style="background-color: #fff; width: 100%; max-width: 600px">`},
		{`<table style="width: 640px; max-width: 600px"><tr><td>x</td></tr></table>`,
			`<table style="max-width: 600px; width: 100%">`},
		{`<table width="100%"><tr><td>x</td></tr></table>`, `<table width="100%">`},
		{`<table><tr><td>x</td></tr></table>`, `<table>`},
	}
	for _, c := range cases {
		if got := renderMailHTML(c.in, nil, false).HTML; !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", c.in, got, c.want)
		}
	}
}

func TestRenderMailHTMLImages(t *testing.T) {
	pixel := tinyPNG(t)
	in := `<img src="https://t.example/open.gif" width="1" height="1"><img src="http://shop.example/hero.jpg" alt="Hero">` +
		`<img src="cid:logo@muster.example"><img src="cid:missing@muster.example"><img src="` + pixel + `">`
	inline := map[string]string{"logo@muster.example": pixel}

	blocked := renderMailHTML(in, inline, false)
	if blocked.RemoteImages != 2 || strings.Contains(blocked.HTML, "t.example") || strings.Contains(blocked.HTML, "shop.example") {
		t.Errorf("blocked: %d remote, %q", blocked.RemoteImages, blocked.HTML)
	}
	if strings.Count(blocked.HTML, `src="data:image/png;base64,`) != 2 || strings.Contains(blocked.HTML, "cid:") {
		t.Errorf("inline images: %q", blocked.HTML)
	}
	shown := renderMailHTML(in, inline, true)
	if shown.RemoteImages != 2 || !strings.Contains(shown.HTML, `src="https://t.example/open.gif"`) ||
		!strings.Contains(shown.HTML, `src="https://shop.example/hero.jpg"`) {
		t.Errorf("shown: %q", shown.HTML)
	}
}

func TestInlineImagesTakesRasterOnly(t *testing.T) {
	pixel, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(tinyPNG(t), "data:image/png;base64,"))
	b := "REL42"
	raw := "From: Muster GmbH <news@muster.example>\r\nTo: anna@muster.example\r\nSubject: News\r\nMIME-Version: 1.0\r\n" +
		"Content-Type: multipart/related; boundary=" + b + "\r\n\r\n" +
		"--" + b + "\r\nContent-Type: text/html; charset=utf-8\r\n\r\n<img src=\"cid:logo\"><img src=\"cid:fake\">\r\n" +
		"--" + b + "\r\nContent-Type: image/png\r\nContent-ID: <logo>\r\nContent-Transfer-Encoding: base64\r\n\r\n" +
		base64.StdEncoding.EncodeToString(pixel) + "\r\n" +
		"--" + b + "\r\nContent-Type: image/png\r\nContent-ID: <fake>\r\n\r\n<svg onload=alert(1)></svg>\r\n" +
		"--" + b + "--\r\n"
	env, err := readEnvelope([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	got := renderMailHTML(env.HTML, inlineImages(env), false).HTML
	if strings.Count(got, `src="data:image/png;base64,`) != 1 || strings.Contains(got, "svg") {
		t.Errorf("got %q", got)
	}
}

func TestMailFrameCSP(t *testing.T) {
	for _, images := range []bool{false, true} {
		csp := MailFrameCSP(images)
		for _, want := range []string{"sandbox allow-popups allow-popups-to-escape-sandbox;", "default-src 'none'",
			"form-action 'none'", "base-uri 'none'", "frame-ancestors 'self'"} {
			if !strings.Contains(csp, want) {
				t.Errorf("images=%v: %q lacks %q", images, csp, want)
			}
		}
		if strings.Contains(csp, "allow-scripts") || strings.Contains(csp, "allow-same-origin") || strings.Contains(csp, "script-src") {
			t.Errorf("images=%v: %q", images, csp)
		}
		if strings.Contains(csp, "https:") != images {
			t.Errorf("images=%v: %q", images, csp)
		}
	}
}

func TestHTMLHandler(t *testing.T) {
	me := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	inbox := &fakeInbox{html: HTMLBody{HTML: "<p>Hallo Anna</p>", RemoteImages: 1}}
	h := http.NewServeMux()
	Mount(h, httpx.Chain{}, NewServer(inbox, &fakeLinker{}, discard), discard)
	serve := func(path string, withScope bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", path, nil)
		if withScope {
			req = req.WithContext(scope.With(req.Context(), me))
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	rec := serve("/api/mail/emails/"+uuid.NewString()+"/html?images=1", true)
	hd := rec.Header()
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "<p>Hallo Anna</p>") ||
		hd.Get("Content-Security-Policy") != MailFrameCSP(true) || hd.Get("X-Frame-Options") != "SAMEORIGIN" ||
		hd.Get("Cache-Control") != "private, no-store" || hd.Get("Referrer-Policy") != "no-referrer" ||
		!strings.HasPrefix(hd.Get("Content-Type"), "text/html") {
		t.Fatalf("%d %v %q", rec.Code, hd, rec.Body.String())
	}
	if rec := serve("/api/mail/emails/"+uuid.NewString()+"/html", false); rec.Code != http.StatusUnauthorized {
		t.Errorf("no scope: %d", rec.Code)
	}
	inbox.html, inbox.err = HTMLBody{}, ErrNotFound
	if rec := serve("/api/mail/emails/"+uuid.NewString()+"/html", true); rec.Code != http.StatusNotFound ||
		strings.Contains(rec.Body.String(), "Hallo") {
		t.Errorf("another's: %d %q", rec.Code, rec.Body.String())
	}
	inbox.err = nil
	if rec := serve("/api/mail/emails/"+uuid.NewString()+"/html", true); rec.Code != http.StatusNotFound {
		t.Errorf("no html: %d", rec.Code)
	}
}

// tinyPNG is a 1×1 PNG as a data: URI.
func tinyPNG(t *testing.T) string {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

// TestRenderMailHTMLHeight: the frame is sized by a guess of the page's height: a receipt is
// short, a newsletter with a banner tall, a long text taller still, within the bound.
func TestRenderMailHTMLHeight(t *testing.T) {
	receipt := renderMailHTML(`<h2>Ihre Bestellung</h2><p>Nr. 1234</p><table><tr><td>Stuhl</td><td>99,00</td></tr>`+
		`<tr><td>Lampe</td><td>18,00</td></tr></table>`, nil, false).Height
	news := renderMailHTML(`<table width="600"><tr><td><img src="https://t.example/b.png" width="1200" height="400"></td></tr>`+
		`<tr><td><h1>Neues</h1><p>Hallo Anna</p></td><td><p>rechts</p></td></tr></table>`, nil, false).Height
	long := renderMailHTML("<p>"+strings.Repeat("Gruß von Muster GmbH. ", 400)+"</p>", nil, false).Height
	huge := renderMailHTML(strings.Repeat(`<img height="5000">`, 10), nil, false).Height
	if receipt < 100 || receipt > 260 || news < 250 || news > 400 || long <= news || huge != maxHeightGuess {
		t.Errorf("receipt %d, news %d, long %d, huge %d", receipt, news, long, huge)
	}
}
