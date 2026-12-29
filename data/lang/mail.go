package lang

import "embed"

// Mail is the mail module's language data: <tag>/mail/*.yaml (forward headers and markers, month
// names, the freemail providers a language's speakers use).
//
//go:embed */mail
var Mail embed.FS
