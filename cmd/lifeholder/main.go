// Command lifeholder is the official binary of the household data platform: the server (package
// server) with the units of the official build profile, which units.gen.go links (lhbuild, from
// lifeholder.units.yaml). A distribution has its own main package of the same shape (ADR 0010 §1).
package main

import "github.com/siriusfreak/lifeholder/server"

// version is set at build time (-ldflags "-X main.version=...").
var version = "dev"

func main() { server.Main(server.WithVersion(version)) }
