package export

// Skipped is a record or file left out, with a reason code.
type Skipped struct {
	Kind   string `json:"kind"`
	ID     string `json:"id,omitempty"`
	Title  string `json:"title,omitempty"`
	Reason string `json:"reason"`
}
