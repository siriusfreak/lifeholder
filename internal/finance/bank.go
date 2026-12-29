package finance

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	identport "github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/crypto"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Sealer seals secrets at rest (crypto.Sealer): bank session ids and authorisation codes.
type Sealer interface {
	Seal(plaintext []byte, ad crypto.AD) (string, error)
	Open(sealed string, ad crypto.AD) ([]byte, error)
}

// CallbackPath is the bank provider's redirect target (§9.4, §9.6). It stays here although the
// provider is a plugin (ADR 0001 §9): every deployer registered it with Enable Banking.
const CallbackPath = "/api/bank/callback"

// BankConfig tunes linking and syncing.
type BankConfig struct {
	// RedirectURL is PUBLIC_ORIGIN + CallbackPath, registered in the Enable Banking app.
	RedirectURL string
	// Consent requested at the bank (capped by the bank's maximum); default 180 days.
	Consent time.Duration
	// InitialHistory is the fallback window of a first sync or re-sync (default 90 days): such a
	// sync asks from the household's "load data since" date, and only when the bank refuses that
	// range (HTTP 400/422) it asks again from InitialHistory ago (never before the date).
	InitialHistory time.Duration
	// ExpiryWarning: bank.consent_expiring this long before the consent ends; default 14 days.
	ExpiryWarning time.Duration
	// MaxScheduledPerDay: unattended syncs per account and day (§9.6: at most two).
	MaxScheduledPerDay int
	// Location of the household: the scheduled-sync quota day and "today" of the date range.
	Location *time.Location
}

func (c BankConfig) withDefaults() BankConfig {
	if c.Consent <= 0 {
		c.Consent = 180 * 24 * time.Hour
	}
	if c.InitialHistory <= 0 {
		c.InitialHistory = 90 * 24 * time.Hour
	}
	if c.ExpiryWarning <= 0 {
		c.ExpiryWarning = 14 * 24 * time.Hour
	}
	if c.MaxScheduledPerDay <= 0 || c.MaxScheduledPerDay > 2 {
		c.MaxScheduledPerDay = 2
	}
	if c.Location == nil {
		c.Location = time.UTC
	}
	return c
}

// Bank holds the bank-connection use cases: linking (auth, callback, session exchange), syncing
// and consent upkeep. provider is nil while no bank plugin is configured (Module.UseBankLinks).
type Bank struct {
	db       DB
	svc      *Service
	provider BankProvider
	// households answers the household's country, the default of the bank list and of a link;
	// nil reads DE (tests, a module built without identity).
	households identport.Settings
	sealer     Sealer
	jobs       Inserter
	clock      clock.Clock
	cfg        BankConfig
	logger     *slog.Logger

	mu    sync.Mutex
	banks map[string]cachedBanks
}

type cachedBanks struct {
	at   time.Time
	list []ASPSP
}

// NewBank builds the bank use cases.
func NewBank(db DB, svc *Service, provider BankProvider, sealer Sealer, ins Inserter, c clock.Clock, cfg BankConfig,
	logger *slog.Logger) *Bank {
	return &Bank{db: db, svc: svc, provider: provider, sealer: sealer, jobs: ins, clock: c, cfg: cfg.withDefaults(),
		logger: logger, banks: map[string]cachedBanks{}}
}

func (b *Bank) today() time.Time {
	n := b.clock.Now().In(b.cfg.Location)
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, time.UTC)
}

// bankListTTL caches the bank list: it changes rarely and the API counts calls.
const bankListTTL = 24 * time.Hour

// UseHouseholds sets where the household's country is read (identity's settings).
func (m *Module) UseHouseholds(s identport.Settings) { m.bank.households = s }

// defaultCountry is the country of the bank list without households (tests).
const defaultCountry = "DE"

// country is the country a bank call of sc is for: the one given, else the household's.
func (b *Bank) country(ctx context.Context, sc scope.Scope, given string) (string, error) {
	if given != "" {
		return given, nil
	}
	if b.households == nil {
		return defaultCountry, nil
	}
	h, err := b.households.Settings(ctx, sc)
	if err != nil {
		return "", err
	}
	return h.Country, nil
}

// Banks lists the banks of a country (cached); country "" is the household's.
func (b *Bank) Banks(ctx context.Context, sc scope.Scope, country string) ([]ASPSP, error) {
	if b.provider == nil {
		return nil, ErrNotConfigured
	}
	country, err := b.country(ctx, sc, country)
	if err != nil {
		return nil, err
	}
	return b.banksOf(ctx, country)
}

// banksOf lists the banks of country (cached).
func (b *Bank) banksOf(ctx context.Context, country string) ([]ASPSP, error) {
	if !countryCode(country) {
		return nil, fmt.Errorf("%w: country", ErrInvalid)
	}
	now := b.clock.Now()
	b.mu.Lock()
	c, ok := b.banks[country]
	b.mu.Unlock()
	if ok && now.Sub(c.at) < bankListTTL {
		return c.list, nil
	}
	list, err := b.provider.ASPSPs(ctx, country)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	b.banks[country] = cachedBanks{at: now, list: list}
	b.mu.Unlock()
	return list, nil
}

func countryCode(s string) bool {
	return len(s) == 2 && s[0] >= 'A' && s[0] <= 'Z' && s[1] >= 'A' && s[1] <= 'Z'
}

// LinkStart is the answer to StartLink.
type LinkStart struct {
	AttemptID uuid.UUID
	URL       string
}

// StartLink starts a consent at a bank and records the attempt (country "" is the household's);
// retryOf (one of the caller's
// earlier attempts) counts the tries for the same bank. credentials are the values the bank asks
// for before the redirect (some banks: the login name); they go to Enable Banking only and are never
// stored or logged.
func (b *Bank) StartLink(ctx context.Context, sc scope.Scope, bankName, country string, retryOf *uuid.UUID,
	credentials map[string]string) (LinkStart, error) {
	if b.provider == nil {
		return LinkStart{}, ErrNotConfigured
	}
	bankName = clean(bankName)
	country, err := b.country(ctx, sc, country)
	if err != nil {
		return LinkStart{}, err
	}
	if bankName == "" || len(bankName) > 200 || !countryCode(country) {
		return LinkStart{}, fmt.Errorf("%w: bank", ErrInvalid)
	}
	consent := b.cfg.Consent
	var aspsp *ASPSP
	banks, banksErr := b.banksOf(ctx, country)
	for i, a := range banks {
		if banksErr == nil && a.Name == bankName {
			aspsp = &banks[i]
			if a.MaxConsent > 0 {
				consent = min(consent, a.MaxConsent)
			}
		}
	}
	if aspsp == nil && hasCredentials(credentials) {
		// Login data goes to Enable Banking only with the bank's auth method (credentials without
		// auth_method are WRONG_REQUEST_PARAMETERS): without the bank list, try again later.
		if banksErr != nil {
			return LinkStart{}, banksErr
		}
		return LinkStart{}, ErrUnknownBank
	}
	creds, err := checkCredentials(aspsp, credentials)
	if err != nil {
		return LinkStart{}, err
	}
	authMethod := ""
	if aspsp != nil && len(creds) > 0 {
		authMethod = aspsp.AuthMethod
	}
	tries := 1
	if retryOf != nil {
		err := b.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			prev, err := getAttempt(ctx, tx, *retryOf)
			if err != nil {
				return err
			}
			if prev.OwnerID != sc.UserID {
				return ErrNotFound
			}
			tries = min(prev.Tries+1, 100)
			return nil
		})
		if err != nil {
			return LinkStart{}, err
		}
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return LinkStart{}, err
	}
	state := base64.RawURLEncoding.EncodeToString(raw[:])
	hash := sha256.Sum256([]byte(state))
	validUntil := b.clock.Now().Add(consent)
	start, err := b.provider.StartAuth(ctx, AuthRequest{ASPSPName: bankName, Country: country, ValidUntil: validUntil,
		State: state, RedirectURL: b.cfg.RedirectURL, AuthMethod: authMethod, Credentials: creds})
	if err != nil {
		return LinkStart{}, authError(err)
	}
	var id uuid.UUID
	err = b.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		id, err = insertAttempt(ctx, tx, sc, newAttempt{bank: bankName, country: country, stateHash: hash[:],
			authorizationID: start.AuthorizationID, validUntil: validUntil, tries: tries, retryOf: retryOf, at: b.clock.Now()})
		return err
	})
	if err != nil {
		return LinkStart{}, err
	}
	return LinkStart{AttemptID: id, URL: start.URL}, nil
}

// maxCredentialLen bounds one credential value (a login name, a customer number).
const maxCredentialLen = 200

// hasCredentials reports whether any login value was given.
func hasCredentials(in map[string]string) bool {
	for _, v := range in {
		if strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

// checkCredentials keeps the values the bank asks for: every required one present, unknown names
// dropped, each matching the bank's template when Go can read it. aspsp is nil when the bank is
// not in the list (StartLink refuses login data then): nothing is sent.
func checkCredentials(aspsp *ASPSP, in map[string]string) (map[string]string, error) {
	out := map[string]string{}
	if aspsp == nil {
		return out, nil
	}
	for _, c := range aspsp.Credentials {
		v := strings.TrimSpace(in[c.Name])
		switch {
		case v == "" && c.Required:
			return nil, fmt.Errorf("%w: credential %s is required", ErrInvalid, c.Name)
		case v == "":
			continue
		case len(v) > maxCredentialLen:
			return nil, fmt.Errorf("%w: credential %s", ErrInvalid, c.Name)
		}
		if c.Template != "" {
			if re, err := regexp.Compile(c.Template); err == nil && !re.MatchString(v) {
				return nil, fmt.Errorf("%w: credential %s has the wrong format", ErrInvalid, c.Name)
			}
		}
		out[c.Name] = v
	}
	return out, nil
}

// attemptTTL: a bank login that takes longer is treated as abandoned.
const attemptTTL = time.Hour

func codeAD(a LinkAttempt) crypto.AD {
	return crypto.AD{Table: "bank_link_attempts", RowID: a.ID.String(), OwnerID: a.OwnerID, Purpose: "auth_code"}
}

func sessionAD(id, owner uuid.UUID) crypto.AD {
	return crypto.AD{Table: "bank_connections", RowID: id.String(), OwnerID: owner, Purpose: "session_id"}
}

// AccountsPage is where the callback sends the person back to.
const AccountsPage = "/money/accounts"

// Callback handles the bank's redirect: the attempt is found by its state in the caller's scope
// (another member's state is unknown to RLS), the code is sealed and the exchange queued. It
// always returns a page to send the browser to.
func (b *Bank) Callback(ctx context.Context, sc scope.Scope, state, code, bankErr string) (string, error) {
	page := func(q url.Values) string { return AccountsPage + "?" + q.Encode() }
	if state == "" {
		return page(url.Values{"link_error": {"invalid_state"}}), nil
	}
	hash := sha256.Sum256([]byte(state))
	var redirect string
	err := b.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		a, err := attemptByState(ctx, tx, hash[:])
		if errors.Is(err, ErrNotFound) {
			redirect = page(url.Values{"link_error": {"invalid_state"}})
			return nil
		}
		if err != nil {
			return err
		}
		redirect = page(url.Values{"link": {a.ID.String()}})
		if a.Status != LinkPending {
			return nil
		}
		fail := func(reason string) error {
			if err := failAttempt(ctx, tx, a.ID, reason); err != nil {
				return err
			}
			return b.svc.publish(ctx, tx, subject{kind: SubjectLinkAttempt, id: a.ID, owner: a.OwnerID, hh: sc.HouseholdID,
				vis: scope.Private}, KindBankLinkFailed, "user", map[string]any{"error": reason})
		}
		switch {
		case bankErr != "" || code == "":
			return fail("bank_denied")
		case b.clock.Now().Sub(a.CreatedAt) > attemptTTL:
			return fail("expired")
		}
		sealed, err := b.sealer.Seal([]byte(code), codeAD(a))
		if err != nil {
			return err
		}
		if err := authorizeAttempt(ctx, tx, a.ID, sealed); err != nil {
			return err
		}
		_, err = b.jobs.InsertTx(ctx, tx, CompleteLinkArgs{ScopedArgs: jobs.Scoped(sc), AttemptID: a.ID}, nil)
		return err
	})
	return redirect, err
}

// errRetry wraps a transient exchange failure the job should retry.
type errRetry struct{ err error }

func (e errRetry) Error() string { return e.err.Error() }
func (e errRetry) Unwrap() error { return e.err }

func transient(err error) bool {
	var pe *ProviderError
	if errors.As(err, &pe) {
		return pe.Transient()
	}
	var rl *jobs.RateLimitError
	if errors.As(err, &rl) {
		return true
	}
	return !errors.Is(err, ErrConsentExpired)
}

// CompleteLink exchanges the sealed code for a session, stores the (sealed) session, creates or
// re-links the accounts and queues their first sync. lastTry turns a transient failure into a
// failed attempt instead of a retry.
func (b *Bank) CompleteLink(ctx context.Context, sc scope.Scope, attemptID uuid.UUID, lastTry bool) error {
	if b.provider == nil {
		return ErrNotConfigured
	}
	var a LinkAttempt
	var sealed string
	err := b.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		a, sealed, err = sealedCode(ctx, tx, attemptID)
		return err
	})
	if err != nil {
		return err
	}
	if a.Status != LinkAuthorized || sealed == "" {
		return nil // done already, or failed meanwhile
	}
	code, err := b.sealer.Open(sealed, codeAD(a))
	if err != nil {
		return b.failLink(ctx, sc, a, "exchange_failed")
	}
	sess, err := b.provider.CreateSession(ctx, string(code))
	if err != nil {
		if notWhitelisted(err) {
			// Restricted mode: the bank's accounts are not linked in the Enable Banking Control Panel.
			b.logger.WarnContext(ctx, "finance: bank session refused, accounts not linked in the control panel",
				"attempt", a.ID, "error", err)
			return b.failLink(ctx, sc, a, "not_linked_in_panel")
		}
		if transient(err) && !lastTry {
			return errRetry{err}
		}
		b.logger.WarnContext(ctx, "finance: bank session exchange failed", "attempt", a.ID, "error", err)
		return b.failLink(ctx, sc, a, "exchange_failed")
	}
	if len(sess.Accounts) == 0 {
		// A session without accounts: in restricted mode the application sees only accounts linked
		// in the Control Panel. The consent is useless then; revoke it (best effort) rather than
		// leave it open at Enable Banking for months.
		b.logger.WarnContext(ctx, "finance: bank session without accounts", "attempt", a.ID)
		if err := b.provider.DeleteSession(ctx, sess.ID); err != nil && !errors.Is(err, ErrConsentExpired) {
			b.logger.WarnContext(ctx, "finance: revoking an empty bank session failed", "attempt", a.ID, "error", err)
		}
		return b.failLink(ctx, sc, a, "not_linked_in_panel")
	}
	if sess.ValidUntil.IsZero() {
		sess.ValidUntil = a.ValidUntil
	}
	var replaced []connectionRow
	err = b.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		connID := uuid.New()
		sealedSession, err := b.sealer.Seal([]byte(sess.ID), sessionAD(connID, sc.UserID))
		if err != nil {
			return err
		}
		if err := insertConnection(ctx, tx, sc, connID, a.BankName, a.Country, sealedSession, sess.ValidUntil,
			b.clock.Now()); err != nil {
			return err
		}
		for _, sa := range sess.Accounts {
			id, ok, err := b.linkSessionAccount(ctx, tx, sc, connID, a.BankName, sa)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			// Right after the SCA is the one moment banks give history beyond 90 days: ask from the
			// household's start date even for an account that was synced before (a re-link).
			if _, err := b.jobs.InsertTx(ctx, tx, SyncAccountArgs{ScopedArgs: jobs.Scoped(sc), AccountID: id, FromStart: true}, nil); err != nil {
				return err
			}
		}
		// A re-login at the same bank: earlier connections whose accounts all moved here are replaced.
		if replaced, err = b.replace(ctx, tx, func() ([]connectionRow, error) {
			return replaceableOnLink(ctx, tx, connID, a.BankName, a.Country)
		}); err != nil {
			return err
		}
		if err := completeAttempt(ctx, tx, a.ID, connID); err != nil {
			return err
		}
		return b.svc.publish(ctx, tx, subject{kind: SubjectConnection, id: connID, owner: sc.UserID, hh: sc.HouseholdID,
			vis: scope.Private}, KindBankLinked, "user", nil)
	})
	if err != nil {
		return err
	}
	b.endSessions(ctx, replaced, sess.ID)
	return nil
}

// replace marks the connections found replaced, in tx.
func (b *Bank) replace(ctx context.Context, tx pgx.Tx, find func() ([]connectionRow, error)) ([]connectionRow, error) {
	conns, err := find()
	if err != nil {
		return nil, err
	}
	for _, c := range conns {
		if err := setConnectionStatus(ctx, tx, c.ID, ConnReplaced); err != nil {
			return nil, err
		}
	}
	return conns, nil
}

// endSessions ends the Enable Banking sessions of replaced connections, best effort and after the
// commit: a failure is only logged (without the session id) and never undoes the replacement.
// keep is a session id that must stay open (the new link's).
func (b *Bank) endSessions(ctx context.Context, conns []connectionRow, keep string) {
	if b.provider == nil {
		return
	}
	for _, c := range conns {
		if c.Status == ConnExpired {
			continue // the bank already ended it
		}
		session, err := b.sealer.Open(c.sealedSession, sessionAD(c.ID, c.OwnerID))
		if err != nil {
			b.logger.WarnContext(ctx, "finance: replaced bank connection, session unreadable", "connection", c.ID)
			continue
		}
		if string(session) == keep {
			continue
		}
		if err := b.provider.DeleteSession(ctx, string(session)); err != nil && !errors.Is(err, ErrConsentExpired) {
			var pe *ProviderError
			if !errors.As(err, &pe) || pe.Status != 404 {
				b.logger.WarnContext(ctx, "finance: ending the session of a replaced bank connection failed",
					"connection", c.ID, "error", err)
			}
		}
	}
}

// linkSessionAccount attaches a bank account to the connection: the caller's existing account
// (same uid or IBAN, e.g. one imported from files) or a new private one. A joint account the
// spouse already shares is skipped, so it does not show twice; ok is false then.
func (b *Bank) linkSessionAccount(ctx context.Context, tx pgx.Tx, sc scope.Scope, connID uuid.UUID, bankName string,
	sa SessionAccount) (uuid.UUID, bool, error) {
	kind := guessKind(bankName, sa.Name, sa.Product, sa.CashAccountType)
	existing, err := ownAccountByKey(ctx, tx, sa.UID, sa.IBAN)
	switch {
	case err == nil:
		return existing.ID, true, linkAccount(ctx, tx, existing.ID, connID, sa.UID, bankName, sa.CashAccountType, kind)
	case !errors.Is(err, ErrNotFound):
		return uuid.Nil, false, err
	}
	if shared, err := sharedBySpouse(ctx, tx, sa.IBAN); err != nil || shared {
		return uuid.Nil, false, err
	}
	name := firstNonEmpty(sa.Name, sa.Product, bankName)
	if sa.IBAN != "" {
		name += " …" + sa.IBAN[len(sa.IBAN)-4:]
	}
	currency := sa.Currency
	if len(currency) != 3 {
		currency = "EUR"
	}
	conn := connID
	id, err := insertAccount(ctx, tx, sc, newAccount{source: AccountEnableBanking, visibility: scope.Private, connectionID: &conn,
		providerUID: sa.UID, iban: sa.IBAN, name: truncate(name, 120), bankName: bankName, currency: currency, kind: kind,
		providerType: sa.CashAccountType})
	if err != nil {
		return uuid.Nil, false, err
	}
	acct, err := getAccount(ctx, tx, id, false)
	if err != nil {
		return uuid.Nil, false, err
	}
	return id, true, b.svc.publish(ctx, tx, accountSubject(acct), KindAccountCreated, "user", nil)
}

func (b *Bank) failLink(ctx context.Context, sc scope.Scope, a LinkAttempt, reason string) error {
	return b.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := failAttempt(ctx, tx, a.ID, reason); err != nil {
			return err
		}
		return b.svc.publish(ctx, tx, subject{kind: SubjectLinkAttempt, id: a.ID, owner: a.OwnerID, hh: sc.HouseholdID,
			vis: scope.Private}, KindBankLinkFailed, "system", map[string]any{"error": reason})
	})
}

// errQuota: the account already had its unattended syncs today.
var errQuota = errors.New("finance: scheduled sync quota of the day used")

// Sync fetches new bookings of one of the caller's linked accounts. psu is set when the person
// triggered it (manual sync, no daily limit at the bank); scheduled counts against the two
// unattended syncs a day.
func (b *Bank) Sync(ctx context.Context, sc scope.Scope, accountID uuid.UUID, psu *PSU, scheduled bool) (ingestResult, error) {
	return b.sync(ctx, sc, accountID, psu, scheduled, false)
}

// Resync fetches the account's bookings again from the household's "load data since" date (it
// moved earlier); bookings already stored count as duplicates. It runs unattended, so it takes
// one of the account's scheduled syncs of the day (the bank allows only a few unattended calls;
// a catch-up also covers what a scheduled sync would fetch) and answers errQuota when none is left.
func (b *Bank) Resync(ctx context.Context, sc scope.Scope, accountID uuid.UUID) (ingestResult, error) {
	return b.sync(ctx, sc, accountID, nil, true, true)
}

// untilNextQuotaDay is how long until the scheduled-sync quota resets (household midnight), plus
// a few minutes.
func (b *Bank) untilNextQuotaDay() time.Duration {
	n := b.clock.Now().In(b.cfg.Location)
	next := time.Date(n.Year(), n.Month(), n.Day()+1, 0, 5, 0, 0, b.cfg.Location)
	return next.Sub(n)
}

// syncFrom is where a sync starts: the "load data since" date for a first sync or a re-sync,
// else a week before what was synced last (banks book late; the dedupe hash keeps the overlap
// out), never before the date.
func syncFrom(acct Account, start time.Time, fromStart bool) time.Time {
	from := start
	if acct.SyncedThrough != nil && !fromStart {
		from = acct.SyncedThrough.AddDate(0, 0, -7)
	}
	if from.Before(start) {
		from = start
	}
	return from
}

// rangeRefused reports whether the bank rejected the requested date range (some banks give no
// history beyond 90 days without a fresh SCA).
func rangeRefused(err error) bool {
	var pe *ProviderError
	return errors.As(err, &pe) && (pe.Status == 400 || pe.Status == 422)
}

func (b *Bank) sync(ctx context.Context, sc scope.Scope, accountID uuid.UUID, psu *PSU, scheduled, fromStart bool) (ingestResult, error) {
	if b.provider == nil {
		return ingestResult{}, ErrNotConfigured
	}
	today := b.today()
	var acct Account
	err := b.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if acct, err = lockOwnedAccount(ctx, tx, sc, accountID); err != nil {
			return err
		}
		if acct.ConnectionID == nil || acct.ProviderUID == "" || acct.ConnectionStatus == ConnRevoked ||
			acct.ConnectionStatus == ConnReplaced {
			return ErrNotLinked
		}
		if acct.ConnectionStatus != ConnActive || (acct.ConsentUntil != nil && !acct.ConsentUntil.After(b.clock.Now())) {
			return ErrConsentExpired
		}
		if scheduled {
			ok, err := takeScheduledSync(ctx, tx, accountID, today, b.cfg.MaxScheduledPerDay)
			if err != nil {
				return err
			}
			if !ok {
				return errQuota
			}
		}
		return nil
	})
	if errors.Is(err, ErrConsentExpired) {
		return ingestResult{}, b.syncFailed(ctx, sc, acct, err)
	}
	if err != nil {
		return ingestResult{}, err
	}
	start, err := b.svc.historyStart(ctx, sc)
	if err != nil {
		return ingestResult{}, err
	}
	from := syncFrom(acct, start, fromStart)
	if from.After(today) {
		from = today
	}
	raws, err := b.provider.Transactions(ctx, acct.ProviderUID, from, today, psu)
	if fallback := today.Add(-b.cfg.InitialHistory); err != nil && rangeRefused(err) && from.Before(fallback) {
		b.logger.WarnContext(ctx, "finance: bank refused the history range, asking for less", "account", acct.ID,
			"from", from.Format(time.DateOnly), "fallback", fallback.Format(time.DateOnly), "error", err)
		from = fallback
		raws, err = b.provider.Transactions(ctx, acct.ProviderUID, from, today, psu)
	}
	if err != nil {
		return ingestResult{}, b.syncFailed(ctx, sc, acct, err)
	}
	balances, err := b.provider.Balances(ctx, acct.ProviderUID, psu)
	if err != nil {
		return ingestResult{}, b.syncFailed(ctx, sc, acct, err)
	}
	var res ingestResult
	err = b.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		cur, err := getAccount(ctx, tx, accountID, true)
		if err != nil {
			return err
		}
		// Banks may return bookings before date_from; the date is enforced here too.
		if res, err = b.svc.ingest(ctx, tx, cur, nil, TxEnableBanking, raws, "ingest", start); err != nil {
			return err
		}
		u := syncUpdate{at: b.clock.Now(), syncedThrough: &today}
		if bal, ok := pickBalance(balances); ok {
			u.balance, u.balanceAt = &bal.Amount, bal.At
			if u.balanceAt == nil {
				u.balanceAt = &today
			}
		}
		if err := storeSync(ctx, tx, accountID, u); err != nil {
			return err
		}
		// Bank feed guard: the new balance against the stored bookings (health.go).
		if err := b.svc.checkSyncedHealth(ctx, tx, sc, accountID); err != nil {
			return err
		}
		return b.svc.publish(ctx, tx, accountSubject(cur), KindAccountUpdated, "ingest", nil)
	})
	return res, err
}

// pickBalance prefers the booked closing balance, then the interim and expected ones.
func pickBalance(bs []Balance) (Balance, bool) {
	for _, t := range []string{"CLBD", "ITBD", "ITAV", "CLAV", "XPCD"} {
		for _, b := range bs {
			if b.Type == t {
				return b, true
			}
		}
	}
	if len(bs) > 0 {
		return bs[0], true
	}
	return Balance{}, false
}

// syncFailed records why a sync failed. A gone consent marks the connection expired; a rate limit
// is only noted (the job snoozes). It returns cause for the caller.
func (b *Bank) syncFailed(ctx context.Context, sc scope.Scope, acct Account, cause error) error {
	reason := "bank_error"
	// The provider error carries status and the bank's message, never tokens or account data.
	b.logger.WarnContext(ctx, "finance: bank sync failed", "account", acct.ID, "error", cause)
	var rl *jobs.RateLimitError
	switch {
	case errors.Is(cause, ErrConsentExpired):
		reason = "consent_expired"
	case errors.As(cause, &rl):
		reason = "rate_limited"
	}
	err := b.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := storeSyncError(ctx, tx, acct.ID, reason); err != nil {
			return err
		}
		if reason == "consent_expired" && acct.ConnectionID != nil {
			if err := setConnectionStatus(ctx, tx, *acct.ConnectionID, ConnExpired); err != nil {
				return err
			}
		}
		if reason == "rate_limited" {
			return nil
		}
		return b.svc.publish(ctx, tx, accountSubject(acct), KindSyncFailed, "system", map[string]any{"reason": reason})
	})
	if err != nil {
		return errors.Join(cause, err)
	}
	return cause
}

// Status is the caller's bank connections and open link attempts.
type Status struct {
	Configured  bool
	Connections []Connection
	Attempts    []LinkAttempt
}

// Status returns what the settings card and accounts page show.
func (b *Bank) Status(ctx context.Context, sc scope.Scope) (Status, error) {
	out := Status{Configured: b.provider != nil}
	err := b.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		conns, err := ownConnections(ctx, tx)
		if err != nil {
			return err
		}
		for _, c := range conns {
			out.Connections = append(out.Connections, c.Connection)
		}
		out.Connections = visibleConnections(out.Connections)
		out.Attempts, err = openAttempts(ctx, tx, b.clock.Now().Add(-7*24*time.Hour))
		return err
	})
	return out, err
}

// visibleConnections drops a connection without accounts (in any status) when a newer active
// connection to the same bank exists (a re-login or renewal the upkeep has not replaced yet): one row
// per bank login.
// conns are newest first.
func visibleConnections(conns []Connection) []Connection {
	out := conns[:0:0]
	newer := map[[2]string]bool{}
	for _, c := range conns {
		key := [2]string{c.BankName, c.Country}
		if len(c.Accounts) == 0 && newer[key] {
			continue
		}
		if c.Status == ConnActive {
			newer[key] = true
		}
		out = append(out, c)
	}
	return out
}

// Revoke ends a connection at the bank and marks it revoked; accounts and transactions stay.
func (b *Bank) Revoke(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return b.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		c, err := getConnection(ctx, tx, id)
		if err != nil {
			return err
		}
		if c.OwnerID != sc.UserID {
			return ErrNotFound
		}
		if c.Status == ConnActive && b.provider != nil {
			session, err := b.sealer.Open(c.sealedSession, sessionAD(c.ID, c.OwnerID))
			if err != nil {
				return err
			}
			if err := b.provider.DeleteSession(ctx, string(session)); err != nil && !errors.Is(err, ErrConsentExpired) {
				var pe *ProviderError
				if !errors.As(err, &pe) || pe.Status != 404 {
					return err
				}
			}
		}
		return setConnectionStatus(ctx, tx, id, ConnRevoked)
	})
}

// orphanAge: an active connection without accounts this old, with a newer one to the same bank,
// is a leftover of a re-login.
const orphanAge = time.Hour

// CheckConsents is the daily upkeep of the caller's connections (it runs on start too): leftovers
// of a re-login (no accounts, a newer active connection to the same bank, older than orphanAge)
// become replaced and their sessions are ended; an ended consent becomes expired; one ending
// within ExpiryWarning publishes bank.consent_expiring once. Replaced connections get no reminder.
func (b *Bank) CheckConsents(ctx context.Context, sc scope.Scope) error {
	now := b.clock.Now()
	var replaced []connectionRow
	err := b.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if replaced, err = b.replace(ctx, tx, func() ([]connectionRow, error) {
			return orphanConnections(ctx, tx, now.Add(-orphanAge))
		}); err != nil {
			return err
		}
		conns, err := ownConnections(ctx, tx)
		if err != nil {
			return err
		}
		for _, c := range conns {
			if c.Status != ConnActive {
				continue
			}
			left := c.ValidUntil.Sub(now)
			switch {
			case left <= 0:
				if err := setConnectionStatus(ctx, tx, c.ID, ConnExpired); err != nil {
					return err
				}
			case left <= b.cfg.ExpiryWarning && c.expiryNotifiedAt == nil:
				days := int(left.Hours() / 24)
				if err := b.svc.publish(ctx, tx, subject{kind: SubjectConnection, id: c.ID, owner: c.OwnerID, hh: sc.HouseholdID,
					vis: scope.Private}, KindConsentExpiring, "system", map[string]any{"days_left": days, "expires_at": c.ValidUntil.UTC().Format(time.RFC3339)}); err != nil {
					return err
				}
				if err := markExpiryNotified(ctx, tx, c.ID, now); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	b.endSessions(ctx, replaced, "")
	return nil
}

// RedirectURL derives the callback URL from PUBLIC_ORIGIN.
func RedirectURL(publicOrigin string) string {
	return strings.TrimRight(publicOrigin, "/") + CallbackPath
}
