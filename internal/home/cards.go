package home

import (
	"errors"
	"fmt"
)

// Card is a unit's contribution to Home's brief (ADR 0001 §4, ADR 0002 list 15): the figure ports it
// serves (in the core: finance the month's money, forecast the balance line and the net worth,
// syshealth the sources line). A card may fill any of them; each port has one contributor at most,
// and a port nobody contributes leaves its part out of the brief, as a nil port of Deps does.
type Card struct {
	Money    Money
	Forecast Forecast
	Sources  Sources
}

// UseCards fills d's figure ports from the cards, in their order. A port that d already has or two
// cards fill is an error naming it.
func (d *Deps) UseCards(cards ...Card) error {
	var errs []error
	fill := func(name string, have bool, set func()) {
		if have {
			errs = append(errs, fmt.Errorf("home: the %s port is filled twice", name))
			return
		}
		set()
	}
	for _, c := range cards {
		if c.Money != nil {
			fill("money", d.Money != nil, func() { d.Money = c.Money })
		}
		if c.Forecast != nil {
			fill("forecast", d.Forecast != nil, func() { d.Forecast = c.Forecast })
		}
		if c.Sources != nil {
			fill("sources", d.Sources != nil, func() { d.Sources = c.Sources })
		}
		if c.Money == nil && c.Forecast == nil && c.Sources == nil {
			errs = append(errs, errors.New("home: a card without a port"))
		}
	}
	return errors.Join(errs...)
}
