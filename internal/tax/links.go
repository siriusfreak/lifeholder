package tax

import (
	"fmt"

	"github.com/google/uuid"
)

// The in-app addresses of tax records the server builds (search results, tool answers): the
// record's section of its year with ?open=<kind>:<id>, the routes of «Бумаги и дела → Налоги»
// (web/src/modules/tax/paths.ts) — not the old /tax?year=&view= the web app redirects.

// ItemURL is a tax item on «Декларация → позиции» of its year.
func ItemURL(year int, id uuid.UUID) string {
	return fmt.Sprintf("/papers/tax/%d/declaration/items?open=tax_item:%s", year, id)
}

// FindingURL is a finding on «Декларация → проверки» of its year.
func FindingURL(year int, id uuid.UUID) string {
	return fmt.Sprintf("/papers/tax/%d/declaration/checks?open=tax_finding:%s", year, id)
}
