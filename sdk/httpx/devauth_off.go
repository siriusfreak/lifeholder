//go:build !dev

package httpx

import (
	"errors"
	"log/slog"
)

// DevAuthCompiled reports whether this binary contains the dev auth bypass.
const DevAuthCompiled = false

// DevAuth always fails in production builds; the bypass exists only under -tags dev.
func DevAuth(string, string, UserResolver, func(string) string, *slog.Logger) (Middleware, error) {
	return nil, errors.New("httpx: dev auth is not compiled into this binary (build with -tags dev)")
}
