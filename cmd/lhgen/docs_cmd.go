package main

import (
	"fmt"
	"io"
)

// docs registers `lhgen docs` (D1): the generated unit reference under docs/units/reference/.
func init() {
	commands["docs"] = command{usage: "docs [-check] [-root DIR]  write the unit reference docs/units/reference/ from the Go declarations",
		run: func(args []string, stdout, stderr io.Writer) error {
			if code := runDocs(args, stdout, stderr); code != 0 {
				return fmt.Errorf("docs: status %d", code)
			}
			return nil
		}}
}
