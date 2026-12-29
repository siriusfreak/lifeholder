package identity

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Invites on real RLS and the real decision engine (ADR 0008 §8, owner decisions 17 and 22): a household of
// one invites directly, a household with other members only through a plan they decide, and the first login
// of the invited address binds the subject to a new login of the household.

type nopPublisher struct{}

func (nopPublisher) Publish(context.Context, pgx.Tx, events.Event) error { return nil }

type inviteEnv struct {
	d     *dbtest.DB
	svc   *Service
	plans *actions.Proposals
	clock *clock.Fake
}

func inviteSetup(t *testing.T) inviteEnv {
	t.Helper()
	d := dbtest.New(t)
	c := clock.NewFake(time.Now().UTC().Truncate(time.Second))
	catalog, err := events.NewCatalog((&Module{}).EventKinds()...)
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(d, Config{Members: []string{owner}}, c, discard, WithPublisher(events.NewOutbox(catalog, nopInserter{}, c)))
	reg, err := actions.NewRegistry(append(NewModule(svc, discard).Actions(), actions.NewApprovalPolicyAction())...)
	if err != nil {
		t.Fatal(err)
	}
	client, err := river.NewClient(riverpgxv5.New(nil), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	plans := actions.NewProposals(d, reg, client)
	plans.UsePublisher(nopPublisher{})
	svc.UsePlanner(func() Planner { return plans })
	return inviteEnv{d: d, svc: svc, plans: plans, clock: c}
}

// execute runs the execution job of an approved plan in its author's scope, as the actions queue does.
func (e inviteEnv) execute(t *testing.T, author scope.Scope, id uuid.UUID) {
	t.Helper()
	if _, err := jobstest.Run(t, e.d, actions.NewExecutor(e.plans, discard),
		actions.ExecuteArgs{ScopedArgs: jobs.Scoped(author), ProposalID: id}, nil); err != nil {
		t.Fatal(err)
	}
}

func (e inviteEnv) status(t *testing.T, s scope.Scope, id uuid.UUID) actions.Status {
	t.Helper()
	pr, err := e.plans.Get(context.Background(), s, id)
	if err != nil {
		t.Fatal(err)
	}
	return pr.Status
}

func claims(email string) httpx.Claims {
	return httpx.Claims{Subject: "sub-" + uuid.NewString(), Email: email, EmailVerified: true, Name: "New Member"}
}

func (e inviteEnv) members(t *testing.T, s scope.Scope) []Member {
	t.Helper()
	me, err := e.svc.Me(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	return me.Household.Members
}

// One adult: the owner invites directly, the invited address's first login joins the household with a login
// and an adult person, and the invite is accepted.
func TestInviteInAHouseholdOfOneIsDirect(t *testing.T) {
	e := inviteSetup(t)
	ctx := context.Background()
	h := e.d.SeedHouseholdN(t, 1, 0)
	res, err := e.svc.InviteMember(ctx, h.Owner(), InviteInput{Email: " Clara@Example.TEST ", DisplayName: "Clara"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Invite == nil || res.Plan != nil || len(res.Token) < 40 {
		t.Fatalf("result %+v", res)
	}
	if res.Invite.Email != "clara@example.test" || res.Invite.Status(e.clock.Now()) != InviteOpen ||
		!res.Invite.ExpiresAt.Equal(res.Invite.CreatedAt.AddDate(0, 0, DefaultInviteDays)) {
		t.Fatalf("invite %+v", res.Invite)
	}
	var stored []byte
	if err := e.d.InScope(ctx, h.Owner(), func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT token_hash FROM household_invites WHERE id = $1`, res.Invite.ID).Scan(&stored)
	}); err != nil {
		t.Fatal(err)
	}
	if string(stored) != string(InviteTokenHash(res.Token)) {
		t.Fatal("the stored hash is not the token's")
	}

	// An unverified address, or another one, is a stranger.
	unverified := claims("clara@example.test")
	unverified.EmailVerified = false
	if _, err := e.svc.ResolveUser(ctx, unverified); !errors.Is(err, httpx.ErrUnknownUser) {
		t.Fatalf("unverified: %v", err)
	}
	if _, err := e.svc.ResolveUser(ctx, claims("dora@example.test")); !errors.Is(err, httpx.ErrUnknownUser) {
		t.Fatalf("uninvited: %v", err)
	}
	c := claims("CLARA@example.test")
	sc, err := e.svc.ResolveUser(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	if sc.HouseholdID != h.ID || sc.UserID == h.Owner().UserID {
		t.Fatalf("scope %+v", sc)
	}
	again, err := e.svc.ResolveUser(ctx, c)
	if err != nil || again != sc {
		t.Fatalf("second login: %+v %v", again, err)
	}
	ms := e.members(t, h.Owner())
	if len(ms) != 2 || ms[1].ID != sc.UserID || ms[1].Role != RoleMember || ms[1].DisplayName != "New Member" {
		t.Fatalf("members %+v", ms)
	}
	p := peopleOf(t, e.svc, sc)
	if p.Adults() != 2 {
		t.Fatalf("persons %+v", p.Persons)
	}
	if _, ok := p.ByUser(sc.UserID); !ok {
		t.Fatal("the new login has no person")
	}
	invites, _, err := e.svc.ListInvites(ctx, sc)
	if err != nil || len(invites) != 1 || invites[0].Status(e.clock.Now()) != InviteAccepted || invites[0].AcceptedBy != sc.UserID {
		t.Fatalf("invites %+v %v", invites, err)
	}
	// Accepted is closed: a revocation is refused, and the address is a login now.
	if _, err := e.svc.RevokeInvite(ctx, h.Owner(), res.Invite.ID); !errors.Is(err, ErrInviteClosed) {
		t.Fatalf("revoke accepted: %v", err)
	}
	if _, err := e.svc.InviteMember(ctx, h.Owner(), InviteInput{Email: "clara@example.test"}); !isField(err, "email") {
		t.Fatalf("invite a login: %v", err)
	}
}

func isField(err error, field string) bool {
	var ve *ValidationError
	if !errors.As(err, &ve) {
		return false
	}
	for _, f := range ve.Fields {
		if f.Field == field {
			return true
		}
	}
	return false
}

// Two adults (owner decision 22): the owner's invite is a C3 plan on shared records that waits for the other
// adult; one adult of two cannot add a member alone, neither by approving their own plan again nor by writing
// the invite themselves, and the owner role does not bypass it. The other adult's approval writes it.
func TestOneAdultOfTwoCannotAddAMemberAlone(t *testing.T) {
	e := inviteSetup(t)
	ctx := context.Background()
	h := e.d.SeedHouseholdN(t, 2, 0)
	own, other := h.Adults[0], h.Adults[1]

	if _, err := e.svc.InviteMember(ctx, other, InviteInput{Email: "dora@example.test"}); !errors.Is(err, ErrOwnerOnly) {
		t.Fatalf("a member without the owner role invites: %v", err)
	}
	res, err := e.svc.InviteMember(ctx, own, InviteInput{Email: "dora@example.test", DisplayName: "Dora", Days: 3})
	if err != nil {
		t.Fatal(err)
	}
	if res.Invite != nil || res.Plan == nil || res.Token == "" {
		t.Fatalf("result %+v", res)
	}
	pl := res.Plan
	if pl.Risk != actions.RiskC3 || !pl.Shared || pl.ApprovalsNeeded != 1 || pl.Status != actions.StatusProposed ||
		pl.AuthorApprovedAt == nil || len(pl.Approvers) != 1 || pl.Approvers[0] != other.UserID {
		t.Fatalf("plan %+v", pl.Proposal)
	}
	// Nothing is written yet: the address is a stranger, the list shows the plan waiting.
	if _, err := e.svc.ResolveUser(ctx, claims("dora@example.test")); !errors.Is(err, httpx.ErrUnknownUser) {
		t.Fatalf("before the approval: %v", err)
	}
	invites, pending, err := e.svc.ListInvites(ctx, other)
	if err != nil || len(invites) != 0 || len(pending) != 1 || pending[0].PlanID != pl.ID ||
		!strings.Contains(pending[0].Email, "dora@example.test") || pending[0].InvitedBy != own.UserID {
		t.Fatalf("invites %+v pending %+v %v", invites, pending, err)
	}
	// The author cannot give the other adult's approval, nor approve twice.
	if err := e.plans.SecondApprove(ctx, own, pl.ID); err == nil {
		t.Fatal("the author approved their own invite for the other adult")
	}
	if _, err := e.plans.Approve(ctx, own, pl.ID); !errors.Is(err, actions.ErrConflict) {
		t.Fatalf("approve again: %v", err)
	}
	// Writing the invite directly is refused by the database, the owner role notwithstanding.
	err = e.d.InScope(ctx, own, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO household_invites (owner_id, household_id, email, token_hash, expires_at)
			VALUES ($1, $2, 'eve@example.test', $3, now() + interval '1 day')`, own.UserID, own.HouseholdID, InviteTokenHash("x"))
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "needs their approval") {
		t.Fatalf("direct insert: %v", err)
	}
	err = e.d.InScope(ctx, own, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO household_invites (owner_id, household_id, email, token_hash, expires_at, proposal_id)
			VALUES ($1, $2, 'eve@example.test', $3, now() + interval '1 day', $4)`, own.UserID, own.HouseholdID, InviteTokenHash("x"), pl.ID)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "approved plan") {
		t.Fatalf("insert naming the open plan: %v", err)
	}
	// The executor refuses the plan while it is not approved.
	e.execute(t, own, pl.ID)
	if st := e.status(t, own, pl.ID); st != actions.StatusProposed {
		t.Fatalf("status after an early execution %s", st)
	}

	// The other adult approves: the plan is approved, its execution writes the invite.
	if err := e.plans.SecondApprove(ctx, other, pl.ID); err != nil {
		t.Fatal(err)
	}
	if st := e.status(t, own, pl.ID); st != actions.StatusApproved {
		t.Fatalf("status %s", st)
	}
	// The approved plan writes exactly the invite the other adult approved, and once: a row naming it with
	// another address (or a second one) is refused by the database.
	err = e.d.InScope(ctx, own, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO household_invites (owner_id, household_id, email, token_hash, expires_at, proposal_id)
			VALUES ($1, $2, 'eve@example.test', $3, now() + interval '1 day', $4)`, own.UserID, own.HouseholdID, InviteTokenHash("x"), pl.ID)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "approved plan") {
		t.Fatalf("insert of another address naming the approved plan: %v", err)
	}
	e.execute(t, own, pl.ID)
	if st := e.status(t, own, pl.ID); st != actions.StatusExecuted {
		t.Fatalf("status after execution %s", st)
	}
	invites, pending, err = e.svc.ListInvites(ctx, other)
	if err != nil || len(invites) != 1 || len(pending) != 0 {
		t.Fatalf("invites %+v pending %+v %v", invites, pending, err)
	}
	inv := invites[0]
	if inv.Email != "dora@example.test" || inv.DisplayName != "Dora" || inv.ProposalID != pl.ID || inv.InvitedBy != own.UserID ||
		!inv.ExpiresAt.Equal(inv.CreatedAt.AddDate(0, 0, 3)) {
		t.Fatalf("invite %+v", inv)
	}
	// An invite is revoked, never deleted, even by the member whose row it is.
	err = e.d.InScope(ctx, own, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM household_invites WHERE id = $1`, inv.ID)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "never deleted") {
		t.Fatalf("delete the invite: %v", err)
	}
	sc, err := e.svc.ResolveUser(ctx, claims("dora@example.test"))
	if err != nil || sc.HouseholdID != h.ID {
		t.Fatalf("accept: %+v %v", sc, err)
	}
	if ms := e.members(t, own); len(ms) != 3 {
		t.Fatalf("members %+v", ms)
	}
}

// A veto of the other adult stops the invite: nothing is written, the address stays a stranger.
func TestInviteVetoedByTheOtherAdult(t *testing.T) {
	e := inviteSetup(t)
	ctx := context.Background()
	h := e.d.SeedHouseholdN(t, 2, 0)
	res, err := e.svc.InviteMember(ctx, h.Adults[0], InviteInput{Email: "dora@example.test"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.plans.Veto(ctx, h.Adults[1], res.Plan.ID, "not now"); err != nil {
		t.Fatal(err)
	}
	if st := e.status(t, h.Adults[0], res.Plan.ID); st != actions.StatusRejected {
		t.Fatalf("status %s", st)
	}
	e.execute(t, h.Adults[0], res.Plan.ID)
	if invites, pending, err := e.svc.ListInvites(ctx, h.Adults[0]); err != nil || len(invites) != 0 || len(pending) != 0 {
		t.Fatalf("invites %+v pending %+v %v", invites, pending, err)
	}
	if _, err := e.svc.ResolveUser(ctx, claims("dora@example.test")); !errors.Is(err, httpx.ErrUnknownUser) {
		t.Fatalf("after the veto: %v", err)
	}
}

// Three adults under the default policy: any one of the other two approves; a member who joins later is not
// asked about a plan made before.
func TestInviteInAHouseholdOfThree(t *testing.T) {
	e := inviteSetup(t)
	ctx := context.Background()
	h := e.d.SeedHouseholdN(t, 3, 0)
	res, err := e.svc.InviteMember(ctx, h.Adults[0], InviteInput{Email: "dora@example.test"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Plan.ApprovalsNeeded != 1 || len(res.Plan.Approvers) != 2 {
		t.Fatalf("plan %+v", res.Plan.Proposal)
	}
	if err := e.plans.SecondApprove(ctx, h.Adults[2], res.Plan.ID); err != nil {
		t.Fatal(err)
	}
	e.execute(t, h.Adults[0], res.Plan.ID)
	if _, err := e.svc.ResolveUser(ctx, claims("dora@example.test")); err != nil {
		t.Fatal(err)
	}
}

// A revoked or expired invite binds nobody; the address may be invited again then.
func TestInviteRevokedOrExpired(t *testing.T) {
	e := inviteSetup(t)
	ctx := context.Background()
	h := e.d.SeedHouseholdN(t, 1, 0)
	res, err := e.svc.InviteMember(ctx, h.Owner(), InviteInput{Email: "dora@example.test", Days: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.InviteMember(ctx, h.Owner(), InviteInput{Email: "dora@example.test"}); !isField(err, "email") {
		t.Fatalf("a second open invite: %v", err)
	}
	inv, err := e.svc.RevokeInvite(ctx, h.Owner(), res.Invite.ID)
	if err != nil || inv.Status(e.clock.Now()) != InviteRevoked || inv.RevokedBy != h.Owner().UserID {
		t.Fatalf("revoke: %+v %v", inv, err)
	}
	if _, err := e.svc.ResolveUser(ctx, claims("dora@example.test")); !errors.Is(err, httpx.ErrUnknownUser) {
		t.Fatalf("revoked: %v", err)
	}
	if _, err := e.svc.RevokeInvite(ctx, h.Owner(), res.Invite.ID); !errors.Is(err, ErrInviteClosed) {
		t.Fatalf("revoke twice: %v", err)
	}
	// A member only revokes: everything else of an invite stays.
	err = e.d.InScope(ctx, h.Owner(), func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE household_invites SET revoked_at = NULL, revoked_by = NULL WHERE id = $1`, res.Invite.ID)
		return err
	})
	if err == nil {
		t.Fatal("a revocation was undone")
	}

	e.clock.Set(e.clock.Now().Add(time.Minute))
	if _, err = e.svc.InviteMember(ctx, h.Owner(), InviteInput{Email: "dora@example.test", Days: 1}); err != nil {
		t.Fatal(err)
	}
	e.clock.Set(e.clock.Now().Add(25 * time.Hour))
	if _, err := e.svc.ResolveUser(ctx, claims("dora@example.test")); !errors.Is(err, httpx.ErrUnknownUser) {
		t.Fatalf("expired: %v", err)
	}
	invites, _, err := e.svc.ListInvites(ctx, h.Owner())
	if err != nil || len(invites) != 2 || invites[0].Status(e.clock.Now()) != InviteExpired {
		t.Fatalf("invites %+v %v", invites, err)
	}
	if _, err := e.svc.InviteMember(ctx, h.Owner(), InviteInput{Email: "dora@example.test"}); err != nil {
		t.Fatalf("invite again after expiry: %v", err)
	}
}

// Two households in one database: each sees only its own invites, an address with a login in one cannot be
// invited by the other, and an address that open invites of both name joins neither.
func TestInvitesOfTwoHouseholds(t *testing.T) {
	e := inviteSetup(t)
	ctx := context.Background()
	one := e.d.SeedHouseholdN(t, 1, 0)
	two := e.d.SeedHouseholdN(t, 1, 0)
	if _, err := e.svc.InviteMember(ctx, one.Owner(), InviteInput{Email: "both@example.test"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.InviteMember(ctx, two.Owner(), InviteInput{Email: "both@example.test"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.InviteMember(ctx, two.Owner(), InviteInput{Email: "two@example.test"}); err != nil {
		t.Fatal(err)
	}
	a, _, err := e.svc.ListInvites(ctx, one.Owner())
	if err != nil || len(a) != 1 {
		t.Fatalf("household one sees %+v %v", a, err)
	}
	b, _, err := e.svc.ListInvites(ctx, two.Owner())
	if err != nil || len(b) != 2 {
		t.Fatalf("household two sees %+v %v", b, err)
	}
	if _, err := e.svc.RevokeInvite(ctx, one.Owner(), b[0].ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoke another household's invite: %v", err)
	}
	if _, err := e.svc.ResolveUser(ctx, claims("both@example.test")); !errors.Is(err, httpx.ErrUnknownUser) {
		t.Fatalf("an address two households invite: %v", err)
	}
	sc, err := e.svc.ResolveUser(ctx, claims("two@example.test"))
	if err != nil || sc.HouseholdID != two.ID {
		t.Fatalf("accept: %+v %v", sc, err)
	}
	if ms := e.members(t, one.Owner()); len(ms) != 1 {
		t.Fatalf("household one's members %+v", ms)
	}
	// Household two's login is invited by household one as any address is: refusing it would tell household
	// one who signs in elsewhere. The invite never binds: the login signs in to its own household again, also
	// with another subject of the same verified address, and stays its only member.
	two2 := claims("two@example.test")
	if _, err := e.svc.InviteMember(ctx, one.Owner(), InviteInput{Email: "two@example.test"}); err != nil {
		t.Fatalf("invite another household's login: %v", err)
	}
	if _, err := e.svc.InviteMember(ctx, two.Owner(), InviteInput{Email: "two@example.test"}); !isField(err, "email") {
		t.Fatalf("invite a login of the household: %v", err)
	}
	if again, err := e.svc.ResolveUser(ctx, two2); !errors.Is(err, httpx.ErrUnknownUser) {
		t.Fatalf("another subject of a login invited elsewhere: %+v %v", again, err)
	}
	if ms := e.members(t, one.Owner()); len(ms) != 1 {
		t.Fatalf("household one's members after inviting another household's login %+v", ms)
	}
	a, _, err = e.svc.ListInvites(ctx, one.Owner())
	if i := slices.IndexFunc(a, func(inv Invite) bool { return inv.Email == "two@example.test" }); err != nil || len(a) != 2 ||
		i < 0 || a[i].Status(e.clock.Now()) != InviteOpen {
		t.Fatalf("household one's invites %+v %v", a, err)
	}
}

func agentContext(t *testing.T, s scope.Scope) context.Context {
	t.Helper()
	return scope.With(agenttools.WithCaller(context.Background(), agenttools.ChatCaller), s)
}

// Agents do not administer the household.
func TestInviteRefusesAgents(t *testing.T) {
	e := inviteSetup(t)
	h := e.d.SeedHouseholdN(t, 1, 0)
	ctx := agentContext(t, h.Owner())
	if _, err := e.svc.InviteMember(ctx, h.Owner(), InviteInput{Email: "dora@example.test"}); !errors.Is(err, actions.ErrForbidden) {
		t.Fatalf("agent invite: %v", err)
	}
	if _, err := e.svc.AddPerson(ctx, h.Owner(), PersonInput{Kind: port.PersonChild, DisplayName: "Kid"}); !errors.Is(err, actions.ErrForbidden) {
		t.Fatalf("agent person: %v", err)
	}
}

// The invite link's page names the address to sign in with while the invite is open, and nothing once it is
// not; it changes nothing.
func TestInvitePage(t *testing.T) {
	e := inviteSetup(t)
	ctx := context.Background()
	h := e.d.SeedHouseholdN(t, 1, 0)
	res, err := e.svc.InviteMember(ctx, h.Owner(), InviteInput{Email: "dora@example.test"})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	NewModule(e.svc, discard).PublicRoutes(mux)
	get := func(token string) (int, string) {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/invite/"+token, nil))
		return rec.Code, rec.Body.String()
	}
	code, body := get(res.Token)
	if code != http.StatusOK || !strings.Contains(body, "dora@example.test") || !strings.Contains(body, `href="/"`) {
		t.Fatalf("open: %d %s", code, body)
	}
	// The access log reads the request's path after the handler: it records /invite/{token}, not the token.
	req := httptest.NewRequest(http.MethodGet, "/invite/"+res.Token, nil)
	mux.ServeHTTP(httptest.NewRecorder(), req)
	if req.URL.Path != "/invite/{token}" || strings.Contains(req.URL.String(), res.Token) {
		t.Fatalf("logged path %q", req.URL.String())
	}
	for _, tok := range []string{"nope", strings.Repeat("x", MaxInviteToken+1)} {
		if code, body := get(tok); code != http.StatusNotFound || strings.Contains(body, "@") {
			t.Fatalf("%q: %d %s", tok, code, body)
		}
	}
	if _, err := e.svc.RevokeInvite(ctx, h.Owner(), res.Invite.ID); err != nil {
		t.Fatal(err)
	}
	if code, body := get(res.Token); code != http.StatusNotFound || strings.Contains(body, "dora") {
		t.Fatalf("revoked: %d %s", code, body)
	}
}

// The operator's household create (ADR 0008 §8): a second household in the same database, whose owner's first
// sign-in binds the login made for them; the two households see nothing of each other.
func TestCreateHousehold(t *testing.T) {
	e := inviteSetup(t)
	ctx := context.Background()
	first := e.d.SeedHouseholdN(t, 2, 0)
	if _, err := e.svc.CreateHousehold(ctx, NewHousehold{Name: "Second", Country: "nl", OwnerEmail: "Nina@example.test"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CreateHousehold(ctx, NewHousehold{Name: "Again", Country: "NL", OwnerEmail: "nina@example.test"}); !isField(err, "email") {
		t.Fatalf("an address with a login: %v", err)
	}
	if _, err := e.svc.CreateHousehold(ctx, NewHousehold{Name: "Bad", Country: "NL", Region: "DE-BE", OwnerEmail: "x@example.test"}); !isField(err, "region") {
		t.Fatalf("a region of another country: %v", err)
	}
	// Zone and currency are checked as the settings form checks them.
	if _, err := e.svc.CreateHousehold(ctx, NewHousehold{Name: "Bad", Country: "NL", Currency: "ABC", OwnerEmail: "x@example.test"}); !isField(err, "currency") {
		t.Fatalf("a currency that is no ISO 4217 code: %v", err)
	}
	if _, err := e.svc.CreateHousehold(ctx, NewHousehold{Name: "Bad", Country: "NL", Timezone: "Local", OwnerEmail: "x@example.test"}); !isField(err, "timezone") {
		t.Fatalf("the process's zone: %v", err)
	}
	e.clock.Set(e.clock.Now().Add(time.Minute))
	re, err := e.svc.ReinviteOwner(ctx, "nina@example.test", 2)
	if err != nil {
		t.Fatal(err)
	}
	sc, err := e.svc.ResolveUser(ctx, claims("nina@example.test"))
	if err != nil || sc != re.Owner {
		t.Fatalf("owner sign-in: %+v %v (want %+v)", sc, err, re.Owner)
	}
	if _, err := e.svc.ReinviteOwner(ctx, "nina@example.test", 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("reinvite a bound owner: %v", err)
	}
	me, err := e.svc.Me(ctx, sc)
	if err != nil {
		t.Fatal(err)
	}
	if me.Role != RoleOwner || me.Household.Name != "Second" || me.Household.Settings.Country != "NL" ||
		me.Household.Settings.Region != "NL" || len(me.Household.Members) != 1 || len(me.Household.Persons) != 1 {
		t.Fatalf("me %+v", me)
	}
	// Its country and zone are stored (NOT NULL since the contract release, T10): no zone given is the
	// installation's.
	if st := storedOf(t, e.d, sc.HouseholdID); str(st.country) != "NL" || str(st.timezone) != FallbackDefaults().Timezone {
		t.Fatalf("stored settings %s %s", str(st.country), str(st.timezone))
	}
	invites, _, err := e.svc.ListInvites(ctx, sc)
	if err != nil || len(invites) != 2 || invites[0].Status(e.clock.Now()) != InviteAccepted || invites[1].Status(e.clock.Now()) != InviteRevoked {
		t.Fatalf("invites %+v %v", invites, err)
	}
	// A household of one: the new owner invites directly.
	if res, err := e.svc.InviteMember(ctx, sc, InviteInput{Email: "nils@example.test"}); err != nil || res.Invite == nil {
		t.Fatalf("invite: %+v %v", res, err)
	}
	if ms := e.members(t, first.Owner()); len(ms) != 2 {
		t.Fatalf("the first household's members %+v", ms)
	}
	if inv, _, err := e.svc.ListInvites(ctx, first.Owner()); err != nil || len(inv) != 0 {
		t.Fatalf("the first household sees %+v %v", inv, err)
	}
}
