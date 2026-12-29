package share

import (
	"fmt"
	"html/template"
	"io"
	"time"
)

// The recipient's page: self-contained HTML, no script, no image, no external resource (own CSP).
// Downloads are form POSTs, so link scanners and previewers that fetch the page do not count as
// downloads and never receive a file.
var pageTmpl = template.Must(template.New("page").Funcs(template.FuncMap{
	"size": humanSize,
	"date": func(t time.Time) string { return t.Format("02.01.2006, 15:04") },
}).Parse(`<!doctype html>
<html lang="{{.T.Lang}}"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex, nofollow"><meta name="referrer" content="no-referrer">
<title>{{if .Page}}{{.Page.Title}}{{else}}{{.Heading}}{{end}}</title>
<style>
:root{color-scheme:light dark;--bg:#f6f5f1;--card:#fff;--fg:#1f2125;--mut:#5f6268;--line:#e3e1da;--acc:#1d5c4d;--warn:#8b0000}
@media (prefers-color-scheme:dark){:root{--bg:#16171a;--card:#202226;--fg:#ececea;--mut:#a3a6ad;--line:#33363c;--acc:#7cc4b0;--warn:#f19999}}
*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--fg);font:15px/1.5 system-ui,-apple-system,"Segoe UI",sans-serif}
main{max-width:680px;margin:0 auto;padding:24px 16px 48px}h1{font-size:22px;margin:0 0 6px}
.meta{color:var(--mut);font-size:13px;margin:0 0 16px}.card{background:var(--card);border:1px solid var(--line);border-radius:10px;padding:14px 16px;margin:0 0 14px}
.note{white-space:pre-wrap;margin:0}ul{list-style:none;margin:0;padding:0}li{display:flex;gap:12px;align-items:center;justify-content:space-between;padding:10px 0;border-top:1px solid var(--line)}
li:first-child{border-top:0}.t{min-width:0;overflow-wrap:anywhere}.s{color:var(--mut);font-size:12px}
form{margin:0}button{font:inherit;cursor:pointer;border:1px solid var(--acc);background:var(--acc);color:var(--card);border-radius:8px;padding:7px 12px;white-space:nowrap}
button.ghost{background:transparent;color:var(--acc)}input{font:inherit;padding:8px 10px;border:1px solid var(--line);border-radius:8px;background:var(--bg);color:var(--fg);width:100%;max-width:260px}
label{display:block;margin:0 0 6px}.err{color:var(--warn)}.foot{color:var(--mut);font-size:12px}
</style></head><body><main>
{{if .Page}}{{with .Page}}<h1>{{.Title}}</h1>
<p class="meta">{{$.T.For}}: <strong>{{.Recipient}}</strong> · {{$.T.ValidUntil}} {{date .ExpiresAt}}</p>
{{if .Note}}<div class="card"><p class="note">{{.Note}}</p></div>{{end}}
<div class="card"><h2 style="font-size:16px;margin:0 0 6px">{{$.T.Files}}</h2>
{{if .Items}}<ul>{{range .Items}}<li><div class="t">{{.Title}}<div class="s">{{.Filename}} · {{size .Size}}</div></div>
<form method="post" action="{{$.Base}}/files/{{.ID}}"><button type="submit">{{$.T.Download}}</button></form></li>{{end}}</ul>
{{if gt (len .Items) 1}}<form method="post" action="{{$.Base}}/all.zip" style="margin-top:12px"><button type="submit" class="ghost">{{$.T.DownloadAll}}</button></form>{{end}}
{{else}}<p class="s">{{$.T.Empty}}</p>{{end}}</div>
<p class="foot">{{$.T.Privacy}}{{if .Watermark}} {{$.T.Watermark}}{{end}}</p>{{end}}
{{else if .PIN}}<h1>{{.T.PINTitle}}</h1>
<div class="card"><form method="post" action="{{.Base}}/unlock"><label for="pin">{{.T.PINLabel}}</label>
<input id="pin" name="pin" type="password" autocomplete="off" required maxlength="32" autofocus>
{{if .Wrong}}<p class="err">{{.T.PINWrong}}</p>{{end}}<p style="margin:12px 0 0"><button type="submit">{{.T.PINSubmit}}</button></p></form></div>
<p class="foot">{{.T.Privacy}}</p>
{{else}}<h1>{{.Heading}}</h1><div class="card"><p style="margin:0">{{.Text}}</p></div>{{end}}
</main></body></html>
`))

type pageData struct {
	T       pageTexts
	Base    string
	Page    *Page
	PIN     bool
	Wrong   bool
	Heading string
	Text    string
}

func writePage(w io.Writer, d pageData) error { return pageTmpl.Execute(w, d) }

func humanSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n>>10)
	}
	return fmt.Sprintf("%d B", n)
}
