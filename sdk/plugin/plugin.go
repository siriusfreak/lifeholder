// Package plugin is the contract of packs and plugins (ADR 0001 §2-3, §7, §11): the manifest
// (lifeholder.unit.yaml, generated into unit_gen.go by lhgen unit), the definition a plugin
// registers from its init (Def, Register), the host it is built from (Host: host.Host plus its
// manifest, its declared configuration, the parse box and the uploads), the startup check of
// declared against implemented capabilities (Inspect, CheckCapabilities) and the trust rules the
// host applies (egress-checked HTTP clients, the system role only with system_fanout, callback
// routes with a state the host checks).
//
// Outside code reaches it as lifeholder/sdk/plugin (type aliases, ADR 0001 §8).
//
// Stability: experimental
package plugin

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"reflect"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"

	"github.com/siriusfreak/lifeholder/sdk/db"
	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ErrNotConfigured from Build disables the unit without failing the start (activation:
// when_configured without its required configuration). It shows as "not configured" in the
// startup report and in Settings → System. A unit with activation always that answers it stops
// the start.
var ErrNotConfigured = errors.New("plugin: not configured")

// Def is what a plugin registers from its init (ADR 0001 §3).
type Def struct {
	// Manifest is the unit's manifest, generated from lifeholder.unit.yaml (unit_gen.go).
	Manifest Manifest
	// Build makes the unit's module from its host. ErrNotConfigured disables the unit.
	Build func(h Host) (module.Module, error)
	// Bind runs once every unit is built (nil: nothing to bind): the contributions to the unit's
	// extension points are complete (host.All), the ports of the units it requires are there.
	Bind func(h Host) error
	// Migrations are the unit's own ledger (ADR 0003): *.sql at the root, named
	// <version>_<what>.sql. Only an enabled unit runs it; the manifest declares the capability
	// migrations and the tables it owns.
	Migrations fs.FS
	// RequiresCore is the lowest core migration version the unit's SQL relies on (0: none).
	RequiresCore int64
	// Locales are the unit's message catalogues (locales/<tag>.yaml, ADR 0009), with the
	// capability messages.
	Locales fs.FS

	// pkg is the import path of the package that registered it (provenance, ADR 0001 §7).
	pkg string
}

// Package is the import path of the package that registered the definition; for one that was
// not registered (a test's), the package of its Build function.
func (d Def) Package() string {
	if d.pkg == "" && d.Build != nil {
		if f := runtime.FuncForPC(reflect.ValueOf(d.Build).Pointer()); f != nil {
			return funcPackage(f.Name())
		}
	}
	return d.pkg
}

// Host is what a plugin is built from: the platform's host (ADR 0001 §3) and what only a unit with
// a manifest has.
type Host interface {
	host.Host
	// Manifest is the unit's own manifest.
	Manifest() Manifest
	// Config reads the unit's declared configuration keys (aliases resolved, defaults applied);
	// reading an undeclared key is a wiring bug. Getenv answers the same.
	Config() ConfigReader
	// ParseBox parses untrusted files in a worker process under rlimits (ADR 0001 §7).
	ParseBox() ParseBox
	// Uploads hands over the files members uploaded through POST /api/uploads (ADR 0001 §9).
	Uploads() Uploads
	// CallbackState is the state parameter of a provider redirect that comes back to the unit's
	// callback route path for the member of sc: the host checks it before the route's handler runs.
	CallbackState(ctx context.Context, sc scope.Scope, path string) (string, error)
}

// ConfigReader reads a unit's declared configuration.
type ConfigReader interface {
	// Get is the value of key (or of one of its aliases, read when key is unset), else its
	// default. An undeclared key panics with a *host.Error: the unit's manifest must name it.
	Get(key string) string
	// Missing lists the required keys without a value.
	Missing() []string
}

// ParseBox is the untrusted file parsing of the documents module (internal/documents/parsebox):
// each call runs in a worker process of the binary under rlimits.
type ParseBox interface {
	// PageTexts are a PDF's text per page.
	PageTexts(ctx context.Context, pdf []byte) ([]string, error)
	// ImageToPDF wraps an image (JPEG, PNG) into a one-page PDF.
	ImageToPDF(ctx context.Context, img []byte) ([]byte, error)
	// Merge joins PDFs in order.
	Merge(ctx context.Context, parts ...[]byte) ([]byte, error)
}

// Upload is a file a member uploaded.
type Upload struct {
	Name        string
	ContentType string
	Data        []byte
}

// Uploads takes the files of POST /api/uploads by their token.
type Uploads interface {
	// Take returns the upload of token and removes it: a token works once, only for the member
	// who uploaded the file, and only until it expires.
	Take(ctx context.Context, sc scope.Scope, token string) (Upload, error)
}

// ErrUploadGone answers a token that is unknown, used, expired or another member's.
var ErrUploadGone = errors.New("plugin: the upload is gone (used, expired or not yours)")

// CallbackRoute is an authenticated GET route a unit needs for a provider redirect (ADR 0001 §9):
// GET /api/<unit>/callback/<Path>. The host checks its state query parameter (CallbackState)
// before Handler runs; the request carries the member's scope.
type CallbackRoute struct {
	Path    string
	Handler http.Handler
	// Legacy is one of LegacyCallbackPaths that the host also routes here, because deployers
	// registered it with the provider; empty for none.
	Legacy string
}

// MigrationsProvider is a pack (pack.Pack) with a ledger of its own (ADR 0003 §1): its source,
// named pack.<id>. A plugin hands its ledger over in Def.Migrations instead.
type MigrationsProvider interface {
	Migrations() db.Source
}

// LegacyCallbackPaths are the redirect paths of today's integrations, which the host keeps as
// aliases once a unit's CallbackRoute names them: Enable Banking's (internal/finance/bank.go) and
// Google's (internal/mail/config.go). A core route on the same path wins while it exists.
var LegacyCallbackPaths = []string{"/api/bank/callback", "/api/google/callback"}

// CallbackRoutesProvider is a module with callback routes.
type CallbackRoutesProvider interface {
	CallbackRoutes() []CallbackRoute
}

// CallbackPrefix is the path below which a unit's callback routes are: /api/<unit>/callback/.
func CallbackPrefix(unit string) string { return "/api/" + unit + "/callback/" }

var (
	regMu      sync.Mutex
	registered []Def
)

// Register adds a plugin's definition; call it from the plugin's init. A bad manifest or a
// second definition with the same id panics, naming both packages.
func Register(d Def) {
	pkg := callerPackage()
	if d.pkg == "" {
		d.pkg = pkg
	}
	if err := d.check(); err != nil {
		panic(fmt.Sprintf("plugin.Register from %s: %v", d.pkg, err))
	}
	regMu.Lock()
	defer regMu.Unlock()
	for _, o := range registered {
		if o.Manifest.ID == d.Manifest.ID {
			panic(fmt.Sprintf("plugin.Register: unit %s registered twice, by %s and %s", d.Manifest.ID, o.pkg, d.pkg))
		}
	}
	registered = append(registered, d)
}

// Registered are the registered plugins, sorted by id.
func Registered() []Def {
	regMu.Lock()
	defer regMu.Unlock()
	out := slices.Clone(registered)
	slices.SortFunc(out, func(a, b Def) int { return strings.Compare(a.Manifest.ID, b.Manifest.ID) })
	return out
}

// check validates a definition before it is registered.
func (d Def) check() error {
	if err := d.Manifest.Check(); err != nil {
		return fmt.Errorf("unit %s: %w", d.Manifest.ID, err)
	}
	if d.Manifest.Kind != KindPlugin {
		return fmt.Errorf("unit %s: kind %s registers through its own registry (packs: pack.Register)", d.Manifest.ID, d.Manifest.Kind)
	}
	if d.Build == nil {
		return fmt.Errorf("unit %s has no Build", d.Manifest.ID)
	}
	return nil
}

// Check validates a definition as Register does (for definitions built in tests).
func (d Def) Check() error { return d.check() }

// callerPackage is the import path of Register's caller's package.
func callerPackage() string {
	pc, _, _, ok := runtime.Caller(2)
	if !ok {
		return ""
	}
	return funcPackage(runtime.FuncForPC(pc).Name())
}

// funcPackage cuts a function's full name ("example.com/x/y.init.0") to its package path.
func funcPackage(name string) string {
	slash := strings.LastIndex(name, "/")
	dot := strings.Index(name[slash+1:], ".")
	if dot < 0 {
		return name
	}
	return name[:slash+1+dot]
}

// Provenance is where a unit's code comes from (ADR 0001 §7): the Go module that holds its package
// and that module's version from the build info ("(devel)" for the main module).
type Provenance struct {
	Package string `json:"package"`
	Module  string `json:"module"`
	Version string `json:"version"`
}

// ProvenanceOf finds the module of pkg in the binary's build info.
func ProvenanceOf(pkg string) Provenance {
	p := Provenance{Package: pkg}
	bi, ok := debug.ReadBuildInfo()
	if !ok || pkg == "" {
		return p
	}
	mods := append([]*debug.Module{&bi.Main}, bi.Deps...)
	for _, m := range mods {
		if m == nil || m.Path == "" {
			continue
		}
		if (pkg == m.Path || strings.HasPrefix(pkg, m.Path+"/")) && len(m.Path) > len(p.Module) {
			p.Module, p.Version = m.Path, m.Version
			if m.Replace != nil {
				p.Version = m.Replace.Version
			}
		}
	}
	return p
}
