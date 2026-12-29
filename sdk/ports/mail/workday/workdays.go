package workday

import (
	"regexp"
	"strings"
)

var (
	dateLabel = regexp.MustCompile(`(?im)^[\s*]*(date|datum|when|wann|booking date|reservation date|day|tag|дата)\s*:\s*(.+)$`)
	// knownCities are cities an office or coworking mail may name (the classification compares them with the
	// office address); also accepted as trip destinations.
	knownCities = []string{"Berlin", "Amsterdam", "Hamburg", "München", "Munich", "Frankfurt", "Köln", "Cologne", "Düsseldorf",
		"Stuttgart", "Leipzig", "Dresden", "Hannover", "Nürnberg", "London", "Paris", "Brussels", "Brüssel", "Rotterdam",
		"Utrecht", "The Hague", "Den Haag", "Vienna", "Wien", "Zürich", "Zurich", "Prague", "Prag", "Warsaw", "Warschau",
		"Copenhagen", "Kopenhagen", "Stockholm", "Dublin", "Madrid", "Barcelona", "Lisbon", "Lissabon", "Milan", "Mailand"}
	cityRe = regexp.MustCompile(`\b(` + strings.Join(knownCities, "|") + `)\b`)
)
