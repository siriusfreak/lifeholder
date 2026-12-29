package clock

import (
	"sync"
	"time"
)

// Clock is the one method time-dependent code needs. Depend on it instead of calling time.Now so
// deadlines, polling windows and token expiry can be tested at fixed instants.
type Clock interface {
	Now() time.Time
}

// System is the real wall clock.
type System struct{}

// Now returns time.Now().
func (System) Now() time.Time { return time.Now() }

// Fake is a manually driven clock for tests. It is safe for concurrent use because workers under
// test read it from other goroutines.
type Fake struct {
	mu  sync.Mutex
	now time.Time
}

// NewFake returns a Fake clock stopped at t.
func NewFake(t time.Time) *Fake { return &Fake{now: t} }

// Now returns the current fake time.
func (f *Fake) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

// Set moves the clock to t.
func (f *Fake) Set(t time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = t
}

// Advance moves the clock forward by d and returns the new time.
func (f *Fake) Advance(d time.Duration) time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
	return f.now
}

// Day is the calendar day t falls on in loc, as midnight UTC: the form a DATE column scans to and
// openapi dates are written from. A household lives on its own zone's days (HOUSEHOLD_TZ), so a
// change at 00:30 in Berlin is on that day, while t.UTC().Truncate(24*time.Hour) would give the
// day before. nil loc = UTC.
func Day(t time.Time, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.UTC
	}
	y, m, d := t.In(loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}
