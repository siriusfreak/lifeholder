//go:build !linux

package parsebox

// applyLimits sets only the Go runtime's soft memory limit off Linux (the Mac a developer tests
// on): the process separation still works, the hard limits do not.
func applyLimits(l limits) error {
	setMemoryLimit(l)
	return nil
}

// peakRSS is unknown off Linux.
func peakRSS() int64 { return 0 }
