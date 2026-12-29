package emergency

import (
	"time"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// To-do texts in the recipient's locale (§9.8). They name people and days only: never an item of
// the binder, mail or anything unmarked. The recipients of a fired switch are named (every other
// adult of the household, ADR 0008 §6a), never "the spouse".

// recipientsOr is recipients, the names of the switch's recipients joined, else the words for the
// other members of the household.
func recipientsOr(locale, recipients string) string {
	if recipients != "" {
		return recipients
	}
	return texts.Message("the_other_members_of_your_household").Pick(i18n.Locale(locale))
}

// dayText is a day as the recipient's locale writes it: day first with dots in ru and de.
func dayText(d time.Time, locale string) string {
	if l := i18n.Locale(locale).Language(); l != i18n.RU && l != i18n.DE {
		return d.Format("2 Jan 2006")
	}
	return d.Format("02.01.2006")
}

func warnText(locale, recipients string, releaseDay time.Time, days int) (title, notes string) {
	spouse := recipientsOr(locale, recipients)
	l := i18n.Locale(locale)
	return texts.Message("warn_title").Sprintf(spouse, dayText(releaseDay, locale)).Pick(l),
		texts.Message("warn_notes").Sprintf(days, spouse).Pick(l)
}

func releasedText(locale, owner string, days int) (title, notes string) {
	l := i18n.Locale(locale)
	return texts.Message("released_title").Sprintf(owner).Pick(l),
		texts.Message("released_notes").Sprintf(owner, days, owner).Pick(l)
}

func returnedText(locale, recipients string, since time.Time) (title, notes string) {
	to := recipientsOr(locale, recipients)
	l := i18n.Locale(locale)
	return texts.Message("returned_title").Sprintf(to, dayText(since, locale)).Pick(l),
		texts.Message("returned_notes").Sprintf(to).Pick(l)
}

func reviewText(locale string) (title, notes string) {
	l := i18n.Locale(locale)
	return texts.Message("review_title").Pick(l), texts.Message("review_notes").Pick(l)
}
