package server

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type fakeApplicationMail []mailport.ApplicationSignal

func (f fakeApplicationMail) ApplicationSignals(context.Context, scope.Scope, time.Time, time.Time) ([]mailport.ApplicationSignal, error) {
	return f, nil
}

// An application mail is on its day in the household zone the app was configured with
// (HOUSEHOLD_TZ), not on a zone the adapter picks itself.
func TestTaxApplicationsDayInHouseholdZone(t *testing.T) {
	at := time.Date(2026, 1, 15, 23, 30, 0, 0, time.UTC) // 00:30 on the 16th in Berlin, 18:30 on the 15th in New York
	src := fakeApplicationMail{{EmailID: uuid.New(), ReceivedAt: at, Kind: "confirmation", Domain: "example.org"}}
	for _, c := range []struct {
		zone string
		want time.Time
	}{
		{"Europe/Berlin", time.Date(2026, 1, 16, 0, 0, 0, 0, time.UTC)},
		{"America/New_York", time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC)},
	} {
		loc, err := time.LoadLocation(c.zone)
		if err != nil {
			t.Fatal(err)
		}
		got, err := taxApplications{mail: src, loc: loc}.ApplicationSignals(context.Background(), scope.Scope{}, at, at)
		if err != nil || len(got) != 1 {
			t.Fatalf("%s: %v %v", c.zone, got, err)
		}
		if !got[0].ReceivedOn.Equal(c.want) {
			t.Errorf("%s: received on %v, want %v", c.zone, got[0].ReceivedOn, c.want)
		}
	}
}
