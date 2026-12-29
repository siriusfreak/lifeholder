package export

// Part is a unit's contribution to the archive (ADR 0001 §4 and §7, ADR 0002 list 15): its tables
// (Source), its generated summaries (Summaries), or both. The archive reads the parts in ascending
// Rank, parts of one rank in the order they were handed over (the units' order). The composition
// root gives the core's parts the ranks of the archive's order since R1 (server,
// wire_export.go), so a unit's part lands where its rank puts it among them.
type Part struct {
	Rank      int
	Source    Source
	Summaries Summaries
}
