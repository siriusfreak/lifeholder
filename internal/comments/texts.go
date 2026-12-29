package comments

import "fmt"

// Texts of the to-do the person asked gets, in their locale (§9.8). They name the asker and the kind
// of record only: the record's name, amount and the question stay in the thread, which follows the
// record's visibility, while a to-do is kept after the record went private again.

var kindWord = map[string]map[string]string{
	"ru": {KindTransaction: "платёж", KindDocument: "документ", KindSubscription: "договор"},
	"en": {KindTransaction: "a payment", KindDocument: "a document", KindSubscription: "a contract"},
}

func requestTaskText(locale, kind, subjectKind, asker, url string) (title, notes string) {
	if locale != "ru" {
		locale = "en"
	}
	what := kindWord[locale][subjectKind]
	if locale != "ru" {
		if asker == "" {
			asker = "Your partner"
		}
		if kind == RequestReview {
			return fmt.Sprintf("Review %s (asked by %s)", what, asker),
				"Open it, check it and mark the review done in its comments: " + url
		}
		return fmt.Sprintf("%s asks about %s", asker, what), "Open it and answer in its comments: " + url
	}
	if asker == "" {
		asker = "Супруг(а)"
	}
	if kind == RequestReview {
		return fmt.Sprintf("Проверить %s (просит %s)", what, asker),
			"Откройте, проверьте и отметьте проверку в обсуждении: " + url
	}
	return fmt.Sprintf("%s спрашивает про %s", asker, what), "Откройте и ответьте в обсуждении: " + url
}
