package fees

import (
	"fmt"
	"strings"

	"github.com/shopspring/decimal"
)

// Texts of the to-dos in the owner's locale (§9.8). German terms (Kontoführung,
// Auslandseinsatzentgelt, Rücklastschrift, Mahngebühren, Ratenzuschlag, Sonderkündigungsrecht) stay
// German in both languages. A to-do names the account and the sums, never booking texts.

// money formats EUR the way the locale writes it: «71,40 €» (ru), «€71.40» (en).
func money(d decimal.Decimal, locale string) string {
	s := d.StringFixed(2)
	intPart, frac, _ := strings.Cut(s, ".")
	neg := strings.HasPrefix(intPart, "-")
	intPart = strings.TrimPrefix(intPart, "-")
	sep, dec := " ", ","
	if locale != "ru" {
		sep, dec = ",", "."
	}
	var b strings.Builder
	for i, r := range intPart {
		if i > 0 && (len(intPart)-i)%3 == 0 {
			b.WriteString(sep)
		}
		b.WriteRune(r)
	}
	n := b.String() + dec + frac
	if neg {
		n = "-" + n
	}
	if locale != "ru" {
		return "€" + n
	}
	return n + " €"
}

func label(h Hint, en bool) string {
	if h.AccountLabel != "" {
		return h.AccountLabel
	}
	if en {
		return "the account"
	}
	return "счёт"
}

// taskText is the to-do of a hint.
func taskText(h Hint, locale string) (title, notes string) {
	en := locale != "ru"
	paid, saving, l := money(h.Paid, locale), money(h.Saving, locale), label(h, en)
	alt := h.AltLabel
	switch h.Code {
	case HintFreeAccount:
		if en {
			title = fmt.Sprintf("Fees: %s Kontoführung on %s in 12 months — switch to a free account", paid, l)
			notes = "Compare a free current account or ask the bank for a cheaper Kontomodell. The 16 € Kontoführungspauschale is already in the tax return as Werbungskosten."
		} else {
			title = fmt.Sprintf("Комиссии: %s за Kontoführung (%s) за 12 мес. — перейти на бесплатный счёт", paid, l)
			notes = "Сравните бесплатные текущие счета или попросите у банка более дешёвый Kontomodell. Kontoführungspauschale 16 € уже учтена в налогах как Werbungskosten."
		}
	case HintCardFee:
		if en {
			title = fmt.Sprintf("Fees: card fee %s on %s — a free card?", paid, l)
			notes = "Check whether the card's benefits are worth its yearly fee; ask for a downgrade or a card without one."
		} else {
			title = fmt.Sprintf("Комиссии: плата за карту %s (%s) — нужна ли платная карта?", paid, l)
			notes = "Проверьте, окупаются ли бонусы карты; попросите тариф попроще или перейдите на бесплатную карту."
		}
	case HintFXCard:
		switch {
		case en && alt != "":
			title = fmt.Sprintf("Fees: %s for foreign currency on %s — pay abroad with %s", paid, l, alt)
		case en:
			title = fmt.Sprintf("Fees: %s for foreign currency on %s — use a card without Auslandseinsatzentgelt abroad", paid, l)
		case alt != "":
			title = fmt.Sprintf("Комиссии: %s за валюту (%s) — за границей платить картой %s", paid, l, alt)
		default:
			title = fmt.Sprintf("Комиссии: %s за валюту (%s) — за границей нужна карта без Auslandseinsatzentgelt", paid, l)
		}
		if en {
			notes = "Fees and markups against the ECB reference rate of the value day. At the terminal always choose to pay in the local currency (no DCC)."
		} else {
			notes = "Комиссии и наценка к курсу ЕЦБ на дату валютирования. На терминале всегда выбирайте оплату в местной валюте (без DCC)."
		}
	case HintPayPalFX:
		if en {
			title = fmt.Sprintf("PayPal: %s on currency conversion — let the card issuer convert", paid)
			notes = "In PayPal choose «pay in the seller's currency» / conversion by the card issuer, with a card without foreign fees."
		} else {
			title = fmt.Sprintf("PayPal: %s на конвертации валюты — пусть конвертирует банк карты", paid)
			notes = "В PayPal выберите оплату в валюте продавца (конвертация банком карты) и карту без комиссий за валюту."
		}
	case HintATM:
		if en {
			title = fmt.Sprintf("Fees: %s for cash withdrawals (%s) — use free ATMs", paid, l)
			notes = "Withdraw at your bank's or its group's ATMs, with cashback at the supermarket, or with a card that withdraws for free."
		} else {
			title = fmt.Sprintf("Комиссии: %s за снятие наличных (%s) — бесплатные банкоматы", paid, l)
			notes = "Снимайте в банкоматах своего банка или его группы, при покупке на кассе (Bargeld an der Kasse) или картой с бесплатным снятием."
		}
	case HintPayment:
		if en {
			title = fmt.Sprintf("Fees: %s PayPal/Klarna fees (%s) — pay directly", paid, l)
			notes = "Pay by SEPA transfer or card where the shop allows it, and pay Klarna invoices before the due day."
		} else {
			title = fmt.Sprintf("Комиссии PayPal/Klarna: %s (%s) — платить напрямую", paid, l)
			notes = "Платите переводом SEPA или картой, где магазин это позволяет; счета Klarna — до срока."
		}
	case HintReturnDebit:
		if en {
			title = fmt.Sprintf("Rücklastschrift fees: %s (%s) — cover the direct debits", paid, l)
			notes = "Keep enough on the account before the direct debits (the forecast shows them) or set a low-balance alert."
		} else {
			title = fmt.Sprintf("Rücklastschrift: %s сборов (%s) — держать деньги к списаниям", paid, l)
			notes = "Держите на счёте сумму к списаниям (их видно в прогнозе) или включите уведомление о низком балансе."
		}
	case HintDunning:
		if en {
			title = fmt.Sprintf("Mahngebühren: %s — check the letters and pay on time", paid)
			notes = "The «Mahnungen» page checks each letter (already paid, Verjährung, excessive Inkassokosten)."
		} else {
			title = fmt.Sprintf("Mahngebühren: %s — проверить письма и платить вовремя", paid)
			notes = "Страница «Mahnungen» проверяет каждое письмо (уже оплачено, Verjährung, завышенные Inkassokosten)."
		}
	case HintBroker:
		if en {
			title = fmt.Sprintf("Broker %s: %s fees in 12 months — fewer, larger orders or a Sparplan", l, paid)
			notes = "Small orders pay the fixed fee each time; a free Sparplan or a cheaper broker saves most of it."
		} else {
			title = fmt.Sprintf("Брокер %s: %s комиссий за 12 мес. — реже и крупнее или Sparplan", l, paid)
			notes = "Мелкие ордера каждый раз платят фиксированную комиссию; бесплатный Sparplan или дешёвый брокер экономят большую часть."
		}
	case HintPriceRise:
		if en {
			title = fmt.Sprintf("%s got dearer: +%s a year — check the Sonderkündigungsrecht", l, saving)
			notes = "A price increase usually gives a special right to cancel; compare offers before it runs out."
		} else {
			title = fmt.Sprintf("%s подорожал: +%s в год — проверить Sonderkündigungsrecht", l, saving)
			notes = "При повышении цены обычно есть право досрочного расторжения; сравните предложения, пока срок не прошёл."
		}
	case HintPayYearly:
		if en {
			title = fmt.Sprintf("%s: pay yearly — saves about %s (Ratenzuschlag)", l, saving)
			notes = "Paying in instalments usually costs a surcharge of 2–5 %; ask the insurer for yearly payment. The figure is an estimate."
		} else {
			title = fmt.Sprintf("%s: платить раз в год — экономия около %s (Ratenzuschlag)", l, saving)
			notes = "Оплата частями обычно дороже на 2–5 %; попросите страховую перейти на ежегодную оплату. Сумма — оценка."
		}
	}
	return title, notes
}
