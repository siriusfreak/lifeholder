//go:build race

package pdfops

// raceEnabled: the race detector slows the code tenfold, so wall-time bounds are not checked.
const raceEnabled = true
