//go:build race

package girocode

// raceEnabled: the race detector slows the code tenfold and changes what it allocates.
const raceEnabled = true
