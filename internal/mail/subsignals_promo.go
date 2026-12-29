package mail

import (
	"regexp"
	"time"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
)

// A promo signal needs the promo to be the reader's own contract («Ihr Tarif», «Auftragsbestätigung»,
// «Kundennummer») and the mail not to be an advert inviting to take one («Jetzt 6 Monate für 9,99 €
// sichern»). Unlike a trial advert, «Neukunden» is no advert word here: «Ihr Neukundenbonus» is news.
var (
	promoOwn = regexp.MustCompile(`(?i)((?:\bihr|\bihre|\bihren|\bihrem|\bdein|\bdeine|\bdeinen|\bdeinem)\s+(?:\S+\s+){0,2}?` +
		`(?:vertrag|vertrags\w*|tarif\w*|auftrag|bestellung|anschluss|aktionspreis|aktionsrabatt|rabatt|neukunden\w*|\w*bonus|abo\w*|` +
		`mitgliedschaft|kundenkonto|monatspreis|grundpreis|preisvorteil)|auftragsbestätigung|auftragsbestaetigung|vertragsbestätigung|` +
		`vertragsbestaetigung|vertragszusammenfassung|bestellbestätigung|bestellbestaetigung|auftragseingang|kundennummer|` +
		`vertragsnummer|\byour\s+(?:\S+\s+)?(?:plan|subscription|contract|order|discount|promotion|membership))`)
	promoAdvert = regexp.MustCompile(`(?i)(jetzt\s+(?:\S+\s+){0,3}?(?:sichern|wechseln|bestellen|zugreifen|buchen|abschließen|abschliessen|` +
		`upgraden|testen)|nur\s+für\s+kurze\s+zeit|angebot\s+(?:ist\s+)?gültig|aktion\s+(?:ist\s+)?gültig|solange\s+der\s+vorrat|` +
		`limited\s+time|offer\s+(?:ends|valid|expires)|sign\s+up\s+now|order\s+now|switch\s+now|upgrade\s+now|` +
		`hier\s+(?:\S+\s+)?(?:wechseln|bestellen|sichern))`)
)

// ReadSignals is everything an email says about subscriptions: the kind ReadSignal finds and,
// besides it, an introductory price or Neukundenbonus of the reader's own contract (promo_end; not
// in a cancellation, whose promo is over).
func ReadSignals(subject, body string, receivedAt time.Time) []port.SubscriptionSignal {
	var out []port.SubscriptionSignal
	sig, ok := ReadSignal(subject, body, receivedAt)
	if ok {
		out = append(out, sig)
	}
	if ok && sig.Kind == port.SignalCancellation {
		return out
	}
	// A price adjustment («Preisanpassung», «neuer Preis ab …») is no promo's end unless it speaks
	// of a promo: its new price must keep its own alert (and Sonderkündigungsrecht).
	if ok && sig.Kind == port.SignalPriceChange && !port.HasPromoWording(subject+"\n"+body) {
		return out
	}
	if promo, ok := ReadPromoSignal(subject, body, receivedAt); ok {
		out = append(out, promo)
	}
	return out
}

// ReadPromoSignal reads a promo_end signal: the reader's own contract with an introductory price or
// a Neukundenbonus (port.ReadPromo), never an advert.
func ReadPromoSignal(subject, body string, receivedAt time.Time) (port.SubscriptionSignal, bool) {
	text := subject + "\n" + body
	if !promoOwn.MatchString(text) || promoAdvert.MatchString(text) {
		return port.SubscriptionSignal{}, false
	}
	day := time.Date(receivedAt.Year(), receivedAt.Month(), receivedAt.Day(), 0, 0, 0, 0, time.UTC)
	// A promo end named in a mail is not before the mail (a month back for «bis Ende letzten Monats»).
	p, ok := port.ReadPromo(text, day.AddDate(0, -1, 0))
	if !ok {
		return port.SubscriptionSignal{}, false
	}
	return port.SubscriptionSignal{Kind: port.SignalPromoEnd, ReceivedAt: receivedAt, Amount: p.PromoPrice, EffectiveOn: p.Until,
		Promo: &p}, true
}
