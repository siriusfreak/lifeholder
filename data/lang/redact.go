package lang

import "embed"

// Redaction holds each language's redaction words (<tag>/redact.yaml, catalogue kind
// "redaction"): the labels identifiers are printed under and the national shapes printed after
// them. register.go hands every file to lifeholder/sdk/llm when this package loads; a broken file
// stops the binary.
//
//go:embed */redact.yaml
var Redaction embed.FS
