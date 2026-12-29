package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/documents"
	"github.com/siriusfreak/lifeholder/internal/documents/parsebox"
	"github.com/siriusfreak/lifeholder/internal/emergency"
	"github.com/siriusfreak/lifeholder/internal/share"
	"github.com/siriusfreak/lifeholder/internal/tax"
	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// wireShare builds the share links (§9.45): documents in the caller's scope, the emergency binder and
// the tax sheet as summaries (each only when its unit is built: em, tx nil otherwise), to-dos for
// expired and locked links.
func wireShare(d wireDeps, docs *documents.Service, em *emergency.Service, tx *tax.Service, tasks share.Tasks) (*share.Module, error) {
	var summaries []share.Summaries
	if em != nil {
		summaries = append(summaries, shareBinder{em: em})
	}
	if tx != nil {
		summaries = append(summaries, shareTaxSheet{tax: tx})
	}
	return share.New(share.Deps{DB: d.Pools.ForModule(), Publisher: d.Publisher, Jobs: d.Jobs,
		Documents: shareDocuments{docs: docs}, Summaries: summaries,
		Tasks: tasks, Stamper: shareStamper{}, PublicOrigin: d.Cfg.PublicOrigin, Clock: clockFunc(d.Now), Location: d.Loc, Logger: d.Logger})
}

// shareStamper stamps shared documents in the documents module's parse worker (§9.49): a stored
// file is untrusted, and pdfcpu on it could take the pod's memory in this process.
type shareStamper struct{}

func (shareStamper) Stamp(ctx context.Context, pdf []byte, text, desc string) ([]byte, error) {
	return parsebox.Stamp(ctx, pdf, text, desc)
}

func (shareStamper) ImageToPDF(ctx context.Context, img []byte) ([]byte, error) {
	return parsebox.ImageToPDF(ctx, img)
}

// shareDocuments reads documents in the caller's scope (RLS: own and household ones).
type shareDocuments struct{ docs *documents.Service }

func shareDocErr(err error) error {
	switch {
	case errors.Is(err, documents.ErrNotFound):
		return share.ErrNotFound
	case errors.Is(err, documents.ErrInvalid):
		return fmt.Errorf("%w: %v", share.ErrInvalid, err)
	}
	return err
}

func shareDocInfo(d documents.Document) share.DocInfo {
	out := share.DocInfo{ID: d.ID, OwnerID: d.OwnerID, Shared: d.Visibility == scope.Household, Title: d.Label(),
		Filename: d.Filename, MIMEType: d.MIMEType, Size: d.SizeBytes, Date: d.DocumentDate,
		FromMail: d.Source == documents.SourceGmail}
	if d.DocType != nil {
		out.DocType = *d.DocType
	}
	if d.Issuer != nil {
		out.Issuer = *d.Issuer
	}
	return out
}

func (a shareDocuments) Find(ctx context.Context, sc scope.Scope, f share.DocFilter) ([]share.DocInfo, error) {
	if f.TaxYear > 0 {
		tds, err := a.docs.TaxDocuments(ctx, sc, f.TaxYear)
		if err != nil {
			return nil, shareDocErr(err)
		}
		out := []share.DocInfo{}
		for i := len(tds) - 1; i >= 0 && len(out) < f.Limit; i-- {
			if f.DocType != "" && tds[i].DocType != f.DocType {
				continue
			}
			d, err := a.docs.Get(ctx, sc, tds[i].ID)
			if errors.Is(err, documents.ErrNotFound) {
				continue
			}
			if err != nil {
				return nil, err
			}
			out = append(out, shareDocInfo(d))
		}
		return out, nil
	}
	page, err := a.docs.List(ctx, sc, documents.ListFilter{Query: f.Query, DocType: f.DocType, Limit: f.Limit})
	if err != nil {
		return nil, shareDocErr(err)
	}
	out := make([]share.DocInfo, 0, len(page.Items))
	for _, d := range page.Items {
		out = append(out, shareDocInfo(d))
	}
	return out, nil
}

func (a shareDocuments) Get(ctx context.Context, sc scope.Scope, id uuid.UUID) (share.DocInfo, error) {
	d, err := a.docs.Get(ctx, sc, id)
	if err != nil {
		return share.DocInfo{}, shareDocErr(err)
	}
	return shareDocInfo(d), nil
}

func (a shareDocuments) Open(ctx context.Context, sc scope.Scope, id uuid.UUID) (io.ReadCloser, error) {
	c, err := a.docs.Open(ctx, sc, id)
	if err != nil {
		return nil, shareDocErr(err)
	}
	return c.Body, nil
}

// shareBinder offers the caller's emergency binder (§9.39): «mine» (own items) and, when the spouse has
// shared items, «all». It never holds mail or a credential by construction.
type shareBinder struct{ em *emergency.Service }

func (shareBinder) Kind() string { return share.SummaryBinder }

func (a shareBinder) Options(ctx context.Context, sc scope.Scope, locale string) ([]share.SummaryOption, error) {
	mine, err := a.em.Binder(ctx, sc, "de", emergency.WhoseMine)
	if err != nil {
		return nil, err
	}
	all, err := a.em.Binder(ctx, sc, "de", emergency.WhoseAll)
	if err != nil {
		return nil, err
	}
	var out []share.SummaryOption
	if mine.Count > 0 {
		out = append(out, share.SummaryOption{Kind: share.SummaryBinder, Key: emergency.WhoseMine,
			Label: texts.Message("emergency_binder_mine_only").Pick(i18n.Locale(locale))})
	}
	if all.Count > mine.Count {
		out = append(out, share.SummaryOption{Kind: share.SummaryBinder, Key: emergency.WhoseAll,
			Label: texts.Message("emergency_binder_everything_i_see").Pick(i18n.Locale(locale))})
	}
	return out, nil
}

func (a shareBinder) Render(ctx context.Context, sc scope.Scope, key, lang string) (share.Rendered, error) {
	if key != emergency.WhoseMine && key != emergency.WhoseAll {
		return share.Rendered{}, fmt.Errorf("%w: binder", share.ErrInvalid)
	}
	b, err := a.em.Binder(ctx, sc, lang, key)
	if errors.Is(err, emergency.ErrInvalid) {
		return share.Rendered{}, fmt.Errorf("%w: binder", share.ErrInvalid)
	}
	if err != nil {
		return share.Rendered{}, err
	}
	if b.Count == 0 {
		return share.Rendered{}, fmt.Errorf("%w: the binder is empty", share.ErrInvalid)
	}
	var buf bytes.Buffer
	if err := emergency.WriteBinderHTML(&buf, b); err != nil {
		return share.Rendered{}, err
	}
	return share.Rendered{Title: "Notfallordner", HTML: buf.Bytes(),
		Filename: fmt.Sprintf("notfallordner-%s.html", b.GeneratedAt.Format("2006-01-02"))}, nil
}

// shareTaxSheet offers the filling sheet of each tax year the caller sees (German only).
type shareTaxSheet struct{ tax *tax.Service }

func (shareTaxSheet) Kind() string { return share.SummaryTaxSheet }

func (a shareTaxSheet) Options(ctx context.Context, sc scope.Scope, locale string) ([]share.SummaryOption, error) {
	ys, err := a.tax.ListYears(ctx, sc)
	if err != nil {
		return nil, err
	}
	out := make([]share.SummaryOption, 0, len(ys))
	for _, y := range ys {
		out = append(out, share.SummaryOption{Kind: share.SummaryTaxSheet, Key: strconv.Itoa(y.Year),
			Label: texts.Message("tax_filling_sheet").Sprintf(y.Year).Pick(i18n.Locale(locale))})
	}
	return out, nil
}

func (a shareTaxSheet) Render(ctx context.Context, sc scope.Scope, key, _ string) (share.Rendered, error) {
	year, err := strconv.Atoi(key)
	if err != nil || year < 2000 || year > 2100 {
		return share.Rendered{}, fmt.Errorf("%w: tax year", share.ErrInvalid)
	}
	sh, persons, err := a.tax.Sheet(ctx, sc, year)
	if errors.Is(err, tax.ErrNotFound) || errors.Is(err, tax.ErrUnsupported) {
		return share.Rendered{}, fmt.Errorf("%w: tax year %d", share.ErrInvalid, year)
	}
	if err != nil {
		return share.Rendered{}, err
	}
	var buf bytes.Buffer
	if err := tax.WriteSheetHTML(&buf, sh, persons); err != nil {
		return share.Rendered{}, err
	}
	return share.Rendered{Title: fmt.Sprintf("Ausfüllhilfe Einkommensteuererklärung %d", year), HTML: buf.Bytes(),
		Filename: fmt.Sprintf("ausfuellhilfe-est-%d.html", year)}, nil
}
