//go:build !dev

package server

import (
	"context"
	"io"

	"github.com/siriusfreak/lifeholder/sdk/llm"
)

// devBuild is false in every image we ship, so BLOB_BACKEND=memory and LLM_FAKE refuse to start.
const devBuild = false

func fakeLLM(getenv func(string) string) (llm.Builder, bool) { return nil, false }

// runDevCommand: production binaries have no dev subcommands (the tax demo seed is -tags dev).
func runDevCommand(context.Context, []string, func(string) string, io.Writer) (int, bool) {
	return 0, false
}
