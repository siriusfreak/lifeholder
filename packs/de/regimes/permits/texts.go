package permits

import (
	"fmt"
	"strings"
	"time"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes/residencelaw"
)

// Texts of the to-dos in the owner's locale (§9.8); German legal terms stay German.

func day(t time.Time) string { return t.Format("02.01.2006") }

func who(name string) string {
	if strings.TrimSpace(name) == "" {
		return ""
	}
	return " (" + name + ")"
}

var kindRU = map[Kind]string{KindPassport: "Паспорт", KindIDCard: "ID-карта", KindResidencePermit: "Aufenthaltserlaubnis",
	KindBlueCard: "Blaue Karte EU", KindSettlementPermit: "Niederlassungserlaubnis", KindEUPermanent: "Daueraufenthalt-EU",
	KindFiktion: "Fiktionsbescheinigung", KindDrivingLicence: "Водительские права", KindPINLetter: "PIN-письмо eAT",
	KindHealthCard: "Gesundheitskarte", KindOther: "Документ"}

var kindEN = map[Kind]string{KindPassport: "Passport", KindIDCard: "ID card", KindResidencePermit: "Aufenthaltserlaubnis",
	KindBlueCard: "Blaue Karte EU", KindSettlementPermit: "Niederlassungserlaubnis", KindEUPermanent: "Daueraufenthalt-EU",
	KindFiktion: "Fiktionsbescheinigung", KindDrivingLicence: "Driving licence", KindPINLetter: "eAT PIN letter",
	KindHealthCard: "Gesundheitskarte", KindOther: "Document"}

// RenewalText implements residencelaw.Law: the title and notes of a document's renewal to-do.
func (Law) RenewalText(d Document, e time.Time, holder string, today time.Time, locale string) (title, notes string) {
	expired := e.Before(today)
	en := locale != "ru"
	name := kindRU[d.Kind]
	if en {
		name = kindEN[d.Kind]
	}
	switch {
	case d.Kind == KindPassport || d.Kind == KindIDCard:
		if en {
			title = fmt.Sprintf("%s%s expires %s: apply for a new one", name, who(holder), day(e))
			notes = "Apply early: §56 Abs. 1 Nr. 1 AufenthV asks foreigners to apply so that the new passport is issued before the old one " +
				"ends, and many countries want 6 months' validity on entry. Then check whether the eAT's Zusatzblatt needs the new passport."
		} else {
			title = fmt.Sprintf("%s%s истекает %s: оформить новый", name, who(holder), day(e))
			notes = "Подавайте заранее: §56 Abs. 1 Nr. 1 AufenthV требует подать так, чтобы новый паспорт выдали до истечения старого, " +
				"а многие страны требуют 6 месяцев действия при въезде. Потом проверьте, нужно ли внести новый паспорт в Zusatzblatt eAT."
		}
	case d.Kind.Settled():
		if en {
			title = fmt.Sprintf("eAT card%s (%s) ends %s: order a new card", who(holder), name, day(e))
			notes = "The title itself has no end; only the card does. Book the Landesamt für Einwanderung (berlin.de/einwanderung) in time."
		} else {
			title = fmt.Sprintf("Карта eAT%s (%s) до %s: заказать новую карту", who(holder), name, day(e))
			notes = "Сам титул бессрочный, истекает только карта. Запишитесь в Landesamt für Einwanderung (berlin.de/einwanderung) заранее."
		}
	case d.Kind.Residence():
		switch {
		case expired && en:
			title = fmt.Sprintf("%s%s ended %s", name, who(holder), day(e))
			notes = "If the extension was applied for before it ended, the title counts as continuing (§81 Abs. 4 AufenthG) and the " +
				"Landesamt issues a Fiktionsbescheinigung (§81 Abs. 5): add it here. If not, contact the Landesamt für Einwanderung at once."
		case expired:
			title = fmt.Sprintf("%s%s закончилась %s", name, who(holder), day(e))
			notes = "Если продление подано до окончания, титул считается действующим (§81 Abs. 4 AufenthG), и LEA выдаёт " +
				"Fiktionsbescheinigung (§81 Abs. 5): внесите её сюда. Если нет — срочно свяжитесь с Landesamt für Einwanderung."
		case en:
			title = fmt.Sprintf("%s%s ends %s: book the Landesamt für Einwanderung", name, who(holder), day(e))
			notes = "berlin.de: titles can usually be extended from 8 weeks before they end; the appointment should be 4–6 weeks before, " +
				"some offices only have slots months ahead. Apply before the end: the title then continues until the decision " +
				"(§81 Abs. 4 AufenthG)."
		default:
			title = fmt.Sprintf("%s%s до %s: записаться в Landesamt für Einwanderung", name, who(holder), day(e))
			notes = "berlin.de: продлить обычно можно не раньше чем за 8 недель до окончания, сам термин лучше за 4–6 недель; " +
				"в некоторых отделах свободные термины только через несколько месяцев. Подайте до окончания срока — тогда титул " +
				"действует до решения (§81 Abs. 4 AufenthG)."
		}
	case d.Kind == KindDrivingLicence:
		if en {
			title = fmt.Sprintf("%s%s expires %s: renew the card", name, who(holder), day(e))
			notes = "Driving licence cards issued since 19.01.2013 are valid for 15 years (§24a Abs. 1 FeV); the licence itself stays."
		} else {
			title = fmt.Sprintf("%s%s до %s: заменить карту", name, who(holder), day(e))
			notes = "Карты прав, выданные с 19.01.2013, действуют 15 лет (§24a Abs. 1 FeV); сама Fahrerlaubnis сохраняется."
		}
	case d.Kind == KindHealthCard:
		if en {
			title = fmt.Sprintf("%s%s ends %s: has the new card come?", name, who(holder), day(e))
			notes = "The Krankenkasse sends the new card itself; if it has not come, ask them (a photo may be needed)."
		} else {
			title = fmt.Sprintf("%s%s до %s: пришла ли новая карта?", name, who(holder), day(e))
			notes = "Krankenkasse присылает новую карту сама; если её нет — запросите (может понадобиться фото)."
		}
	}
	return residencelaw.Truncate(title, 200), notes
}

// neText is the «apply for the Niederlassungserlaubnis» to-do.
func (Law) SettlementText(holder string, s *Settlement, locale string) (title, notes string) {
	var missing []string
	for _, c := range s.Checks {
		if !c.OK && c.Key != "months" && c.Key != "contributions" {
			missing = append(missing, checkLabel(c, locale))
		}
	}
	if locale != "ru" {
		title = fmt.Sprintf("Niederlassungserlaubnis%s: can apply from %s (%s)", who(holder), day(*s.ReadyOn), s.Basis)
		notes = fmt.Sprintf("Months as title holder %d/%d, pension contribution months %d/%d (own payslips + DRV months typed).",
			s.TitleMonths, s.RequiredMonths, s.RVMonths, s.RequiredMonths)
		if len(missing) > 0 {
			notes += " Still open: " + strings.Join(missing, ", ") + "."
		}
		notes += " Book the Landesamt für Einwanderung (berlin.de/einwanderung)."
	} else {
		title = fmt.Sprintf("Niederlassungserlaubnis%s: можно подавать с %s (%s)", who(holder), day(*s.ReadyOn), s.Basis)
		notes = fmt.Sprintf("Месяцев с титулом %d/%d, месяцев взносов в Rentenversicherung %d/%d (свои расчётные листки + месяцы из DRV).",
			s.TitleMonths, s.RequiredMonths, s.RVMonths, s.RequiredMonths)
		if len(missing) > 0 {
			notes += " Ещё не выполнено: " + strings.Join(missing, ", ") + "."
		}
		notes += " Запишитесь в Landesamt für Einwanderung (berlin.de/einwanderung)."
	}
	return residencelaw.Truncate(title, 200), notes
}

func checkLabel(c Check, locale string) string {
	en := locale != "ru"
	switch c.Key {
	case "language":
		if en {
			return "German " + strings.ToUpper(c.Level)
		}
		return "немецкий " + strings.ToUpper(c.Level)
	case "test":
		if en {
			return "«Leben in Deutschland» / Einbürgerungstest"
		}
		return "тест «Leben in Deutschland» / Einbürgerungstest"
	case "livelihood":
		if en {
			return "livelihood secured"
		}
		return "обеспеченный Lebensunterhalt"
	}
	return c.Key
}

// absenceText is the «be back by» to-do of a long stay abroad.
func (Law) AbsenceText(holder string, by time.Time, limitMonths int, basis, locale string) (title, notes string) {
	if locale != "ru" {
		title = fmt.Sprintf("Abroad%s: be back in Germany by %s", who(holder), day(by))
		notes = fmt.Sprintf("A stay abroad over 6 months interrupts the residence for Einbürgerung (§12b Abs. 1 StAG). The title "+
			"itself ends after %d months abroad (%s) unless the Landesamt set a longer period before you left (§51 Abs. 4).",
			limitMonths, basis)
	} else {
		title = fmt.Sprintf("За границей%s: вернуться в Германию до %s", who(holder), day(by))
		notes = fmt.Sprintf("Отсутствие дольше 6 месяцев прерывает срок проживания для Einbürgerung (§12b Abs. 1 StAG). Сам "+
			"титул прекращается после %d мес. за границей (%s), если LEA заранее не установило более долгий срок (§51 Abs. 4).",
			limitMonths, basis)
	}
	return residencelaw.Truncate(title, 200), notes
}
