package syshealth

import (
	"fmt"
	"strings"
)

// sourceNames are the sources' names per locale (§9.8); service names stay as they are.
var sourceNames = map[string][2]string{ // ru, en
	SourceGmail:      {"Gmail", "Gmail"},
	SourceDrive:      {"Google Drive", "Google Drive"},
	SourceCalendar:   {"Google Календарь", "Google Calendar"},
	SourceBank:       {"Банки", "Banks"},
	SourceIBKR:       {"Interactive Brokers", "Interactive Brokers"},
	SourceDHL:        {"DHL", "DHL"},
	SourceEmbeddings: {"Поиск (эмбеддинги)", "Search embeddings"},
	SourceECB:        {"Курсы ЕЦБ", "ECB rates"},
	SourceLLM:        {"LLM", "LLM"},
	SourceJobs:       {"Фоновые задачи", "Background jobs"},
}

func sourceName(key, locale string) string {
	n, ok := sourceNames[key]
	if !ok {
		return key
	}
	if !strings.HasPrefix(locale, "ru") {
		return n[1]
	}
	return n[0]
}

// alertTexts are the «source failing» to-do's title and notes: the source, the count and the
// error class only (no job args, no content).
func alertTexts(locale string, src SourceHealth) (string, string) {
	name := sourceName(src.Key, locale)
	errClass := src.LastError
	if !strings.HasPrefix(locale, "ru") {
		notes := fmt.Sprintf("%d failed attempts in a row", src.Failures)
		if errClass != "" {
			notes += ", last error: " + errClass
		}
		return fmt.Sprintf("Source «%s» is failing", name),
			notes + ". Details and «Retry»: System → Source health (/health-sources)."
	}
	notes := fmt.Sprintf("%d неудачных попыток подряд", src.Failures)
	if errClass != "" {
		notes += ", последняя ошибка: " + errClass
	}
	return fmt.Sprintf("Источник «%s» не работает", name),
		notes + ". Подробности и «Повторить»: Система → Состояние (/health-sources)."
}
