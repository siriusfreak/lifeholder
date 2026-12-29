package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/documents"
	"github.com/siriusfreak/lifeholder/internal/emergency"
	"github.com/siriusfreak/lifeholder/internal/export"
	"github.com/siriusfreak/lifeholder/internal/finance"
	"github.com/siriusfreak/lifeholder/internal/inventory"
	"github.com/siriusfreak/lifeholder/internal/invest"
	"github.com/siriusfreak/lifeholder/internal/payroll"
	"github.com/siriusfreak/lifeholder/internal/receivables"
	"github.com/siriusfreak/lifeholder/internal/subscriptions"
	"github.com/siriusfreak/lifeholder/internal/tasks"
	"github.com/siriusfreak/lifeholder/internal/tax"
	"github.com/siriusfreak/lifeholder/sdk/db"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The ranks of the core's export parts (export.Part): the archive's order of tables since R1, which
// the README's table of contents and the manifest list, then the summaries (the tax sheets with the
// tax tables, the emergency binder last). A unit's part takes the rank that puts it among them.
const (
	exportRankFinance       = 10
	exportRankSubscriptions = 20
	exportRankTax           = 30
	exportRankPayroll       = 40
	exportRankInvest        = 50
	exportRankReceivables   = 60
	exportRankInventory     = 70
	exportRankTasks         = 80
	exportRankMail          = 90
	exportRankComments      = 100
	exportRankLLMLog        = 110
	exportRankEmergency     = 120
)

// wireExport builds «Экспорт архива» (§9.61): the documents and their files, the tax years a member
// can choose, and the «archive ready» to-do. Its tables and summaries are the parts the units
// contribute (export.Part, bound in the export component): one source per module that keeps member
// records (cmd/lifeholder adapts the services), the member's own mail read in their scope from the
// mail tables (mail has no exported read service; the rows are private by CHECK, §9.11), the tax
// sheet and the emergency binder as summaries.
func wireExport(d wireDeps, taxSvc *tax.Service, docs *documents.Service, todo export.Tasks) (*export.Module, error) {
	return export.New(export.Deps{DB: d.Pools.ForModule(), Publisher: d.Publisher, Jobs: d.Jobs, Blobs: d.Blobs,
		Documents: exportDocuments{svc: docs},
		Options:   exportOptions{tax: taxSvc, db: d.Pools.ScopedOnly()},
		Tasks:     todo, Clock: clockFunc(d.Now), Location: d.Loc, Logger: d.Logger})
}

func col(key string, t export.ColType, ru, en, de string) export.Column {
	return export.Column{Key: key, Type: t, Label: export.L{RU: ru, EN: en, DE: de}}
}

func shared(v scope.Visibility) bool { return v == scope.Household }

func yearRange(y int) (*time.Time, *time.Time) {
	from := time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(y, 12, 31, 0, 0, 0, 0, time.UTC)
	return &from, &to
}

// ---- finance ----

type exportFinance struct{ svc *finance.Service }

func (exportFinance) Name() string { return "finance" }

var financeAccountCols = []export.Column{
	col("id", export.TypeID, "ID", "ID", "ID"),
	col("name", export.TypeText, "Счёт", "Account", "Konto"),
	col("bank", export.TypeText, "Банк", "Bank", "Bank"),
	col("iban", export.TypeText, "IBAN", "IBAN", "IBAN"),
	col("kind", export.TypeText, "Вид", "Kind", "Art"),
	col("currency", export.TypeText, "Валюта", "Currency", "Währung"),
	col("balance", export.TypeMoney, "Остаток", "Balance", "Saldo"),
	col("balance_at", export.TypeDateTime, "Остаток на", "Balance as of", "Saldo vom"),
	col("source", export.TypeText, "Откуда", "Source", "Quelle"),
	col("created_at", export.TypeDateTime, "Добавлен", "Added", "Angelegt"),
}

var financeBookingCols = []export.Column{
	col("id", export.TypeID, "ID", "ID", "ID"),
	col("account_id", export.TypeID, "ID счёта", "Account ID", "Konto-ID"),
	col("account", export.TypeText, "Счёт", "Account", "Konto"),
	col("booking_date", export.TypeDate, "Дата", "Booking date", "Buchungstag"),
	col("value_date", export.TypeDate, "Валютирование", "Value date", "Wertstellung"),
	col("amount", export.TypeMoney, "Сумма", "Amount", "Betrag"),
	col("currency", export.TypeText, "Валюта", "Currency", "Währung"),
	col("counterparty", export.TypeText, "Получатель/плательщик", "Counterparty", "Empfänger/Zahler"),
	col("counterparty_iban", export.TypeText, "IBAN контрагента", "Counterparty IBAN", "IBAN Gegenseite"),
	col("purpose", export.TypeText, "Назначение", "Purpose", "Verwendungszweck"),
	col("merchant", export.TypeText, "Продавец", "Merchant", "Händler"),
	col("category", export.TypeText, "Категория", "Category", "Kategorie"),
	col("tax_tag", export.TypeText, "Налоговая метка", "Tax tag", "Steuer-Markierung"),
	col("is_transfer", export.TypeBool, "Перевод", "Transfer", "Umbuchung"),
	col("creditor_id", export.TypeText, "Gläubiger-ID", "Creditor ID", "Gläubiger-ID"),
	col("mandate_ref", export.TypeText, "Мандат", "Mandate", "Mandatsreferenz"),
	col("source", export.TypeText, "Откуда", "Source", "Quelle"),
}

func (a exportFinance) Export(ctx context.Context, sc scope.Scope, q export.Query, out export.Sink) error {
	accounts, err := a.svc.ListAccounts(ctx, sc, finance.ListAll)
	if err != nil {
		return err
	}
	rows, err := out.Table(export.TableSpec{Name: "finance/accounts", Title: export.L{RU: "Счета", EN: "Accounts", DE: "Konten"},
		Columns: financeAccountCols})
	if err != nil {
		return err
	}
	for _, x := range accounts {
		if err := rows.Add(export.Row{OwnerID: x.OwnerID, Shared: shared(x.Visibility), Values: []any{x.ID, x.Name, x.BankName,
			x.IBAN, x.Kind, x.Currency, x.Balance, x.BalanceAt, x.Source, x.CreatedAt}}); err != nil {
			return err
		}
	}
	title := export.L{RU: "Движения по счетам", EN: "Bookings", DE: "Buchungen"}
	f := finance.TxFilter{Scope: finance.ListAll, Limit: 500}
	if q.TaxOnly() {
		f.From, f.To = yearRange(q.Year)
		title = export.L{RU: "Движения с налоговой меткой", EN: "Tax-tagged bookings", DE: "Steuerlich markierte Buchungen"}
	}
	rows, err = out.Table(export.TableSpec{Name: "finance/bookings", Title: title, Columns: financeBookingCols})
	if err != nil {
		return err
	}
	for {
		page, err := a.svc.ListTransactions(ctx, sc, f)
		if err != nil {
			return err
		}
		for _, x := range page.Items {
			if q.TaxOnly() && x.TaxTag == "" {
				continue
			}
			merchant := x.MerchantName
			if merchant == "" {
				merchant = x.MerchantKey
			}
			if err := rows.Add(export.Row{OwnerID: x.OwnerID, Shared: shared(x.Visibility), Values: []any{x.ID, x.AccountID,
				x.AccountName, x.BookingDate, x.ValueDate, x.Amount, x.Currency, x.Counterparty, x.CounterpartyIBAN, x.Purpose,
				merchant, x.CategoryKey, x.TaxTag, x.IsTransfer, x.CreditorID, x.MandateRef, x.Source}}); err != nil {
				return err
			}
		}
		if page.NextCursor == "" {
			return nil
		}
		f.Cursor = page.NextCursor
	}
}

// ---- contracts (subscriptions) ----

type exportContracts struct{ svc *subscriptions.Service }

func (exportContracts) Name() string { return "subscriptions" }

var contractCols = []export.Column{
	col("id", export.TypeID, "ID", "ID", "ID"),
	col("name", export.TypeText, "Название", "Name", "Name"),
	col("merchant", export.TypeText, "Компания", "Company", "Anbieter"),
	col("category", export.TypeText, "Категория", "Category", "Kategorie"),
	col("status", export.TypeText, "Статус", "Status", "Status"),
	col("amount", export.TypeMoney, "Сумма", "Amount", "Betrag"),
	col("currency", export.TypeText, "Валюта", "Currency", "Währung"),
	col("cadence", export.TypeText, "Периодичность", "Cadence", "Turnus"),
	col("first_charge", export.TypeDate, "Первое списание", "First charge", "Erste Abbuchung"),
	col("last_charge", export.TypeDate, "Последнее списание", "Last charge", "Letzte Abbuchung"),
	col("next_charge", export.TypeDate, "Следующее списание", "Next charge", "Nächste Abbuchung"),
	col("term_start", export.TypeDate, "Начало договора", "Term start", "Vertragsbeginn"),
	col("term_end", export.TypeDate, "Конец срока", "Term end", "Laufzeitende"),
	col("cancel_by", export.TypeDate, "Расторгнуть до", "Cancel by", "Kündigen bis"),
	col("is_contract", export.TypeBool, "Договор", "Contract", "Vertrag"),
	col("contract_number", export.TypeText, "Номер договора", "Contract number", "Vertragsnummer"),
	col("customer_number", export.TypeText, "Номер клиента", "Customer number", "Kundennummer"),
	col("provider_address", export.TypeText, "Адрес компании", "Company address", "Anschrift Anbieter"),
	col("cancel_sent_on", export.TypeDate, "Kündigung отправлена", "Cancellation sent", "Kündigung versandt"),
	col("cancel_effective", export.TypeDate, "Kündigung действует с", "Cancellation effective", "Kündigung wirksam"),
	col("cancelled_on", export.TypeDate, "Расторгнут", "Cancelled", "Gekündigt am"),
	col("tax_kind", export.TypeText, "Налоги", "Tax use", "Steuerlich"),
	col("creditor_id", export.TypeText, "Gläubiger-ID", "Creditor ID", "Gläubiger-ID"),
	col("mandate_ref", export.TypeText, "Мандат", "Mandate", "Mandatsreferenz"),
	col("notes", export.TypeText, "Заметки", "Notes", "Notizen"),
}

func (a exportContracts) Export(ctx context.Context, sc scope.Scope, q export.Query, out export.Sink) error {
	if q.TaxOnly() {
		return nil
	}
	xs, err := a.svc.List(ctx, sc, subscriptions.ListFilter{Scope: subscriptions.ListAll})
	if err != nil {
		return err
	}
	rows, err := out.Table(export.TableSpec{Name: "contracts/contracts", Columns: contractCols,
		Title: export.L{RU: "Договоры и подписки", EN: "Contracts and subscriptions", DE: "Verträge und Abos"}})
	if err != nil {
		return err
	}
	for _, x := range xs {
		if err := rows.Add(export.Row{OwnerID: x.OwnerID, Shared: shared(x.Visibility), Values: []any{x.ID, x.Name, x.Merchant,
			x.Category, x.Status, x.Amount, x.Currency, x.Cadence, x.FirstCharge, x.LastCharge, x.NextCharge, x.Terms.Start,
			x.TermEnd, x.CancelBy, x.Contract, x.ContractNumber, x.CustomerNumber, x.ProviderAddress, x.CancelSentOn,
			x.CancelEffective, x.CancelledOn, x.TaxKind, x.CreditorID, x.MandateRef, x.Notes}}); err != nil {
			return err
		}
	}
	return nil
}

// ---- tax ----

type exportTax struct{ svc *tax.Service }

func (exportTax) Name() string { return "tax" }

var taxYearCols = []export.Column{
	col("id", export.TypeID, "ID", "ID", "ID"),
	col("year", export.TypeInt, "Год", "Year", "Jahr"),
	col("status", export.TypeText, "Статус", "Status", "Status"),
	col("assessment", export.TypeText, "Veranlagung", "Assessment", "Veranlagung"),
	col("with_advisor", export.TypeBool, "Со Steuerberater", "With tax advisor", "Mit Steuerberater"),
}

var taxItemCols = []export.Column{
	col("id", export.TypeID, "ID", "ID", "ID"),
	col("year", export.TypeInt, "Год", "Year", "Jahr"),
	col("person", export.TypeText, "Чей", "Person", "Person"),
	col("category", export.TypeText, "Категория", "Category", "Kategorie"),
	col("kz", export.TypeText, "Kennzahl", "Kennzahl", "Kennzahl"),
	col("description", export.TypeText, "Описание", "Description", "Beschreibung"),
	col("amount", export.TypeMoney, "Сумма", "Amount", "Betrag"),
	col("deductible_share", export.TypeNumber, "Доля", "Deductible share", "Abzugsfähiger Anteil"),
	col("labour_amount", export.TypeMoney, "Работа (§35a)", "Labour part (§35a)", "Arbeitskosten (§35a)"),
	col("deductible", export.TypeMoney, "К вычету", "Deductible", "Abziehbar"),
	col("paid_on", export.TypeDate, "Оплачено", "Paid on", "Bezahlt am"),
	col("status", export.TypeText, "Статус", "Status", "Status"),
	col("origin", export.TypeText, "Источник", "Origin", "Herkunft"),
	col("evidence", export.TypeList, "Доказательства", "Evidence", "Belege"),
}

func (a exportTax) Export(ctx context.Context, sc scope.Scope, q export.Query, out export.Sink) error {
	years, err := a.svc.ListYears(ctx, sc)
	if err != nil {
		return err
	}
	ys, err := out.Table(export.TableSpec{Name: "tax/years", Title: export.L{RU: "Налоговые годы", EN: "Tax years", DE: "Steuerjahre"},
		Columns: taxYearCols})
	if err != nil {
		return err
	}
	var picked []tax.Year
	for _, y := range years {
		if q.TaxOnly() && y.Year != q.Year {
			continue
		}
		picked = append(picked, y)
		if err := ys.Add(export.Row{OwnerID: y.OwnerID, Shared: shared(y.Visibility), Values: []any{y.ID, y.Year, y.Status,
			y.Assessment, y.WithAdvisor}}); err != nil {
			return err
		}
	}
	items, err := out.Table(export.TableSpec{Name: "tax/items", Title: export.L{RU: "Налоговые позиции", EN: "Tax items", DE: "Steuerposten"},
		Columns: taxItemCols})
	if err != nil {
		return err
	}
	for _, y := range picked {
		its, err := a.svc.Items(ctx, sc, y.Year)
		if err != nil {
			return err
		}
		for _, it := range its {
			person := ""
			if it.PersonUserID != nil {
				// "me" or the member's name, as the owner column names them (ADR 0008 §6).
				person = export.MemberLabel(out, *it.PersonUserID)
			}
			ev := []string{}
			for _, e := range it.Evidence {
				if !e.Hidden {
					ev = append(ev, e.Kind+":"+e.ToID.String())
				}
			}
			if err := items.Add(export.Row{OwnerID: it.OwnerID, Shared: shared(it.Visibility), Values: []any{it.ID, y.Year, person,
				it.Category, it.Kz, it.Description, it.Amount, it.DeductibleShare, it.LabourAmount, it.Deductible(), it.PaidOn,
				it.Status, it.Origin, ev}}); err != nil {
				return err
			}
		}
	}
	return nil
}

// ---- payroll ----

type exportPayroll struct{ svc *payroll.Service }

const payrollFirstYear = 2000

func (exportPayroll) Name() string { return "payroll" }

var payslipCols = []export.Column{
	col("id", export.TypeID, "ID", "ID", "ID"),
	col("period", export.TypeDate, "Месяц", "Month", "Monat"),
	col("employer", export.TypeText, "Работодатель", "Employer", "Arbeitgeber"),
	col("kind", export.TypeText, "Вид", "Kind", "Art"),
	col("status", export.TypeText, "Учёт", "Counted as", "Zählt als"),
	col("currency", export.TypeText, "Валюта", "Currency", "Währung"),
	col("gross", export.TypeMoney, "Gesamt-Brutto", "Gross", "Gesamt-Brutto"),
	col("tax_gross", export.TypeMoney, "Steuer-Brutto", "Taxable gross", "Steuer-Brutto"),
	col("lohnsteuer", export.TypeMoney, "Lohnsteuer", "Lohnsteuer", "Lohnsteuer"),
	col("soli", export.TypeMoney, "Soli", "Soli", "Solidaritätszuschlag"),
	col("kirchensteuer", export.TypeMoney, "Kirchensteuer", "Kirchensteuer", "Kirchensteuer"),
	col("kv", export.TypeMoney, "KV", "Health (KV)", "KV"),
	col("pv", export.TypeMoney, "PV", "Care (PV)", "PV"),
	col("rv", export.TypeMoney, "RV", "Pension (RV)", "RV"),
	col("av", export.TypeMoney, "AV", "Unemployment (AV)", "AV"),
	col("net", export.TypeMoney, "Netto", "Net", "Netto"),
	col("payout", export.TypeMoney, "Выплата", "Payout", "Auszahlung"),
	col("tax_class", export.TypeInt, "Steuerklasse", "Tax class", "Steuerklasse"),
	col("bav", export.TypeMoney, "bAV", "bAV", "bAV"),
	col("one_off", export.TypeMoney, "Разовые выплаты", "One-off pay", "Sonstige Bezüge"),
	col("document_id", export.TypeID, "Документ", "Document", "Dokument"),
}

func (a exportPayroll) Export(ctx context.Context, sc scope.Scope, q export.Query, out export.Sink) error {
	rows, err := out.Table(export.TableSpec{Name: "payroll/payslips", Columns: payslipCols,
		Title: export.L{RU: "Расчётные листки", EN: "Payslips", DE: "Lohnabrechnungen"}})
	if err != nil {
		return err
	}
	// payroll stores and reads payslips from 2000 on (Payslips rejects earlier years), so this is all of them.
	from, to := payrollFirstYear, q.Now.Year()
	if q.TaxOnly() {
		from, to = q.Year, q.Year
	}
	for y := from; y <= to; y++ {
		slips, err := a.svc.Payslips(ctx, sc, y, payroll.ListAll)
		if err != nil {
			return err
		}
		for _, p := range slips {
			if err := rows.Add(export.Row{OwnerID: p.OwnerID, Shared: shared(p.Visibility), Values: []any{p.ID, p.Period, p.Employer,
				p.Kind, p.Status, p.Currency, p.Gross, p.TaxGross, p.Lohnsteuer, p.Soli, p.Kirchensteuer, p.KV, p.PV, p.RV, p.AV,
				p.Net, p.Payout, p.TaxClass, p.BAV, p.OneOff, p.DocumentID}}); err != nil {
				return err
			}
		}
	}
	return nil
}

// ---- invest ----

type exportInvest struct{ svc *invest.Service }

func (exportInvest) Name() string { return "invest" }

var brokerCols = []export.Column{
	col("id", export.TypeID, "ID", "ID", "ID"),
	col("broker", export.TypeText, "Брокер", "Broker", "Broker"),
	col("account_ref", export.TypeText, "Номер счёта", "Account number", "Depotnummer"),
	col("label", export.TypeText, "Название", "Label", "Bezeichnung"),
	col("base_currency", export.TypeText, "Валюта", "Base currency", "Basiswährung"),
	col("domestic", export.TypeBool, "Немецкий брокер", "German broker", "Inländischer Broker"),
}

var positionCols = []export.Column{
	col("account_id", export.TypeID, "ID счёта", "Account ID", "Depot-ID"),
	col("account", export.TypeText, "Счёт", "Account", "Depot"),
	col("isin", export.TypeText, "ISIN", "ISIN", "ISIN"),
	col("symbol", export.TypeText, "Тикер", "Symbol", "Symbol"),
	col("name", export.TypeText, "Бумага", "Security", "Wertpapier"),
	col("quantity", export.TypeNumber, "Количество", "Quantity", "Stück"),
	col("cost_eur", export.TypeMoney, "Стоимость покупки, EUR", "Cost, EUR", "Anschaffungskosten, EUR"),
	col("price_eur", export.TypeMoney, "Цена, EUR", "Price, EUR", "Kurs, EUR"),
	col("price_as_of", export.TypeDateTime, "Цена на", "Price as of", "Kurs vom"),
}

func (a exportInvest) Export(ctx context.Context, sc scope.Scope, q export.Query, out export.Sink) error {
	if q.TaxOnly() {
		return nil
	}
	accs, err := a.svc.ListAccounts(ctx, sc, invest.ListAll)
	if err != nil {
		return err
	}
	rows, err := out.Table(export.TableSpec{Name: "invest/accounts", Columns: brokerCols,
		Title: export.L{RU: "Брокерские счета", EN: "Broker accounts", DE: "Depots"}})
	if err != nil {
		return err
	}
	for _, x := range accs {
		if err := rows.Add(export.Row{OwnerID: x.OwnerID, Shared: shared(x.Visibility), Values: []any{x.ID, x.Broker, x.AccountRef,
			x.Label, x.BaseCurrency, x.Domestic}}); err != nil {
			return err
		}
	}
	ps, err := a.svc.Positions(ctx, sc, invest.ListAll, nil)
	if err != nil {
		return err
	}
	rows, err = out.Table(export.TableSpec{Name: "invest/positions", Columns: positionCols,
		Title: export.L{RU: "Позиции", EN: "Positions", DE: "Bestände"}})
	if err != nil {
		return err
	}
	for _, p := range ps {
		if err := rows.Add(export.Row{OwnerID: p.OwnerID, Shared: shared(p.Visibility), Values: []any{p.AccountID, p.AccountName,
			p.Instrument.ISIN, p.Instrument.Symbol, p.Instrument.Name, p.Quantity, p.CostEUR, p.PriceEUR, p.PriceAsOf}}); err != nil {
			return err
		}
	}
	return nil
}

// ---- receivables ----

type exportReceivables struct{ svc *receivables.Service }

func (exportReceivables) Name() string { return "receivables" }

var receivableCols = []export.Column{
	col("id", export.TypeID, "ID", "ID", "ID"),
	col("kind", export.TypeText, "Вид", "Kind", "Art"),
	col("status", export.TypeText, "Статус", "Status", "Status"),
	col("title", export.TypeText, "Название", "Title", "Titel"),
	col("counterparty", export.TypeText, "Кто должен", "Owed by", "Schuldner"),
	col("counterparty_iban", export.TypeText, "IBAN", "IBAN", "IBAN"),
	col("reference", export.TypeText, "Ссылка", "Reference", "Referenz"),
	col("amount", export.TypeMoney, "Сумма", "Amount", "Betrag"),
	col("currency", export.TypeText, "Валюта", "Currency", "Währung"),
	col("received", export.TypeMoney, "Получено", "Received", "Erhalten"),
	col("origin_on", export.TypeDate, "Возникло", "Arose on", "Entstanden am"),
	col("expected_by", export.TypeDate, "Ожидаем до", "Expected by", "Erwartet bis"),
	col("claim_deadline", export.TypeDate, "Срок требования", "Claim deadline", "Frist"),
	col("claimed_on", export.TypeDate, "Потребовали", "Claimed on", "Gefordert am"),
	col("paid_on", export.TypeDate, "Оплачено", "Paid on", "Bezahlt am"),
	col("note", export.TypeText, "Заметка", "Note", "Notiz"),
}

func (a exportReceivables) Export(ctx context.Context, sc scope.Scope, q export.Query, out export.Sink) error {
	if q.TaxOnly() {
		return nil
	}
	l, err := a.svc.List(ctx, sc, receivables.ListFilter{Scope: receivables.ListAll, Status: receivables.GroupAll})
	if err != nil {
		return err
	}
	rows, err := out.Table(export.TableSpec{Name: "receivables/receivables", Columns: receivableCols,
		Title: export.L{RU: "Нам должны", EN: "Owed to us", DE: "Forderungen"}})
	if err != nil {
		return err
	}
	for _, x := range l.Items {
		if err := rows.Add(export.Row{OwnerID: x.OwnerID, Shared: shared(x.Visibility), Values: []any{x.ID, x.Kind, x.Status, x.Title,
			x.Counterparty, x.CounterpartyIBAN, x.Reference, x.Amount, x.Currency, x.Received, x.OriginOn, x.ExpectedBy,
			x.ClaimDeadline, x.ClaimedOn, x.PaidOn, x.Note}}); err != nil {
			return err
		}
	}
	return nil
}

// ---- inventory ----

type exportInventory struct{ svc *inventory.Service }

func (exportInventory) Name() string { return "inventory" }

var inventoryCols = []export.Column{
	col("id", export.TypeID, "ID", "ID", "ID"),
	col("name", export.TypeText, "Вещь", "Item", "Gegenstand"),
	col("room", export.TypeText, "Комната", "Room", "Raum"),
	col("category", export.TypeText, "Категория", "Category", "Kategorie"),
	col("valuable", export.TypeBool, "Ценность", "Valuable", "Wertsache"),
	col("quantity", export.TypeInt, "Количество", "Quantity", "Anzahl"),
	col("merchant", export.TypeText, "Где куплено", "Bought at", "Gekauft bei"),
	col("brand", export.TypeText, "Марка", "Brand", "Marke"),
	col("model", export.TypeText, "Модель", "Model", "Modell"),
	col("serial_no", export.TypeText, "Серийный номер", "Serial number", "Seriennummer"),
	col("purchased_on", export.TypeDate, "Куплено", "Purchased on", "Gekauft am"),
	col("purchase_price", export.TypeMoney, "Цена за шт., EUR", "Price per piece, EUR", "Preis je Stück, EUR"),
	col("replacement_value", export.TypeMoney, "Neuwert за шт., EUR", "Replacement value, EUR", "Neuwert je Stück, EUR"),
	col("warranty_until", export.TypeDate, "Gewährleistung до", "Warranty until", "Gewährleistung bis"),
	col("garantie_until", export.TypeDate, "Garantie до", "Guarantee until", "Garantie bis"),
	col("disposed_on", export.TypeDate, "Выбыло", "Disposed on", "Abgegeben am"),
	col("notes", export.TypeText, "Заметки", "Notes", "Notizen"),
}

func (a exportInventory) Export(ctx context.Context, sc scope.Scope, q export.Query, out export.Sink) error {
	if q.TaxOnly() {
		return nil
	}
	l, err := a.svc.List(ctx, sc, true)
	if err != nil {
		return err
	}
	rows, err := out.Table(export.TableSpec{Name: "inventory/items", Columns: inventoryCols,
		Title: export.L{RU: "Имущество", EN: "Home inventory", DE: "Hausrat"}})
	if err != nil {
		return err
	}
	for _, x := range l.Items {
		if err := rows.Add(export.Row{OwnerID: x.OwnerID, Shared: shared(x.Visibility), Values: []any{x.ID, x.Name, x.Room, x.Category,
			x.Valuable, x.Quantity, x.Merchant, x.Brand, x.Model, x.SerialNo, x.PurchasedOn, x.PurchasePrice, x.ReplacementValue,
			x.WarrantyUntil, x.GarantieUntil, x.DisposedOn, x.Notes}}); err != nil {
			return err
		}
	}
	return nil
}

// ---- tasks ----

type exportTasks struct{ svc *tasks.Service }

func (exportTasks) Name() string { return "tasks" }

var taskCols = []export.Column{
	col("id", export.TypeID, "ID", "ID", "ID"),
	col("title", export.TypeText, "Задача", "Task", "Aufgabe"),
	col("notes", export.TypeText, "Заметки", "Notes", "Notizen"),
	col("due", export.TypeDate, "Срок", "Due", "Fällig"),
	col("status", export.TypeText, "Статус", "Status", "Status"),
	col("priority", export.TypeText, "Приоритет", "Priority", "Priorität"),
	col("recurrence", export.TypeText, "Повтор", "Recurrence", "Wiederholung"),
	col("completed_at", export.TypeDateTime, "Выполнено", "Completed", "Erledigt"),
	col("created_at", export.TypeDateTime, "Создано", "Created", "Angelegt"),
}

const taskLimit = 200

func (a exportTasks) Export(ctx context.Context, sc scope.Scope, q export.Query, out export.Sink) error {
	if q.TaxOnly() {
		return nil
	}
	rows, err := out.Table(export.TableSpec{Name: "tasks/tasks", Columns: taskCols,
		Title: export.L{RU: "Задачи (открытые и последние 200 закрытых)", EN: "To-dos (open and the last 200 closed)",
			DE: "Aufgaben (offene und die letzten 200 erledigten)"}})
	if err != nil {
		return err
	}
	seen := map[uuid.UUID]bool{}
	for _, f := range []tasks.ListFilter{{Open: true, Snoozed: true, Limit: taskLimit}, {Open: false, Limit: taskLimit}} {
		xs, err := a.svc.List(ctx, sc, f)
		if err != nil {
			return err
		}
		if len(xs) >= taskLimit {
			// the tasks service reads at most 200 per call; say so in the manifest rather than cap silently
			kind := "closed"
			if f.Open {
				kind = "open"
			}
			out.Skip(export.Skipped{Kind: "table", ID: "tasks/tasks:" + kind, Reason: export.SkipLimit})
		}
		for _, x := range xs {
			if seen[x.ID] {
				continue
			}
			seen[x.ID] = true
			if err := rows.Add(export.Row{OwnerID: x.OwnerID, Shared: shared(x.Visibility), Values: []any{x.ID, x.Title, x.Notes,
				x.Due, x.Status, x.Priority, x.Recurrence, x.CompletedAt, x.CreatedAt}}); err != nil {
				return err
			}
		}
	}
	return nil
}

// ---- mail (§9.11: the member's own mailbox; the table is a mail table, so the export writes it only
// when ticked and keeps only the member's rows) ----

type exportMail struct {
	db  db.Scoped
	loc *time.Location // Europe/Berlin: the tax year's mail is the year in local time
}

func (exportMail) Name() string { return "mail" }

var mailCols = []export.Column{
	col("id", export.TypeID, "ID", "ID", "ID"),
	col("date", export.TypeDateTime, "Дата", "Date", "Datum"),
	col("mailbox", export.TypeText, "Ящик", "Mailbox", "Postfach"),
	col("from", export.TypeText, "От", "From", "Von"),
	col("from_name", export.TypeText, "Имя отправителя", "Sender name", "Absendername"),
	col("to", export.TypeText, "Кому", "To", "An"),
	col("subject", export.TypeText, "Тема", "Subject", "Betreff"),
	col("kind", export.TypeText, "Класс", "Class", "Klasse"),
	col("labels", export.TypeList, "Метки", "Labels", "Labels"),
	col("body_text", export.TypeText, "Текст", "Text", "Text"),
}

const mailPage = 500

func (a exportMail) Export(ctx context.Context, sc scope.Scope, q export.Query, out export.Sink) error {
	rows, err := out.Table(export.TableSpec{Name: "mail/emails", Mail: true, Columns: mailCols,
		Title: export.L{RU: "Почта (только свой ящик)", EN: "Mail (own mailbox only)", DE: "E-Mails (nur eigenes Postfach)"}})
	if err != nil || !q.Mail {
		return err
	}
	var from, to *time.Time
	if q.TaxOnly() {
		loc := a.loc
		if loc == nil {
			loc = time.UTC
		}
		f := time.Date(q.Year, 1, 1, 0, 0, 0, 0, loc)
		t := f.AddDate(1, 0, 0)
		from, to = &f, &t
	}
	var afterAt time.Time
	afterID := uuid.Nil
	for {
		type mailRow struct {
			id                                 uuid.UUID
			at                                 time.Time
			box, from, name, to, subject, kind string
			labels                             []string
			body                               string
		}
		var page []mailRow
		err := a.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			r, err := tx.Query(ctx, `SELECT e.id, e.internal_at, coalesce(g.email, ''), e.from_addr, e.from_name, e.to_addrs,
					e.subject, coalesce(e.kind, ''), e.labels, e.body_text
				FROM emails e LEFT JOIN google_accounts g ON g.id = e.account_id
				WHERE e.owner_id = $1 AND ($2::timestamptz IS NULL OR e.internal_at >= $2)
				  AND ($3::timestamptz IS NULL OR e.internal_at < $3)
				  AND ($4::uuid = '00000000-0000-0000-0000-000000000000' OR (e.internal_at, e.id) > ($5, $4))
				ORDER BY e.internal_at, e.id LIMIT $6`, sc.UserID, from, to, afterID, afterAt, mailPage)
			if err != nil {
				return err
			}
			defer r.Close()
			for r.Next() {
				var m mailRow
				if err := r.Scan(&m.id, &m.at, &m.box, &m.from, &m.name, &m.to, &m.subject, &m.kind, &m.labels, &m.body); err != nil {
					return err
				}
				page = append(page, m)
			}
			return r.Err()
		})
		if err != nil {
			return err
		}
		for _, m := range page {
			if err := rows.Add(export.Row{OwnerID: sc.UserID, Values: []any{m.id, m.at, m.box, m.from, m.name, m.to, m.subject,
				m.kind, m.labels, m.body}}); err != nil {
				return err
			}
		}
		if len(page) < mailPage {
			return nil
		}
		afterAt, afterID = page[len(page)-1].at, page[len(page)-1].id
	}
}

// ---- documents ----

type exportDocuments struct{ svc *documents.Service }

func exportDoc(d documents.Document) export.Doc {
	out := export.Doc{ID: d.ID, OwnerID: d.OwnerID, Shared: shared(d.Visibility), Title: d.Title, Filename: d.Filename,
		MIMEType: d.MIMEType, Size: d.SizeBytes, SHA256: d.SHA256, Date: d.DocumentDate, CreatedAt: d.CreatedAt, Total: d.Total,
		Status: string(d.Status), Source: string(d.Source), FromMail: d.Source == documents.SourceGmail}
	if d.DocType != nil {
		out.DocType = *d.DocType
	}
	if d.Issuer != nil {
		out.Issuer = *d.Issuer
	}
	if d.Currency != nil {
		out.Currency = *d.Currency
	}
	if d.TaxCategory != nil {
		out.TaxCategory = *d.TaxCategory
	}
	if d.OriginalLocation != nil {
		out.OriginalLocation = *d.OriginalLocation
	}
	return out
}

func (a exportDocuments) Each(ctx context.Context, sc scope.Scope, q export.Query, fn func(export.Doc) error) error {
	if q.TaxOnly() {
		tds, err := a.svc.TaxDocuments(ctx, sc, q.Year)
		if err != nil {
			return err
		}
		for _, td := range tds {
			d, err := a.svc.Get(ctx, sc, td.ID)
			if errors.Is(err, documents.ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			if err := fn(exportDoc(d)); err != nil {
				return err
			}
		}
		return nil
	}
	// The list pages by offset: a document added meanwhile can shift a page, so ids are deduplicated.
	seen := map[uuid.UUID]bool{}
	f := documents.ListFilter{Scope: documents.ListAll, Sort: documents.SortAdded, Limit: documents.MaxLimit}
	for {
		page, err := a.svc.List(ctx, sc, f)
		if err != nil {
			return err
		}
		for _, d := range page.Items {
			if seen[d.ID] {
				continue
			}
			seen[d.ID] = true
			if err := fn(exportDoc(d)); err != nil {
				return err
			}
		}
		if page.NextCursor == "" {
			return nil
		}
		f.Cursor = page.NextCursor
	}
}

func (a exportDocuments) Open(ctx context.Context, sc scope.Scope, id uuid.UUID) (io.ReadCloser, error) {
	c, err := a.svc.Open(ctx, sc, id)
	if err != nil {
		return nil, err
	}
	return c.Body, nil
}

// ---- summaries: the filling sheet per tax year, the emergency binder (full preset) ----

// exportTaxSheets are the tax part's summaries: the Ausfüllhilfe of each tax year (of the year asked
// for in a tax-only export).
type exportTaxSheets struct{ tax *tax.Service }

func (a exportTaxSheets) Summaries(ctx context.Context, sc scope.Scope, q export.Query) ([]export.Summary, error) {
	var out []export.Summary
	years, err := a.tax.ListYears(ctx, sc)
	if err != nil {
		return nil, err
	}
	for _, y := range years {
		if q.TaxOnly() && y.Year != q.Year {
			continue
		}
		sh, persons, err := a.tax.Sheet(ctx, sc, y.Year)
		if errors.Is(err, tax.ErrNotFound) || errors.Is(err, tax.ErrUnsupported) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var buf bytes.Buffer
		if err := tax.WriteSheetHTML(&buf, sh, persons); err != nil {
			return nil, err
		}
		// the joint sheet holds the spouse's figures too: household data only (the builder skips it otherwise)
		hh := false
		for _, p := range persons {
			if p.UserID != uuid.Nil && p.UserID != sc.UserID {
				hh = true
			}
		}
		out = append(out, export.Summary{Name: fmt.Sprintf("ausfuellhilfe-est-%d.html", y.Year), HTML: buf.Bytes(), Household: hh,
			Title: export.L{RU: fmt.Sprintf("Ausfüllhilfe %d", y.Year), EN: fmt.Sprintf("Filling sheet %d", y.Year),
				DE: fmt.Sprintf("Ausfüllhilfe Einkommensteuererklärung %d", y.Year)}})
	}
	return out, nil
}

// exportBinder is the emergency part's summary: the binder (not in a tax-only export).
type exportBinder struct{ emergency *emergency.Service }

func (a exportBinder) Summaries(ctx context.Context, sc scope.Scope, q export.Query) ([]export.Summary, error) {
	if q.TaxOnly() {
		return nil, nil
	}
	whose := emergency.WhoseAll
	if !q.Household {
		whose = emergency.WhoseMine
	}
	b, err := a.emergency.Binder(ctx, sc, q.Lang, whose)
	if err != nil {
		return nil, err
	}
	if !q.Household {
		b.Releases = nil // the spouse's open releases are household data too
	}
	if b.Count == 0 {
		return nil, nil
	}
	var buf bytes.Buffer
	if err := emergency.WriteBinderHTML(&buf, b); err != nil {
		return nil, err
	}
	return []export.Summary{{Name: "notfallordner.html", HTML: buf.Bytes(),
		Title: export.L{RU: "Папка на случай ЧП", EN: "Emergency binder", DE: "Notfallordner"}}}, nil
}

// ---- options ----

type exportOptions struct {
	tax *tax.Service
	db  db.Scoped
}

func (a exportOptions) TaxYears(ctx context.Context, sc scope.Scope) ([]int, error) {
	if a.tax == nil {
		return []int{}, nil // the tax unit is not built: no tax years to offer
	}
	ys, err := a.tax.ListYears(ctx, sc)
	if err != nil {
		return nil, err
	}
	out := make([]int, 0, len(ys))
	for _, y := range ys {
		out = append(out, y.Year)
	}
	return out, nil
}

// HasMail: the member linked a mailbox (their own rows only; google_accounts is private by CHECK).
func (a exportOptions) HasMail(ctx context.Context, sc scope.Scope) (bool, error) {
	var ok bool
	err := a.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM google_accounts WHERE owner_id = $1)`, sc.UserID).Scan(&ok)
	})
	return ok, err
}
