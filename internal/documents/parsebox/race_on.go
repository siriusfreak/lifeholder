//go:build race

package parsebox

// raceBuild: a race-detector build maps terabytes of shadow memory, which RLIMIT_DATA counts, so
// its workers run without that limit (tests only; production builds have no race detector).
const raceBuild = true
