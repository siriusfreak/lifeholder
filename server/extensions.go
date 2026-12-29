package server

// extensions are what the composition root knows of a distribution's own units (ADR 0010). A
// distribution is a Go module of its own that requires this one: its lifeholder.units.yaml
// includes the official profile and adds its plugins, its main package links them (lhbuild's
// units.gen.go) and calls Main. Its plugins register themselves (plugin.Register) and contribute
// their adapters to the published extension points like any plugin: carriers
// (shipments.AdapterFactory), workday mail rules (mail.WorkdayRule), a time-off session
// (calendar.TimeOffSession). Nothing here hooks into them.
type extensions struct {
	// name is the overlay's name WithOverlay gave ("" = none): logged at start ("overlay built in")
	// and reported by lifeholder verify.
	name string
}

// overlayName is the binary's WithOverlay: Main sets it before any subcommand runs, so the server
// and lifeholder verify report the same name.
var overlayName string

// overlay is the binary's extensions: none in the official binary.
func overlay() extensions { return extensions{name: overlayName} }
