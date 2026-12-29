package server

import (
	"github.com/siriusfreak/lifeholder/internal/tax"
	"github.com/siriusfreak/lifeholder/internal/taxbescheid"
	"github.com/siriusfreak/lifeholder/internal/taxextras"
	"github.com/siriusfreak/lifeholder/internal/taxinsurance"
	"github.com/siriusfreak/lifeholder/internal/taxpurchases"
	"github.com/siriusfreak/lifeholder/internal/taxtrips"
	"github.com/siriusfreak/lifeholder/internal/taxunterhalt"
	"github.com/siriusfreak/lifeholder/internal/taxworkroom"
)

// wireTax builds the tax module. Every source is the tax module's own consumer port; leave a
// provider that is not wired (yet) nil — tax then reports that source as "not connected" and works
// with what it has. Use a nil interface, not a typed nil pointer.
//
//   - Wages:    payroll (AnnualWages per person/year: Lohnsteuerbescheinigung or summed payslips)
//   - Workdays: calendar (office / home-office days, commute km)
//   - Capital:  none; de:capital_kap comes from invest's German capital-tax ledger (UseCapitalTax)
//   - Documents: documents (documents tagged tax-relevant for a year)
//   - Subscriptions: subscriptions (insurances and phone/internet marked for tax)
//   - MailPurchases, DocPurchases, Outflows, ReceiptMatches: the purchase register's providers
//     (mail payables, documents, finance bookings and the receipt matcher's verdicts)
//   - InsuranceSubs: subscriptions (insurance and Vorsorge subscriptions with their charges) for the
//     insurance register, which also reads Outflows, MailPurchases and DocPurchases (insurer
//     bookings, mail and documents; documents' transcriptions only for the insurance-document pass)
//   - FX: fx (ECB reference rates, fx/port.Reader): a foreign-currency purchase without an EUR
//     booking counts at the fixing of its day (§9.72); without a fixing it waits for a manual amount.
//   - refs: the refs registry (late-bound) for evidence titles and links; sharer: mail's receipt
//     share for "share the receipt" on an accepted purchase line.
//
// The LLM layer of the purchase classification is on with TAX_CLASSIFY_ENABLED=true (default on
// in dev builds), model TAX_CLASSIFY_MODEL, at most TAX_CLASSIFY_MAX_LINES_PER_DAY lines per owner
// and day; spend counts against LLM_DAILY_BUDGET_USD. Its component registers Module.EventHandler()
// with the dispatcher and tax.ExtractionDerived / tax.DocumentDerived with mail and documents.
func wireTax(d wireDeps, src tax.Sources, refs tax.RefResolver, sharer tax.ExtractionShare) (*tax.Module, error) {
	deps := tax.Deps{
		DB:        d.Pools.ForModule(),
		Publisher: d.Publisher,
		Jobs:      d.Jobs,
		Sources:   src,
		Clock:     clockFunc(d.Now),
		Logger:    d.Logger,
		Classify:  taxClassifyConfig(d.Getenv, d.Cfg.LLMDailyBudgetUSD.InexactFloat64()),
		Location:  d.Loc,
		Refs:      refs,
		Sharer:    sharer,
		Planner:   d.Planner,
		Regions:   d.Regions,
	}
	if ex := d.OptionalExtractor(); ex != nil {
		deps.Extractor = ex
	}
	if d.Accountant != nil {
		deps.Spend = d.Accountant
	}
	m, err := tax.NewModule(deps)
	if err != nil {
		return nil, err
	}
	// The tax modules the core reads through their ports (ARCH §4.3).
	m.Service().WithWorkroom(taxworkroom.Store{})          // the Arbeitszimmer setups (§9.74)
	m.Service().WithNotices(taxbescheid.Store{})           // the Steuerbescheide (§9.37)
	m.Service().WithUnterhalt(taxunterhalt.Store{})        // the Unterhalt register and donations (§9.35)
	m.Service().WithTrips(taxtrips.Store{})                // the trips register (§9.38)
	m.Service().WithInsurance(taxinsurance.Store{})        // the insurance register (§9.73)
	m.Service().WithExtras(taxextras.Store{})              // the Nebenkosten statements and care entries (§9.34, §9.36)
	m.Service().WithPurchaseRegister(taxpurchases.Store{}) // the purchase register (§9.70)
	return m, nil
}

// taxDocumentDerived and taxExtractionDerived are the tax hooks documents and mail call when a
// document or a mail extraction changes visibility or goes: the purchase and insurance rows built
// from it follow, in taxpurchases's and taxinsurance's stores.
func taxDocumentDerived() tax.DocumentDerived {
	return tax.DocumentDerived{Purchases: taxpurchases.Store{}, Insurance: taxinsurance.Store{}}
}

func taxExtractionDerived() tax.ExtractionDerived {
	return tax.ExtractionDerived{Purchases: taxpurchases.Store{}, Insurance: taxinsurance.Store{}}
}
