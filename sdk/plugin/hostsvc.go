package plugin

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/crypto"
	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// NewConfig is the ConfigReader of manifest m over getenv: only the declared keys, an alias read
// when its key is unset, the default when neither is.
func NewConfig(m Manifest, getenv func(string) string) ConfigReader {
	return configReader{m: m, getenv: getenv}
}

type configReader struct {
	m      Manifest
	getenv func(string) string
}

func (c configReader) Get(key string) string {
	k, ok := c.m.ConfigKeyOf(key)
	if !ok {
		panic(&host.Error{Unit: c.m.ID, Op: "Config", Msg: fmt.Sprintf("%s is not a configuration key of its manifest", key)})
	}
	for _, name := range append([]string{k.Key}, k.Aliases...) {
		if v := strings.TrimSpace(c.getenv(name)); v != "" {
			return v
		}
	}
	return k.Default
}

func (c configReader) Missing() []string {
	var out []string
	for _, k := range c.m.Config {
		if k.Required && c.Get(k.Key) == "" {
			out = append(out, k.Key)
		}
	}
	return out
}

// ErrEgress answers a request to a host the unit's manifest does not declare.
type ErrEgress struct {
	Unit, Host string
}

func (e *ErrEgress) Error() string {
	return fmt.Sprintf("unit %s may not dial %s: its manifest's egress does not list it (ADR 0001 §7)", e.Unit, e.Host)
}

// EgressClient wraps client so that it refuses every host manifest m does not declare in egress,
// before it dials (redirects included: each hop goes through the transport). A declaration with a
// check, not a sandbox: code in the process can open sockets of its own. An IP literal is always
// refused: egress names hosts only.
func EgressClient(m Manifest, client *http.Client) *http.Client {
	c := *client
	base := c.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	c.Transport = egressTransport{m: m, base: base}
	return &c
}

type egressTransport struct {
	m    Manifest
	base http.RoundTripper
}

func (t egressTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	h := r.URL.Hostname()
	if net.ParseIP(h) != nil || !t.m.EgressAllows(h) {
		if r.Body != nil {
			_ = r.Body.Close()
		}
		return nil, &ErrEgress{Unit: t.m.ID, Host: h}
	}
	return t.base.RoundTrip(r)
}

// Sealer is what the uploads and the callback states need of crypto.Sealer.
type Sealer interface {
	Seal(plaintext []byte, ad crypto.AD) (string, error)
	Open(sealed string, ad crypto.AD) ([]byte, error)
}

// States issues and checks the state parameter of callback routes: sealed with the installation's
// key and bound to the member, the unit and the route, valid for StateTTL.
type States struct {
	Sealer Sealer
	Now    func() time.Time
}

// StateTTL is how long a provider redirect may take.
const StateTTL = 30 * time.Minute

const statePurpose = "plugin.callback_state"

type statePayload struct {
	Unit      string    `json:"u"`
	Path      string    `json:"p"`
	Household uuid.UUID `json:"h"`
	Expires   int64     `json:"e"`
	Nonce     string    `json:"n"`
}

// Issue is a state for the member of sc coming back to unit's callback route path.
func (s States) Issue(sc scope.Scope, unit, path string) (string, error) {
	if err := sc.Validate(); err != nil {
		return "", err
	}
	b, err := json.Marshal(statePayload{Unit: unit, Path: path, Household: sc.HouseholdID,
		Expires: s.Now().Add(StateTTL).Unix(), Nonce: uuid.NewString()})
	if err != nil {
		return "", err
	}
	return s.Sealer.Seal(b, crypto.AD{Purpose: statePurpose, OwnerID: sc.UserID, Table: unit, RowID: path})
}

// Check reports whether state was issued to the member of sc for unit's route path and has not
// expired.
func (s States) Check(state string, sc scope.Scope, unit, path string) bool {
	if state == "" || !sc.Valid() {
		return false
	}
	b, err := s.Sealer.Open(state, crypto.AD{Purpose: statePurpose, OwnerID: sc.UserID, Table: unit, RowID: path})
	if err != nil {
		return false
	}
	var p statePayload
	if json.Unmarshal(b, &p) != nil {
		return false
	}
	return p.Unit == unit && p.Path == path && p.Household == sc.HouseholdID && s.Now().Unix() <= p.Expires
}

// CallbackHandler is a callback route's handler behind the host's check: a request without the
// member's valid state for this route answers 400 and never reaches the unit.
func (s States) CallbackHandler(unit string, r CallbackRoute) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		sc, ok := scope.From(req.Context())
		if !ok || !s.Check(req.URL.Query().Get("state"), sc, unit, r.Path) {
			http.Error(w, "invalid or expired state", http.StatusBadRequest)
			return
		}
		r.Handler.ServeHTTP(w, req)
	})
}

// CheckCallbackRoutes validates a unit's callback routes: a path of lower-case words joined by
// '/', '-' or '_', each once; a legacy path only from LegacyCallbackPaths, once in the process
// (claimed tracks it across units).
func CheckCallbackRoutes(unit string, routes []CallbackRoute, claimed map[string]string) error {
	seen := map[string]bool{}
	for _, r := range routes {
		if r.Path == "" || strings.Trim(r.Path, "abcdefghijklmnopqrstuvwxyz0123456789/-_") != "" ||
			strings.HasPrefix(r.Path, "/") || strings.Contains(r.Path, "//") || seen[r.Path] {
			return fmt.Errorf("unit %s: callback route %q: a relative path of lower-case words, each once", unit, r.Path)
		}
		seen[r.Path] = true
		if r.Handler == nil {
			return fmt.Errorf("unit %s: callback route %q has no handler", unit, r.Path)
		}
		if r.Legacy != "" {
			if !slices.Contains(LegacyCallbackPaths, r.Legacy) {
				return fmt.Errorf("unit %s: callback route %q: %s is not a legacy callback path (%s)", unit, r.Path,
					r.Legacy, strings.Join(LegacyCallbackPaths, ", "))
			}
			if o, dup := claimed[r.Legacy]; dup {
				return fmt.Errorf("unit %s: the legacy callback path %s is %s's already", unit, r.Legacy, o)
			}
			claimed[r.Legacy] = unit
		}
	}
	return nil
}
