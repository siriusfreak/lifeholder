package emergency

import (
	"context"
	"fmt"
	"html/template"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Binder languages: the UI's two plus German, for a Notar, a bank or a helper who reads no Russian.
var BinderLangs = []string{"ru", "en", "de"}

// Whose narrows the binder.
const (
	WhoseAll     = "all"     // everything the caller sees: own items and the other member's shared ones
	WhoseMine    = "mine"    // the caller's own items
	WhosePartner = "partner" // the other member's shared (or released) items
)

// Binder is one printable binder.
type Binder struct {
	Lang        string
	GeneratedAt time.Time
	Viewer      string
	Owners      []string
	Sections    []BinderSection
	Releases    []Release
	// HasPrivate: some items are visible to the caller only (their own, not shared yet).
	HasPrivate bool
	Count      int
}

// BinderSection is one section with its items.
type BinderSection struct {
	Section Section
	Items   []Item
}

// Binder builds the caller's binder. Only marked items exist; RLS shows the caller their own and the
// other member's household ones — never the other member's private ones, never mail.
func (s *Service) Binder(ctx context.Context, sc scope.Scope, lang, whose string) (Binder, error) {
	if !slices.Contains(BinderLangs, lang) {
		return Binder{}, fmt.Errorf("%w: lang", ErrInvalid)
	}
	if whose == "" {
		whose = WhoseAll
	}
	if whose != WhoseAll && whose != WhoseMine && whose != WhosePartner {
		return Binder{}, fmt.Errorf("%w: whose", ErrInvalid)
	}
	b := Binder{Lang: lang, GeneratedAt: s.now().In(s.loc)}
	var items []Item
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if b.Viewer, _, err = self(ctx, tx); err != nil {
			return err
		}
		if items, err = listItems(ctx, tx, sc.UserID, whose == WhoseMine); err != nil {
			return err
		}
		b.Releases, err = openReleases(ctx, tx)
		return err
	})
	if err != nil {
		return Binder{}, err
	}
	bySection := map[Section][]Item{}
	for _, it := range items {
		if whose == WhosePartner && it.Mine {
			continue
		}
		bySection[it.Section] = append(bySection[it.Section], it)
		if !slices.Contains(b.Owners, it.OwnerName) {
			b.Owners = append(b.Owners, it.OwnerName)
		}
		if it.Visibility == scope.Private {
			b.HasPrivate = true
		}
		b.Count++
	}
	for _, sec := range Sections {
		b.Sections = append(b.Sections, BinderSection{Section: sec, Items: bySection[sec]})
	}
	return b, nil
}

// WriteBinderHTML renders a self-contained printable page (no scripts, no external resources).
func WriteBinderHTML(w io.Writer, b Binder) error {
	d := dict(b.Lang)
	t := func(k string) string {
		if v, ok := d[k]; ok {
			return v
		}
		return k
	}
	funcs := template.FuncMap{
		"t":       t,
		"section": func(s Section) string { return t("section." + string(s)) },
		"label":   func(k string) string { return t("field." + k) },
		"value":   func(f Field) string { return fieldText(f, b.Lang, d) },
		"date":    func(tm time.Time) string { return dateText(tm, b.Lang) },
		"stale":   func(it Item) bool { return !it.Manual && b.GeneratedAt.Sub(it.AsOf) > 45*24*time.Hour },
		"many":    func() bool { return len(b.Owners) > 1 },
		"hasAny":  func() bool { return b.Count > 0 },
		"steps":   func() []legalStep { return legalSteps(b.Lang) },
		"join":    strings.Join,
	}
	tpl, err := template.New("binder").Funcs(funcs).Parse(binderTemplate)
	if err != nil {
		return err
	}
	return tpl.Execute(w, b)
}

func dateText(t time.Time, lang string) string {
	switch lang {
	case "en":
		return t.Format("2 Jan 2006")
	default:
		return t.Format("02.01.2006")
	}
}

// fieldText formats a field's value for the binder's language.
func fieldText(f Field, lang string, d map[string]string) string {
	tr := func(k, fallback string) string {
		if v, ok := d[k]; ok {
			return v
		}
		return fallback
	}
	switch fieldTypes[f.Key] {
	case TypeDate:
		if t, err := time.Parse("2006-01-02", f.Value); err == nil {
			return dateText(t, lang)
		}
	case TypeMoney:
		num, cur, _ := strings.Cut(f.Value, " ")
		if v, err := decimal.NewFromString(num); err == nil {
			s := v.StringFixed(2)
			if lang != "en" {
				s = strings.Replace(s, ".", ",", 1)
			}
			if cur == "EUR" {
				return s + " €"
			}
			return s + " " + cur
		}
	case TypeEnum:
		return tr("enum."+f.Key+"."+f.Value, tr("enum.any."+f.Value, f.Value))
	case TypeNotice:
		parts := strings.Fields(f.Value)
		if len(parts) >= 2 {
			s := parts[0] + " " + tr("unit."+parts[1], parts[1])
			if len(parts) == 3 {
				s += " " + tr("unit.monthend", "")
			}
			return strings.TrimSpace(s)
		}
	}
	return f.Value
}

type legalStep struct {
	Title, Text, Cite string
}

const binderTemplate = `<!doctype html>
<html lang="{{.Lang}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex">
<title>{{t "title"}} — {{date .GeneratedAt}}</title>
<style>
:root { color-scheme: light; }
* { box-sizing: border-box; }
body { font: 11pt/1.45 system-ui, -apple-system, "Segoe UI", Roboto, "Helvetica Neue", Arial, sans-serif; color: #111;
  background: #fff; margin: 0 auto; max-width: 52rem; padding: 1.5rem 1rem 3rem; }
h1 { font-size: 1.7rem; margin: 0 0 .25rem; }
h2 { font-size: 1.15rem; margin: 1.6rem 0 .5rem; padding-bottom: .2rem; border-bottom: 2px solid #111; break-after: avoid; }
.meta { color: #444; margin: 0 0 1rem; }
.warn { border: 2px solid #111; padding: .6rem .8rem; margin: 1rem 0; }
.release { background: #f3f3f3; padding: .5rem .8rem; margin: .5rem 0; }
.item { border: 1px solid #bbb; border-radius: 4px; padding: .5rem .7rem; margin: .45rem 0; break-inside: avoid; }
.item h3 { font-size: 1rem; margin: 0 0 .2rem; }
.owner { font-weight: normal; color: #555; font-size: .85rem; }
.flag { display: inline-block; font-size: .75rem; border: 1px solid #777; border-radius: 3px; padding: 0 .3rem; margin-left: .3rem; color: #333; }
dl { display: grid; grid-template-columns: minmax(8rem, max-content) 1fr; gap: .1rem .8rem; margin: .2rem 0 0; }
dt { color: #555; }
dd { margin: 0; overflow-wrap: anywhere; }
.note { margin: .35rem 0 0; white-space: pre-wrap; }
.empty { color: #777; font-style: italic; margin: .2rem 0; }
ol.steps { padding-left: 1.2rem; }
ol.steps li { margin: .35rem 0; break-inside: avoid; }
.cite { color: #555; font-size: .85rem; }
.numbers { display: flex; flex-wrap: wrap; gap: .4rem 1.5rem; margin: .3rem 0 .6rem; }
.numbers b { font-size: 1.15rem; }
footer { margin-top: 2rem; color: #555; font-size: .85rem; border-top: 1px solid #bbb; padding-top: .5rem; }
@media (max-width: 30rem) { dl { grid-template-columns: 1fr; } dt { margin-top: .2rem; } }
@media print { body { padding: 0; max-width: none; } a { color: inherit; text-decoration: none; } @page { margin: 15mm; } }
</style>
</head>
<body>
<h1>{{t "title"}}</h1>
<p class="meta">{{t "subtitle"}}{{if .Owners}} · {{join .Owners ", "}}{{end}} · {{t "generated"}} {{date .GeneratedAt}}</p>
<div class="warn">{{t "nopw"}}</div>
{{range .Releases}}<p class="release">{{t "release.open"}} {{.OwnerName}}: {{date .ReleasedAt}} ({{t "release.away"}} {{date .LastSeenAt}}).</p>{{end}}
{{if .HasPrivate}}<p class="meta">{{t "private.hint"}}</p>{{end}}
{{if not hasAny}}<p class="empty">{{t "empty"}}</p>{{end}}

<h2>{{section "contacts"}}</h2>
<div class="numbers"><span><b>112</b> {{t "num.112"}}</span><span><b>110</b> {{t "num.110"}}</span><span><b>116 117</b> {{t "num.116117"}}</span></div>
{{range .Sections}}{{if eq .Section "contacts"}}{{range .Items}}{{template "item" .}}{{end}}{{end}}{{end}}

<h2>{{t "steps.title"}}</h2>
<ol class="steps">{{range steps}}<li><b>{{.Title}}.</b> {{.Text}} <span class="cite">({{.Cite}})</span></li>{{end}}</ol>
<p class="cite">{{t "steps.disclaimer"}}</p>

{{range .Sections}}{{if ne .Section "contacts"}}{{if .Items}}
<h2>{{section .Section}}</h2>
{{range .Items}}{{template "item" .}}{{end}}
{{end}}{{end}}{{end}}

<footer>{{t "footer"}}</footer>
</body>
</html>
{{define "item"}}<div class="item">
<h3>{{.Title}}{{if many}} <span class="owner">· {{.OwnerName}}</span>{{end}}{{if .Gone}}<span class="flag">{{t "flag.gone"}}</span>{{end}}{{if stale .}}<span class="flag">{{t "flag.asof"}} {{date .AsOf}}</span>{{end}}</h3>
{{if .Fields}}<dl>{{range .Fields}}<dt>{{label .Key}}</dt><dd>{{value .}}</dd>{{end}}</dl>{{end}}
{{if .Location}}<p class="note"><b>{{t "location"}}:</b> {{.Location}}</p>{{end}}
{{if .Note}}<p class="note"><b>{{t "note"}}:</b> {{.Note}}</p>{{end}}
</div>{{end}}`
