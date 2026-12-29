package einvoice

import "strings"

// OASIS UBL 2.1 Invoice and CreditNote as profiled by XRechnung and Peppol BIS 3. Element names are
// matched by local name (cbc:/cac: prefixes vary); only direct children of each mapped element match.

type ublAmount struct {
	Currency string `xml:"currencyID,attr"`
	Value    string `xml:",chardata"`
}

type ublQty struct {
	Unit  string `xml:"unitCode,attr"`
	Value string `xml:",chardata"`
}

type ublPeriod struct {
	Start string `xml:"StartDate"`
	End   string `xml:"EndDate"`
}

type ublParty struct {
	Name      string `xml:"PartyName>Name"`
	LegalName string `xml:"PartyLegalEntity>RegistrationName"`
	TaxScheme []struct {
		CompanyID string `xml:"CompanyID"`
		Scheme    string `xml:"TaxScheme>ID"`
	} `xml:"PartyTaxScheme"`
	Street   string `xml:"PostalAddress>StreetName"`
	City     string `xml:"PostalAddress>CityName"`
	PostCode string `xml:"PostalAddress>PostalZone"`
	Country  string `xml:"PostalAddress>Country>IdentificationCode"`
}

type ublLine struct {
	ID         string    `xml:"ID"`
	InvQty     ublQty    `xml:"InvoicedQuantity"`
	CreditQty  ublQty    `xml:"CreditedQuantity"`
	Amount     ublAmount `xml:"LineExtensionAmount"`
	Name       string    `xml:"Item>Name"`
	Desc       string    `xml:"Item>Description"`
	Rate       string    `xml:"Item>ClassifiedTaxCategory>Percent"`
	Category   string    `xml:"Item>ClassifiedTaxCategory>ID"`
	PriceValue string    `xml:"Price>PriceAmount"`
}

type ublDoc struct {
	CustomizationID string    `xml:"CustomizationID"`
	ID              string    `xml:"ID"`
	IssueDate       string    `xml:"IssueDate"`
	DueDate         string    `xml:"DueDate"`
	InvoiceType     string    `xml:"InvoiceTypeCode"`
	CreditNoteType  string    `xml:"CreditNoteTypeCode"`
	Notes           []string  `xml:"Note"`
	Currency        string    `xml:"DocumentCurrencyCode"`
	BuyerReference  string    `xml:"BuyerReference"`
	Period          ublPeriod `xml:"InvoicePeriod"`
	Supplier        ublParty  `xml:"AccountingSupplierParty>Party"`
	Customer        ublParty  `xml:"AccountingCustomerParty>Party"`
	DeliveryDate    string    `xml:"Delivery>ActualDeliveryDate"`
	Means           []struct {
		Code        string `xml:"PaymentMeansCode"`
		PaymentID   string `xml:"PaymentID"`
		IBAN        string `xml:"PayeeFinancialAccount>ID"`
		AccountName string `xml:"PayeeFinancialAccount>Name"`
		BIC         string `xml:"PayeeFinancialAccount>FinancialInstitutionBranch>ID"`
		Mandate     string `xml:"PaymentMandate>ID"`
		DebtorIBAN  string `xml:"PaymentMandate>PayerFinancialAccount>ID"`
	} `xml:"PaymentMeans"`
	Terms     []string `xml:"PaymentTerms>Note"`
	TaxTotals []struct {
		Amount ublAmount `xml:"TaxAmount"`
		Subs   []struct {
			Taxable  string `xml:"TaxableAmount"`
			Amount   string `xml:"TaxAmount"`
			Category string `xml:"TaxCategory>ID"`
			Percent  string `xml:"TaxCategory>Percent"`
		} `xml:"TaxSubtotal"`
	} `xml:"TaxTotal"`
	Totals struct {
		LineTotal    string `xml:"LineExtensionAmount"`
		TaxExclusive string `xml:"TaxExclusiveAmount"`
		TaxInclusive string `xml:"TaxInclusiveAmount"`
		Allowances   string `xml:"AllowanceTotalAmount"`
		Charges      string `xml:"ChargeTotalAmount"`
		Prepaid      string `xml:"PrepaidAmount"`
		Rounding     string `xml:"PayableRoundingAmount"`
		Payable      string `xml:"PayableAmount"`
	} `xml:"LegalMonetaryTotal"`
	InvoiceLines []ublLine `xml:"InvoiceLine"`
	CreditLines  []ublLine `xml:"CreditNoteLine"`
}

func ublPartyOf(p ublParty) Party {
	name := clean(p.Name)
	if name == "" {
		name = clean(p.LegalName)
	}
	out := Party{Name: name, Street: clean(p.Street), PostCode: clean(p.PostCode), City: clean(p.City),
		Country: clean(p.Country)}
	for _, t := range p.TaxScheme {
		if strings.EqualFold(strings.TrimSpace(t.Scheme), "VAT") {
			out.VATID = clean(t.CompanyID)
		} else if out.TaxNumber == "" {
			out.TaxNumber = clean(t.CompanyID)
		}
	}
	return out
}

func parseUBL(data []byte, creditNote bool) (*Invoice, error) {
	var x ublDoc
	if err := decode(data, &x); err != nil {
		return nil, err
	}
	inv := &Invoice{
		Format:         FormatUBL,
		Guideline:      clean(x.CustomizationID),
		Number:         clean(x.ID),
		TypeCode:       clean(x.InvoiceType),
		CreditNote:     creditNote,
		Currency:       clean(x.Currency),
		Seller:         ublPartyOf(x.Supplier),
		Buyer:          ublPartyOf(x.Customer),
		BuyerReference: clean(x.BuyerReference),
	}
	if creditNote {
		inv.TypeCode = clean(x.CreditNoteType)
	}
	for _, n := range x.Notes {
		if n = strings.TrimSpace(n); n != "" {
			inv.Notes = append(inv.Notes, n)
		}
	}
	var err error
	if inv.IssueDate, err = date("issue_date", x.IssueDate); err != nil {
		return nil, err
	}
	if inv.DueDate, err = optDate("due_date", x.DueDate); err != nil {
		return nil, err
	}
	if inv.DeliveryDate, err = optDate("delivery_date", x.DeliveryDate); err != nil {
		return nil, err
	}
	if inv.PeriodStart, err = optDate("period_start", x.Period.Start); err != nil {
		return nil, err
	}
	if inv.PeriodEnd, err = optDate("period_end", x.Period.End); err != nil {
		return nil, err
	}
	var terms []string
	for _, t := range x.Terms {
		if t = clean(t); t != "" {
			terms = append(terms, t)
		}
	}
	inv.Payment.Terms = strings.Join(terms, " ")
	for i, m := range x.Means {
		if i == 0 || (inv.Payment.IBAN == "" && m.IBAN != "") {
			inv.Payment.MeansCode = clean(m.Code)
			inv.Payment.Reference = clean(m.PaymentID)
			inv.Payment.IBAN = m.IBAN
			inv.Payment.AccountName = clean(m.AccountName)
			inv.Payment.BIC = clean(m.BIC)
			inv.Payment.MandateRef = clean(m.Mandate)
			inv.Payment.DebtorIBAN = m.DebtorIBAN
		}
	}

	// A second TaxTotal (without subtotals) may state the VAT in the accounting currency.
	for _, tt := range x.TaxTotals {
		if c := strings.TrimSpace(tt.Amount.Currency); c != "" && c != inv.Currency {
			continue
		}
		if inv.Totals.TaxTotal, err = optAmount("tax_total", tt.Amount.Value); err != nil {
			return nil, err
		}
		for _, s := range tt.Subs {
			v := VAT{Category: clean(s.Category)}
			if v.Amount, err = amount("vat_amount", s.Amount); err != nil {
				return nil, err
			}
			if v.Basis, err = amount("vat_basis", s.Taxable); err != nil {
				return nil, err
			}
			rate, err := optAmount("vat_rate", s.Percent)
			if err != nil {
				return nil, err
			}
			v.Rate = orZero(rate)
			inv.VAT = append(inv.VAT, v)
		}
		break
	}

	t, tt := x.Totals, &inv.Totals
	if tt.LineTotal, err = optAmount("line_total", t.LineTotal); err != nil {
		return nil, err
	}
	if tt.Allowances, err = optAmount("allowance_total", t.Allowances); err != nil {
		return nil, err
	}
	if tt.Charges, err = optAmount("charge_total", t.Charges); err != nil {
		return nil, err
	}
	if tt.TaxBasis, err = amount("tax_basis_total", t.TaxExclusive); err != nil {
		return nil, err
	}
	if tt.GrandTotal, err = amount("grand_total", t.TaxInclusive); err != nil {
		return nil, err
	}
	if tt.Prepaid, err = optAmount("prepaid", t.Prepaid); err != nil {
		return nil, err
	}
	if tt.Rounding, err = optAmount("rounding", t.Rounding); err != nil {
		return nil, err
	}
	if tt.DuePayable, err = amount("due_payable", t.Payable); err != nil {
		return nil, err
	}

	lines := x.InvoiceLines
	if creditNote {
		lines = x.CreditLines
	}
	for _, l := range lines {
		q := l.InvQty
		if creditNote {
			q = l.CreditQty
		}
		line := Line{ID: clean(l.ID), Name: clean(l.Name), Description: clean(l.Desc), Unit: clean(q.Unit),
			VATCategory: clean(l.Category)}
		if line.NetAmount, err = amount("line_amount", l.Amount.Value); err != nil {
			return nil, err
		}
		if line.Quantity, err = optAmount("line_quantity", q.Value); err != nil {
			return nil, err
		}
		if line.NetPrice, err = optAmount("line_price", l.PriceValue); err != nil {
			return nil, err
		}
		if line.VATRate, err = optAmount("line_vat_rate", l.Rate); err != nil {
			return nil, err
		}
		inv.Lines = append(inv.Lines, line)
	}
	return inv, nil
}
