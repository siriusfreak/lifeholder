// Package identity is identity's published port: household settings, persons and relationships, the
// history start.
//
// What other modules may import from identity (§9.7): the household's "load data
// since" setting, where the household lives (Settings), its persons and relationships (Persons, ADR
// 0008 §1) and the event identity publishes when a household setting changes.
//
// Its declarations moved here from internal/identity/port (roadmap F10b), which aliases them for
// the module and the core.
//
// Stability: experimental
package identity

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Event kind and subject published by identity when a household setting changes. The payload
// holds enums only: {"history_start": "earlier"|"later"} when the "load data since" date moved,
// {"settings": "changed"} when one of the settings of Settings changed, {"persons": "changed"} when a
// member confirmed or corrected a relationship (several keys when several did).
const (
	KindHouseholdUpdated = "identity.household_updated"
	SubjectHousehold     = "household"

	PayloadHistoryStart = "history_start"
	HistoryStartEarlier = "earlier"
	HistoryStartLater   = "later"

	PayloadSettings = "settings"
	SettingsChanged = "changed"
)

// DefaultHistoryStart is the date every household starts with (the migration's column default).
var DefaultHistoryStart = time.Date(2025, time.January, 1, 0, 0, 0, 0, time.UTC)

// HistoryStart reads the household's "load data since" date: mail and bank imports skip anything
// received or booked before it. The answer is a date at 00:00 UTC, read in the caller's scope.
type HistoryStart interface {
	HistoryStart(ctx context.Context, s scope.Scope) (time.Time, error)
}

// Fixed is a HistoryStart that always answers the same date (tests, modules built without
// identity).
type Fixed time.Time

// HistoryStart implements HistoryStart.
func (f Fixed) HistoryStart(context.Context, scope.Scope) (time.Time, error) {
	return time.Time(f), nil
}

// MovedEarlier reports whether e is a household update that moved the "load data since" date
// earlier, which asks mail and finance to catch up on the gap.
func MovedEarlier(e events.Event) bool {
	if e.Kind != KindHouseholdUpdated || len(e.Payload) == 0 {
		return false
	}
	var p map[string]string
	if json.Unmarshal(e.Payload, &p) != nil {
		return false
	}
	return p[PayloadHistoryStart] == HistoryStartEarlier
}

// Household is where a household lives (ADR 0004 §4): its country, region, time zone, currency,
// default language and postal address. Its fields are never empty except the address's: a
// household whose settings were not filled yet reads the installation's defaults (an existing
// household without a country counts as DE).
type Household struct {
	ID uuid.UUID
	// Country is the ISO 3166-1 alpha-2 code ("DE").
	Country string
	// Region is the ISO 3166-2 code ("DE-BE"), or Country for a country without regions.
	Region string
	// Timezone is the IANA zone ("Europe/Berlin"); Location is it loaded.
	Timezone string
	Location *time.Location
	// Currency is the ISO 4217 code ("EUR").
	Currency string
	// LocaleDefault is the language of a member who has not chosen one (BCP 47, "en").
	LocaleDefault string
	Address       Address
	// ContentLanguages are the languages the household's records are written in (ADR 0009 §1),
	// language codes without a country, most important first ("de", "en", "ru"): full-text search
	// configurations, query expansion and the language enums of extraction schemas follow them.
	// Never empty: a household that set none reads its packs' languages, its members' languages and
	// en; one that existed before the setting reads de, en, ru (filled once by the migration).
	ContentLanguages []string
}

// Address is a postal address in the household's country; an empty field is unknown.
type Address struct {
	Street     string `json:"street,omitempty"`
	PostalCode string `json:"postal_code,omitempty"`
	// Locality is the city or town: the place line of the household's letters.
	Locality string `json:"locality,omitempty"`
}

// IsZero reports whether no field of a is known.
func (a Address) IsZero() bool { return a == Address{} }

// Settings reads the caller's household's settings, in the caller's scope (a job's scope
// included). The answer is cached for a short while (30 s) and dropped when identity publishes
// identity.household_updated, so a module may ask on every request.
type Settings interface {
	Settings(ctx context.Context, s scope.Scope) (Household, error)
}

// FixedSettings is a Settings that always answers the same household settings, with the caller's
// household id (tests, modules built without identity).
type FixedSettings Household

// Settings implements Settings.
func (f FixedSettings) Settings(_ context.Context, s scope.Scope) (Household, error) {
	h := Household(f)
	h.ID = s.HouseholdID
	return h, nil
}
