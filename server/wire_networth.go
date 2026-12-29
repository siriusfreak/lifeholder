package server

import (
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	investport "github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/internal/networth"
	recvport "github.com/siriusfreak/lifeholder/internal/receivables/port"
)

// wireNetworth builds the net worth module (backlog item 9, §9.30) from read ports, all called in
// the caller's scope: finance (balances, bookings, feed health), invest (broker valuations) and
// identity (history start), receivables (networthClaims over receivables/port.Reader: the open
// Kaution and other claims). tasks opens and closes the savings-term to-dos.
func wireNetworth(d wireDeps, fin finport.ForecastReader, health finport.FeedHealth, bookings finport.Bookings,
	valuations investport.ValuationReader, claims recvport.Reader, tasks networth.Tasks) (*networth.Module, error) {
	var receivables networth.ClaimSource
	// The finance booking reader also gives the sums of bookings hidden from the viewer (§9.99).
	undisclosed, _ := bookings.(finport.Undisclosed)
	if claims != nil {
		receivables = networthClaims{r: claims}
	}
	return networth.New(networth.Deps{DB: d.Pools.ForModule(), Publisher: d.Publisher, Jobs: d.Jobs, Tasks: tasks,
		Location: d.Loc, Clock: clockFunc(d.Now), Logger: d.Logger,
		Sources: networth.Sources{Finance: fin, Bookings: bookings, Health: health, Valuations: valuations, Undisclosed: undisclosed,
			HistoryStart: d.HistoryStart, Receivables: receivables}})
}
