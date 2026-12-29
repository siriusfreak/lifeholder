package cases

import "time"

// What both APIs show alike (ARCH-V2 §7.2: /api/cases and lifeholder.cases.v1 serve the same use
// cases, so this lives here once).

// lastActivity is the case page's «last activity»: the latest item day, or the last edit when the
// caller sees no dated item.
func (d Detail) lastActivity() time.Time {
	if d.LastActivity.IsZero() {
		return d.UpdatedAt
	}
	return d.LastActivity
}
