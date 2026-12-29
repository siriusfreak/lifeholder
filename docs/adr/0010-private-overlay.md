# ADR 0010: Distributions and private overlays

- Status: Proposed
- Date: 2026-12-24
- Related: ADR 0001 (units, build profiles), 0003 (ledgers), 0011 (rollback)

## Context

Some adapters are useful to one deployment but do not belong in the public repository: adapters for systems only
that deployment uses, adapters that rely on unofficial endpoints or scraped sessions, and anything a deployer simply
does not want to publish. The first public release keeps them in a `private/` directory inside the module, compiled
only with the build tag `private` and connected through a few hooks from `cmd/lifeholder/private_on.go`.

That is a stopgap:

- private code sits in the public tree's shape and must be kept out of the published history by hand;
- every hook is a core change made for one deployment;
- third parties who want their own adapters have no supported way to build an image with them, short of a fork;
- a fork drifts from the core.

A production deployment runs one replica with the `Recreate` strategy and migrates at start (ADR 0011). If it
follows a moving image tag such as `latest`, "roll back to the previous image" is not a one-line change.

## Decision

### 1. A distribution is a Go module that requires the public module

```
example.com/lifeholder-distro            (private repository)
├── go.mod                               require github.com/siriusfreak/lifeholder vX.Y.Z
├── lifeholder.units.yaml                include the official profile, add private units
├── plugins/<id>/                        private plugins: lifeholder.unit.yaml, Go, proto, migrations, web
├── cmd/lifeholder/                      main.go + units.gen.go, written by lhbuild
├── web/plugins/<id>/                    copied into web/src/plugins/<id> at build time
└── Dockerfile, Makefile                 build the image the deployment runs
```

```yaml
# lifeholder.units.yaml of a distribution
include: github.com/siriusfreak/lifeholder/lifeholder.units.yaml   # core + public packs + public plugins
packs: [de]
plugins:
  - example.com/lifeholder-distro/plugins/timeoffsession
  - example.com/lifeholder-distro/plugins/deskbookings
  - example.com/lifeholder-distro/plugins/unofficialcarriers
```

- Private adapters are ordinary plugins (ADR 0001): they `plugin.Register` from `init()`, import only `sdk/**`, own
  their tables in their own ledgers (ADR 0003) and contribute to published extension points (a time-off source, a
  mail signal, a carrier).
- `lhbuild` writes `cmd/lifeholder/units.gen.go` (blank imports) and `build/units.json`; the distribution's Dockerfile
  builds the web bundle from the pinned public `web/` plus its plugins' web folders, then the Go binary with
  `server.WithWebFS(dist)`.
- A distribution holds **plugins and the build only, never patches of core code.** A change the core needs goes to the
  public repository first.
- CI of a distribution builds against the public `main` nightly, so breaking SDK changes surface early while the SDK
  is v0.

### 2. The migration path from the build tag

1. The hooks in `private/` become plugins in `private/plugins/*` that call `plugin.Register`; `private_on.go` becomes
   blank imports. An archtest rule allows `private/**` to import only `sdk/**`.
2. Once green, `private/` moves into the distribution module (during the move its `go.mod` uses
   `replace github.com/siriusfreak/lifeholder => ../lifeholder`; afterwards a tag or a pseudo-version of `main`).
3. The build tag and `private_on.go` are deleted from the public repository.
4. The deployment builds from the distribution. Image name, tag scheme, environment names and database role names do
   not change, so the deployment manifest changes in exactly one place, the image reference.

Step 1 needs only the plugin contract (ADR 0001 §3), not `server.Main`. It runs as soon as that contract is merged,
not with steps 2-4.

**As built (step 1, wave 5, O2a).** The overlay is three plugins, `private/plugins/{extracarriers,timeoffsession,officemail}`,
each with a manifest and a `register` package; `private_on.go` is their blank imports and the overlay's name. They
contribute to extension points of the public modules, read in Bind: `shipments.AdapterFactory` (shipments),
`calendar.TimeOffSession` (calendar, one at most), `mail.WorkdayRule` (mail). The hook struct `extensions` keeps only
the overlay's name. The plugins are units of the graph, so the composition golden leaves units whose package is under
`lifeholder/private/` out of its module lists; every other registry is compared as before, and the overlay build
passes the same golden. Their settings keep their names; each plugin reads them through its declared configuration and
dials only its manifest's egress.

**Neutral ids (wave 6, O2r).** An overlay plugin's id names what it does, never a product, because the public tree
may name it: `extracarriers`, `timeoffsession`, `officemail`. Ids are not stored (units and `Me.enabled_modules` are
computed at every start, these plugins have no ledger, their settings keep their names), so a rename needs no
migration and no alias.

**As built (steps 2-4, wave 7c, O2b).** `private/` left the repository for a distribution, a private repository of
its own; the build tag `private`, `server/private_on.go` and its tests are deleted, and nothing else used `GO_TAGS`,
so the Makefile, the Dockerfile and docker-compose dropped it (a checkout's own make settings are an ignored
`local.mk`). The parts:

- *The module.* `module example.com/lifeholder-distro`, `require github.com/siriusfreak/lifeholder` and, while the core
  is pinned to a commit rather than a tag, a `replace` to a checkout of the core (a git submodule `core/`). Its
  `make deps-check` fails when the binary links another version of any module than the official binary does. The SDK
  is a module of its own (`github.com/siriusfreak/lifeholder/sdk`, F10), so a distribution requires it too, with its
  own `replace` while it builds against a checkout; `sdk/go.mod` requires nothing of the core. A distribution's
  plugin tests import `sdk/*` only. A database test of a distribution plugin does not find the core's migrations by
  itself (dbtest looks for `migrations/` next to `sdk/go.mod`): it blank-imports the core's `migrations` package or
  sets `LIFEHOLDER_TEST_CORE_LEDGER=<core checkout>/migrations`.
- *The profile.* `lhbuild` has the `include:` key (`include: <module path>/<file>`): the included profile's units
  come first, resolved inside the included module (its folder from `go list -m`, i.e. the require and the replace),
  then the profile's own; a unit already included is not listed twice, another unit with the same id and an include
  cycle are errors. A plugin from outside the core's module may import, of the core, only `sdk/**` (tests included):
  the core's archtest no longer sees it, Go stops only `internal/**` across modules, so `lhbuild` refuses the
  profile otherwise (`make gen-check` of the distribution). A distribution's `lifeholder.units.yaml` includes the
  core's `lifeholder.units.yaml` and adds its plugins by import path; `units.json` records the include. Its
  `cmd/lifeholder/main.go` calls `server.Main(server.WithVersion(version), server.WithOverlay("<name>"))`.
- *`WithOverlay`.* A generic option, not a hook: it only names the distribution's units in the start log
  (`overlay built in`) and in `lifeholder verify`'s units, so a distribution that replaces an overlay build keeps
  that name and the two builds' snapshots of one database are byte-identical. No core code knows the distribution's
  plugins; they contribute to the same extension points as in step 1.
- *Tests.* Go refuses an `internal` import across modules, so the plugins' own tests use the SDK only; what needs the
  core's modules next to a plugin (the overlay composed by the server, a carrier's system_status listing, a time-off
  session end to end) joins the core's package `server` through `go test -overlay`: `lhbuild -test
  testdata/server` writes the profile's units for the server's tests, and the distribution's `make test-server` puts
  that file in place of `server/units_gen_test.go` and adds its own test files. The whole `server` suite runs with
  the distribution's units, the composition golden among them; it leaves out the modules of every plugin outside this
  module (`isOverlayPlugin`) and compares every other registry. `TestPublicBuildHasNoOverlay` skips in a
  distribution's run.
- *The image.* The distribution's Dockerfile has the core's stages with the build context at its top: the core's
  `web/` with every plugin's web folder, the binary from its `./cmd/lifeholder` with the bundle in
  `core/internal/web/dist`, the core's runtime stage unchanged. Same image name, tag scheme and `VERSION`
  (`<tag>-<core's short commit>`); the labels name the distribution's commit and the core's.
- *Archtest.* The private rules are gone and every package-graph rule runs on one tag set; `TestNoPrivateOverlay`
  keeps a `private/` folder, a build constraint on `private` and an import of `<module>/private` from coming back.
- *Checked equal* against the image of the overlay build it replaces: the image builds (`make image-load`,
  linux/amd64); the core's whole `server` suite passes with the distribution's units; `make rehearse-demo` with the
  old image as old and the distribution's as new passes on the demo dumps of 1, 2 and 3 members with no allowlist,
  snapshots A, B and C byte-identical; the start lines (`packs enabled`, `overlay built in`, the `units` line with
  `profile=official`, the enabled count and every plugin version) are the same word for word; the binary links the
  same module versions. What differs: `/api/units` names the plugins' module and package under the distribution's
  path, and the image's labels.
- *Step 4* is the operator's: the deployment's image line moves to a tag built in the distribution after review;
  the distribution's README has the exact steps and the rollback (the previous tag, no schema change).
- *Not done:* the profile's name in the start report (the `units` line still says `profile=official`, the core's
  constant; showing the distribution's would change the line the switch is compared by), and a distribution's
  nightly build against `main`. `lhbuild --with` (§4) and the `go.sum` provenance check (ADR 0001 §7) stay open.

**Until step 1 lands, the hook functions that R1 introduced are a compatibility surface.** The `private/` code is
not in the public repository, so public CI cannot build it. Two rules follow:

- A public change to a hook's signature, or to the code a hook attaches to, says so in its release note. Examples:
  the calendar time-off sources, the mail workday rules, the carrier list.
- The overlay build (`-tags private`) runs green before the reference deployment upgrades.

Afterwards the same duty moves to the distribution's nightly build (§1): since O2b a distribution builds and
runs the core's `server` tests with its plugins (`make check`) before the reference deployment upgrades.

### 3. Deployments pin immutable image tags

The build already pushes a dated tag next to `latest` (`Makefile:223`). Deployments reference the dated tag, so a
rollback is a one-line revert to the previous tag, and the previous image is always available locally
(`imagePullPolicy: IfNotPresent`). Release notes name the oldest tag a release can roll back to (ADR 0011).

### 4. Third parties

The same mechanism is the supported way to build a custom image: a module with a `lifeholder.units.yaml` and
`lhbuild`. `lhbuild --with <module>@<version>` builds a one-off image without a repository, like `xcaddy`.

### 5. Contract a distribution may rely on

- The `sdk/**` packages (v0 until 1.0: may change between minor versions; the flip to a separate SDK module adds
  `apidiff` and stability tiers, ADR 0001 §8).
- The four database role names (`deploy/db-init.sql:48-56`).
- Environment names, with aliases for one release after a rename.
- Ledger isolation: a distribution's plugin never writes core tables except through ports.

## Consequences

- The public tree contains no build tag for private code, and no core hook exists for a single deployment.
- A deployment that needs private adapters builds exactly like a third party would, which keeps the extension story
  honest.
- Two repositories must be kept in step while the SDK is v0; the nightly build makes drift visible.

## Alternatives considered

- **Keep `private/` behind a build tag.** Private code in the public tree's shape, and hooks in the core for one
  deployment.
- **A fork with patches.** Drifts, and every core change becomes a merge.
- **Go `plugin` shared objects.** Need CGO and identical toolchains; the image is static.
- **Out-of-process adapters.** Cannot join RLS-scoped transactions or the outbox (ADR 0001); possible later for narrow
  value-typed ports.
