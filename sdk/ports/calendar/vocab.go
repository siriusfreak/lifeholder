package calendar

// The open value sets of the workday log (ADR 0002 §3): where an imported piece of evidence came
// from (a time-off source and the way it arrived) and what decided a logged day. The values below
// are the module's; a time-off plugin (X8) adds its own. The database checks only the shape.
const (
	SetEvidenceSource = "workday_evidence.source"
	SetDaySource      = "workday_log.source"
)
