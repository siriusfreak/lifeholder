package einvoice

import (
	"strings"
	"time"
)

// UN/CEFACT CII D16B as used by ZUGFeRD 2.x, Factur-X and XRechnung CII. Element names are matched
// by local name; only the elements the household needs are mapped.

type ciiText struct {
	Attr  string `xml:"schemeID,attr"`
	Value string `xml:",chardata"`
}

type ciiDate struct {
	Format string `xml:"format,attr"`
	Value  string `xml:",chardata"`
}

type ciiAmount struct {
	Currency string `xml:"currencyID,attr"`
	Value    string `xml:",chardata"`
}

type ciiQty struct {
	Unit  string `xml:"unitCode,attr"`
	Value string `xml:",chardata"`
}

type ciiPeriod struct {
	Start ciiDate `xml:"StartDateTime>DateTimeString"`
	End   ciiDate `xml:"EndDateTime>DateTimeString"`
}

type ciiParty struct {
	Name    string `xml:"Name"`
	TaxRegs []struct {
		ID ciiText `xml:"ID"`
	} `xml:"SpecifiedTaxRegistration"`
	Address struct {
		PostCode string `xml:"PostcodeCode"`
		Line1    string `xml:"LineOne"`
		City     string `xml:"CityName"`
		Country  string `xml:"CountryID"`
	} `xml:"PostalTradeAddress"`
}

type ciiLine struct {
	ID       string    `xml:"AssociatedDocumentLineDocument>LineID"`
	Name     string    `xml:"SpecifiedTradeProduct>Name"`
	Desc     string    `xml:"SpecifiedTradeProduct>Description"`
	NetPrice string    `xml:"SpecifiedLineTradeAgreement>NetPriceProductTradePrice>ChargeAmount"`
	BaseQty  string    `xml:"SpecifiedLineTradeAgreement>NetPriceProductTradePrice>BasisQuantity"`
	Qty      ciiQty    `xml:"SpecifiedLineTradeDelivery>BilledQuantity"`
	Rate     string    `xml:"SpecifiedLineTradeSettlement>ApplicableTradeTax>RateApplicablePercent"`
	Category string    `xml:"SpecifiedLineTradeSettlement>ApplicableTradeTax>CategoryCode"`
	Total    ciiAmount `xml:"SpecifiedLineTradeSettlement>SpecifiedTradeSettlementLineMonetarySummation>LineTotalAmount"`
}

type ciiTax struct {
	Calculated string `xml:"CalculatedAmount"`
	TypeCode   string `xml:"TypeCode"`
	Basis      string `xml:"BasisAmount"`
	Category   string `xml:"CategoryCode"`
	Rate       string `xml:"RateApplicablePercent"`
}

type ciiDoc struct {
	Guideline string `xml:"ExchangedDocumentContext>GuidelineSpecifiedDocumentContextParameter>ID"`
	Doc       struct {
		ID        string   `xml:"ID"`
		TypeCode  string   `xml:"TypeCode"`
		IssueDate ciiDate  `xml:"IssueDateTime>DateTimeString"`
		Notes     []string `xml:"IncludedNote>Content"`
	} `xml:"ExchangedDocument"`
	Tx struct {
		Lines     []ciiLine `xml:"IncludedSupplyChainTradeLineItem"`
		Agreement struct {
			BuyerReference string   `xml:"BuyerReference"`
			Seller         ciiParty `xml:"SellerTradeParty"`
			Buyer          ciiParty `xml:"BuyerTradeParty"`
		} `xml:"ApplicableHeaderTradeAgreement"`
		Delivery struct {
			Date ciiDate `xml:"ActualDeliverySupplyChainEvent>OccurrenceDateTime>DateTimeString"`
		} `xml:"ApplicableHeaderTradeDelivery"`
		Settlement struct {
			PaymentRef string `xml:"PaymentReference"`
			Currency   string `xml:"InvoiceCurrencyCode"`
			Means      []struct {
				TypeCode    string `xml:"TypeCode"`
				IBAN        string `xml:"PayeePartyCreditorFinancialAccount>IBANID"`
				AccountName string `xml:"PayeePartyCreditorFinancialAccount>AccountName"`
				BIC         string `xml:"PayeeSpecifiedCreditorFinancialInstitution>BICID"`
				DebtorIBAN  string `xml:"PayerPartyDebtorFinancialAccount>IBANID"`
			} `xml:"SpecifiedTradeSettlementPaymentMeans"`
			Taxes  []ciiTax  `xml:"ApplicableTradeTax"`
			Period ciiPeriod `xml:"BillingSpecifiedPeriod"`
			Terms  []struct {
				Description string  `xml:"Description"`
				Due         ciiDate `xml:"DueDateDateTime>DateTimeString"`
				Mandate     string  `xml:"DirectDebitMandateID"`
			} `xml:"SpecifiedTradePaymentTerms"`
			Sum struct {
				LineTotal string      `xml:"LineTotalAmount"`
				Charges   string      `xml:"ChargeTotalAmount"`
				Allowance string      `xml:"AllowanceTotalAmount"`
				TaxBasis  string      `xml:"TaxBasisTotalAmount"`
				TaxTotal  []ciiAmount `xml:"TaxTotalAmount"`
				Rounding  string      `xml:"RoundingAmount"`
				Grand     string      `xml:"GrandTotalAmount"`
				Prepaid   string      `xml:"TotalPrepaidAmount"`
				Due       string      `xml:"DuePayableAmount"`
			} `xml:"SpecifiedTradeSettlementHeaderMonetarySummation"`
		} `xml:"ApplicableHeaderTradeSettlement"`
	} `xml:"SupplyChainTradeTransaction"`
}

// ciiDateValue checks the date format qualifier: only 102 (CCYYMMDD) carries a day.
func ciiDateValue(field string, d ciiDate) (string, error) {
	if f := strings.TrimSpace(d.Format); f != "" && f != "102" && strings.TrimSpace(d.Value) != "" {
		return "", reject("invalid_date:"+field, nil)
	}
	return d.Value, nil
}

func ciiPartyOf(p ciiParty) Party {
	out := Party{Name: clean(p.Name), Street: clean(p.Address.Line1), PostCode: clean(p.Address.PostCode),
		City: clean(p.Address.City), Country: clean(p.Address.Country)}
	for _, r := range p.TaxRegs {
		switch strings.TrimSpace(r.ID.Attr) {
		case "VA":
			out.VATID = clean(r.ID.Value)
		case "FC":
			out.TaxNumber = clean(r.ID.Value)
		}
	}
	return out
}

func parseCII(data []byte) (*Invoice, error) {
	var x ciiDoc
	if err := decode(data, &x); err != nil {
		return nil, err
	}
	s := x.Tx.Settlement
	inv := &Invoice{
		Format:         FormatCII,
		Guideline:      clean(x.Guideline),
		Number:         clean(x.Doc.ID),
		TypeCode:       clean(x.Doc.TypeCode),
		Currency:       clean(s.Currency),
		Seller:         ciiPartyOf(x.Tx.Agreement.Seller),
		Buyer:          ciiPartyOf(x.Tx.Agreement.Buyer),
		BuyerReference: clean(x.Tx.Agreement.BuyerReference),
	}
	for _, n := range x.Doc.Notes {
		if n = strings.TrimSpace(n); n != "" {
			inv.Notes = append(inv.Notes, n)
		}
	}
	v, err := ciiDateValue("issue_date", x.Doc.IssueDate)
	if err != nil {
		return nil, err
	}
	if inv.IssueDate, err = date("issue_date", v); err != nil {
		return nil, err
	}
	if inv.DeliveryDate, err = ciiOptDate("delivery_date", x.Tx.Delivery.Date); err != nil {
		return nil, err
	}
	if inv.PeriodStart, err = ciiOptDate("period_start", s.Period.Start); err != nil {
		return nil, err
	}
	if inv.PeriodEnd, err = ciiOptDate("period_end", s.Period.End); err != nil {
		return nil, err
	}
	var terms []string
	for _, t := range s.Terms {
		if d := clean(t.Description); d != "" {
			terms = append(terms, d)
		}
		if inv.DueDate == nil {
			if inv.DueDate, err = ciiOptDate("due_date", t.Due); err != nil {
				return nil, err
			}
		}
		if inv.Payment.MandateRef == "" {
			inv.Payment.MandateRef = clean(t.Mandate)
		}
	}
	inv.Payment.Terms = strings.Join(terms, " ")
	inv.Payment.Reference = clean(s.PaymentRef)
	// The first means with an account wins; a direct debit names the buyer's account instead.
	for i, m := range s.Means {
		if i == 0 || (inv.Payment.IBAN == "" && m.IBAN != "") {
			inv.Payment.MeansCode = clean(m.TypeCode)
			inv.Payment.IBAN = m.IBAN
			inv.Payment.AccountName = clean(m.AccountName)
			inv.Payment.BIC = clean(m.BIC)
			inv.Payment.DebtorIBAN = m.DebtorIBAN
		}
	}

	for _, t := range s.Taxes {
		if tc := strings.TrimSpace(t.TypeCode); tc != "" && tc != "VAT" {
			continue
		}
		var v VAT
		v.Category = clean(t.Category)
		if v.Amount, err = amount("vat_amount", t.Calculated); err != nil {
			return nil, err
		}
		if v.Basis, err = amount("vat_basis", t.Basis); err != nil {
			return nil, err
		}
		rate, err := optAmount("vat_rate", t.Rate)
		if err != nil {
			return nil, err
		}
		v.Rate = orZero(rate)
		inv.VAT = append(inv.VAT, v)
	}

	sum := s.Sum
	tt := &inv.Totals
	if tt.LineTotal, err = optAmount("line_total", sum.LineTotal); err != nil {
		return nil, err
	}
	if tt.Charges, err = optAmount("charge_total", sum.Charges); err != nil {
		return nil, err
	}
	if tt.Allowances, err = optAmount("allowance_total", sum.Allowance); err != nil {
		return nil, err
	}
	if tt.TaxBasis, err = amount("tax_basis_total", sum.TaxBasis); err != nil {
		return nil, err
	}
	// The VAT total may be repeated in the VAT accounting currency (BT-111): take the one in the
	// invoice currency.
	for _, a := range sum.TaxTotal {
		if c := strings.TrimSpace(a.Currency); c == "" || c == inv.Currency {
			if tt.TaxTotal, err = optAmount("tax_total", a.Value); err != nil {
				return nil, err
			}
			break
		}
	}
	if tt.Rounding, err = optAmount("rounding", sum.Rounding); err != nil {
		return nil, err
	}
	if tt.GrandTotal, err = amount("grand_total", sum.Grand); err != nil {
		return nil, err
	}
	if tt.Prepaid, err = optAmount("prepaid", sum.Prepaid); err != nil {
		return nil, err
	}
	if tt.DuePayable, err = amount("due_payable", sum.Due); err != nil {
		return nil, err
	}

	for _, l := range x.Tx.Lines {
		line := Line{ID: clean(l.ID), Name: clean(l.Name), Description: clean(l.Desc), Unit: clean(l.Qty.Unit),
			VATCategory: clean(l.Category)}
		if line.NetAmount, err = amount("line_amount", l.Total.Value); err != nil {
			return nil, err
		}
		if line.Quantity, err = optAmount("line_quantity", l.Qty.Value); err != nil {
			return nil, err
		}
		if line.NetPrice, err = optAmount("line_price", l.NetPrice); err != nil {
			return nil, err
		}
		if line.VATRate, err = optAmount("line_vat_rate", l.Rate); err != nil {
			return nil, err
		}
		inv.Lines = append(inv.Lines, line)
	}
	return inv, nil
}

func ciiOptDate(field string, d ciiDate) (*time.Time, error) {
	v, err := ciiDateValue(field, d)
	if err != nil {
		return nil, err
	}
	return optDate(field, v)
}
