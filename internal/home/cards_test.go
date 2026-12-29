package home

import (
	"strings"
	"testing"
)

func TestUseCardsFillsEachPortOnce(t *testing.T) {
	money, forecast, sources := &fakeMoney{}, fakeForecast{}, fakeSources{}
	var d Deps
	if err := d.UseCards(Card{Money: money}, Card{Forecast: forecast}, Card{Sources: sources}); err != nil {
		t.Fatal(err)
	}
	if d.Money != money || d.Forecast != forecast || d.Sources != sources {
		t.Fatalf("deps %+v", d)
	}
	// One unit may serve several parts of the brief.
	var both Deps
	if err := both.UseCards(Card{Money: money, Sources: sources}); err != nil || both.Money != money || both.Sources != sources ||
		both.Forecast != nil {
		t.Fatalf("deps %+v, %v", both, err)
	}
	for name, tc := range map[string]struct {
		have  Deps
		cards []Card
		want  string
	}{
		"two cards": {Deps{}, []Card{{Forecast: forecast}, {Forecast: forecast}}, "the forecast port is filled twice"},
		"deps too":  {Deps{Money: money}, []Card{{Money: money}}, "the money port is filled twice"},
		"empty":     {Deps{}, []Card{{}}, "a card without a port"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := tc.have.UseCards(tc.cards...); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err %v, want %q", err, tc.want)
			}
		})
	}
}
