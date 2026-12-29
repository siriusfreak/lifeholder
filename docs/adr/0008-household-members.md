# ADR 0008: Households of 1..N members

- Status: Proposed
- Date: 2026-12-24
- Related: ADR 0006 (tax units), 0011 (rollback)

## Context

The data model is already mostly N-capable: RLS is by household, the scope switcher, preferences, the member list, the
emergency binder's `partners[]`, comment assignees and the merge of other members' agent policies
(`internal/platform/actions/policy.go:328-363`) all work with any number of members. Two-member assumptions sit in a
dozen named places:

| Behaviour | Anchor |
|---|---|
| Settle-up returns nothing unless there are exactly two members | `internal/settle/compute.go:384,546`; web `modules/settle` |
| Tasks assign to "the partner", the oldest other member | `internal/tasks/service.go:420-427`; `tasks.proto:124,131,139` (`ROTATION_ALTERNATE`, `ASSIGNEE_PARTNER`, `ASSIGN_TO_PARTNER`) |
| A shared high-risk (C3) plan needs exactly one other member's approval; any one other member vetoes | `internal/platform/actions/risk.go:179-182`; `shared.go`; `queue.go`; `actions.proto:129,249` (`WHOSE_SPOUSE`, `spouse_approved`) |
| **In a one-member household such a plan can never complete:** `NeedsSecond` is set for every shared C3 plan regardless of member count, and only a non-author may give the second approval, so the plan waits until it expires | `risk.go:179-182`; `proposals.go:401,499-511`; `shared.go` |
| Tax: two members are a married couple; every non-first member is the spouse | `internal/tax/compute.go:293`; `store.go:175-185`; 20 lines in 11 files listed in ADR 0006 §4 |
| The emergency dead-man switch releases a member's binder by making the items household-visible, so with three adults every other member (an adult child, a flatmate) sees it; the release to-do goes to "the spouse" | `internal/emergency/doc.go:10-17`, `service.go:122,141`, `texts.go:18-31` |
| Every non-caller is labelled "partner" in the payroll agent's answers and in export wiring | `internal/payroll/agent.go:104-108`; `cmd/lifeholder/wire_export.go:296-301` |
| Comment questions and @mentions go to "the spouse" | `web/src/components/comments/CommentsSection.tsx`, `queries.ts:51-54`; server side is N-capable (`internal/comments/service.go:502-511`) |
| Hiding a booking hides it from all other members (a hidden booking is private: `CHECK (hidden_by IS NULL OR visibility = 'private')`) | `internal/finance/hide.go`; `migrations/20270203180000_finance_hidden_bookings.sql:43-46` |
| Export labels every other member "partner" | `internal/export/store.go:167-189`, `archive.go:115-149,325-330` |
| Prompts say "two-person household" | `internal/agent/prompt.go:70,93`; `internal/tax/texts_prompts.go:7-9` |
| Document extraction's person enum is owner/spouse/joint | `internal/documents/extract.go:98-100` |
| Default home-office share is 50 % | `internal/taxworkroom/port/port.go:70-72` |
| Web: "the other member" is `find(!isMe)` or index 1; two avatar tones | `web/src/app/me.ts:54-59`; `web/src/ui/kit/Avatar.tsx:3` (+ about 20 sites) |
| Tests seed exactly members A and B | `internal/platform/dbtest/dbtest.go:484-509` |
| API names: the AppError reasons `shared_by_spouse` and `spouse_entries` (AppError values are frozen; the latter is returned for `ErrCashSpouseEntries`), `GetBriefResponse.spouse_shared_changes` (home), the agent tool output field `hidden_from_spouse` | `common/v1/errors.proto:457-462`; `internal/finance/port/cash.go:194-195`; `home/v1/home.proto:201`; `internal/finance/tools.go:120,208` |
| Members come from configuration into the first household; email and OIDC subject are unique installation-wide | `internal/identity/service.go:184-218`; `…households_users.sql:15,25` |

The web and MCP clients use Connect **JSON** (`web/src/api/transport.ts:75`) and `buf breaking` checks `WIRE_JSON`. A
renamed proto field changes its JSON name; protojson does not accept the old one.

## Decision

### 1. Logins and persons

- `users` stays the login table; `role owner|member` stays the permission axis (who edits household settings,
  invites).
- `household_persons` lists everybody the household's records talk about: adults with a login, adults without one (a
  supported parent), children. Children have no login in R2: a teen login would need an "adults only" visibility level
  in every RLS policy.
- `household_relationships` records dated facts (married, registered partner, cohabiting, parent of). Tax systems
  derive units from them (ADR 0006).

```sql
CREATE TABLE household_persons (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),          -- who created the row
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'household' CHECK (visibility IN ('private', 'household')),
    user_id      uuid UNIQUE REFERENCES users (id),            -- NULL: no login
    kind         text NOT NULL CHECK (kind IN ('adult', 'child')),
    display_name text NOT NULL CHECK (length(display_name) BETWEEN 1 AND 100),
    birth_date   date,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now()
);
SELECT lh_enable_rls('household_persons');   -- + the co-owned UPDATE policy pattern (tax_core.sql:107-119)

CREATE TABLE household_relationships (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'household' CHECK (visibility = 'household'),
    person_a     uuid NOT NULL REFERENCES household_persons (id),
    person_b     uuid NOT NULL REFERENCES household_persons (id),
    kind         text NOT NULL CHECK (kind IN ('married', 'registered_partner', 'cohabiting', 'parent_of')),
    valid_from   date,
    valid_to     date,
    facts        jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(facts) = 'object'), -- notarial contract, joint home, …
    source       text NOT NULL DEFAULT 'user' CHECK (source IN ('user', 'migrated')),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    CHECK (person_a <> person_b)
);
SELECT lh_enable_rls('household_relationships');
```

**Backfill in Go at startup, idempotent:** one adult person per user without one. A household with exactly two users
and at least one tax year gets a `married` relationship with `source = 'migrated'`, because the German tax code already
treats it so (`compute.go:293`); the UI asks once to confirm. Other households are never assumed married. Users
created later by a previous release (after a rollback) get their person at the next start.

As built (H4, 2026-12-26; `migrations/20270204110000_identity_household_persons.sql`, `internal/identity/persons.go`):

- **Schema** as above, plus `confirmed_at`/`confirmed_by` on relationships (both or neither), `birth_date` from 1900 on,
  `CHECK (user_id IS NULL OR kind = 'adult')` (every login is an adult in R2), `valid_to ≥ valid_from`, and two
  triggers: a person's login is a user of the row's household, both persons of a relationship are persons of its
  household (both read in the writer's scope, so another household's ids are unknown). Both tables have the co-owned
  UPDATE policy; `lh_guard_owner` keeps owner, household and visibility. The system role reads
  `household_persons.user_id` besides the fan-out columns, to find the logins without a person.
- **The fill** (`FillPersons`) runs at every start after the seed and the settings fill; a failure is logged and the
  start goes on. It writes a household's persons in the scope of its owner-role member (`owner_id` = who created the
  row), one transaction per household under an advisory lock. The two-users-and-a-tax-year rule is checked only when
  a household gets its **first** persons, so a member who joins a household that has persons is never assumed to be a
  spouse; a relationship is corrected (its kind changed), never deleted, by this release. The log line is
  `identity: household persons filled` with `persons` and `relationship` (`married` or `none`).
- **Order and names.** Persons are in member order (`users.created_at`, then `id`, §4), then the persons without a
  login by creation; the migrated marriage's `person_a` is the first of the two. A login's person shows the member's
  display name; its stored name is that name, else the address before the @, else "Member n".
- **The confirmation** is `UpdateHousehold.confirm_relationships` (field 9, `RelationshipConfirmation`: id, optional
  `kind` among `married`, `registered_partner`, `cohabiting`, optional `valid_from`), open to every member, a no-op
  when nothing changes; it sets `confirmed_at`/`confirmed_by` and publishes `identity.household_updated
  {persons: changed}`. Settings → Household lists the persons and asks once while a relationship
  `needs_confirmation`. Until the tax units (T8) the German tax code does not read the relationship, which the card
  says.
- **API and port.** `Household.persons` (12) lists `Person` messages with the relationships each person is the first
  party of (`Person.relationships`, so every relationship appears once); the REST twin carries the same. Other modules
  read `identity/port.Persons` (`People`: persons, relationships, `Adults`, `Children`, `ByUser`, `Partner`,
  `Pending`), which `identity.Service` implements; publishing it in the component graph is the composition root's
  (a root request of H4 to F4, wave 2).

**Review notes (final review of wave 2).** Nothing reads these as a decision yet, so none of them is a hole today; each
binds the WP that first does:

- **Who changes a relationship.** Any member confirms or corrects the migrated relationship alone, and corrects a
  confirmed one again at any time. While the tax code does not read it that changes nothing. Once German units read it
  (T8), a correction changes the other partner's assessment too, so T8 decides before it reads relationships whether
  a correction of a confirmed relationship is a plan the other persons of it approve (the reasoning of owner decision
  17 and of §8's invites: a decision that binds other members is theirs too), and H5's relationship editing follows
  the same rule.
- **A person's login.** The co-owned UPDATE policy lets any member change every column of a household person that
  `lh_guard_owner` does not guard, `user_id` and `kind` included; today only the fill writes persons. H5, which adds
  person editing, keeps `user_id` identity's (the fill and an invite's acceptance bind it, nothing unbinds it) in Go
  and with a trigger, and refuses a private person with a login, so a member can neither bind nor unbind another
  member's login nor hide a member's person from the others. (Done by H5, below.)
- **Readers outside the port.** `identity/port.Persons` has no consumer yet: the agent's household sentence counts
  persons in its own query (`internal/agent/store.go`, the caller's scope), as the agent, export, payroll and documents
  read `users` today. The agent moves to the port when F7 publishes identity's port in the SDK. The fill's
  two-users-and-a-tax-year rule reads `tax_years` as the system role (existence only), which holds while the tax tables
  stay in the core ledger (M3 is deferred, owner decision 6).

As built (H5, 2026-12-26; `internal/identity/invites_people.go`, migration `20270204140000`):

- **Persons without a login** are any member's: `AddPerson`, `UpdatePerson` (name, kind, birth date) and
  `RemovePerson` (only by the member who added the person, only while it is in no relationship). A login's person
  takes only its birth date: its name is the member's profile, its kind adult. `user_id` is bound when the person
  is written (the fill, an invite's acceptance) and never changed by a member, and a person with a login is never
  private and never deleted by a member (the fill writes every login's person in the owner-role member's scope, so
  RLS alone would let that member delete the others'): in Go, and by the trigger `household_persons_login_guard`.
- **Relationships** (owner decision 21): `SaveRelationship` enters one or corrects one. When a person of it is
  another member's login, the change is a C3 plan on shared records (`identity.relationship`) that the caller
  approves with the call; the caller must be the relationship's other person, so a change never binds two other
  members. Its execution also requires that very member's approval among the plan's reactions: in a household of
  more than two adults the quorum alone (any other adult) would not guarantee it, so a plan another adult
  approved fails at execution and is proposed again. A change that binds nobody else (a member and a child, two
  persons without a login) is written at once. The migrated relationship waiting for its one-time confirmation
  stays any member's to confirm or correct alone; `UpdateHousehold.confirm_relationships` refuses to correct a
  confirmed relationship that binds another member (field violation naming the confirmation).
  *Review note (final review of wave 3):* "any member" was any member of the household, so in a household of more
  than two a third member could confirm or correct the couple's migrated relationship for them through
  `confirm_relationships`, which `SaveRelationship` already refused. Both paths now leave a relationship that binds
  other members to its persons: only one of them confirms or corrects it (in a household of two, either member, as
  before). The Settings card still asks every member while it waits.

As built (T8, 2026-12-27; owner decision 23; `internal/identity/persons_birthdate.go`, migration `20270204160100`):
a login's **birth date** is that person's. `UpdatePerson` of another member's birth date (set or cleared) is a C3
plan on shared records (`identity.birth_date`) that the caller approves with the call (`UpdatePersonResponse.plan_id`,
field 2); its execution also requires that member's own approval among the plan's reactions, as a relationship
plan does. The same date again is a no-op. The trigger `household_persons_birth_date_guard` refuses any other change
of a login's birth date by a member. A person without a login keeps its birth date any member's.

### 2. Approval quorum

```sql
-- +goose Up (expand), migrations/20270204040000_platform_actions_approval_quorum.sql
ALTER TABLE households ADD COLUMN approval_policy jsonb NOT NULL
    DEFAULT '{"shared_c3": "any_other_adult", "veto": "any"}' CHECK (jsonb_typeof(approval_policy) = 'object');
ALTER TABLE proposed_actions
    ADD COLUMN approvals_needed smallint NOT NULL DEFAULT 0 CHECK (approvals_needed BETWEEN 0 AND 20),
    ADD COLUMN approvers uuid[] NOT NULL DEFAULT '{}',   -- the eligible members, snapshot at plan time
    ADD COLUMN vetoes_needed smallint NOT NULL DEFAULT 0 CHECK (vetoes_needed BETWEEN 0 AND 20); -- 0: no veto
ALTER TABLE action_shared
    ADD COLUMN approvals_needed smallint NOT NULL DEFAULT 0 CHECK (approvals_needed BETWEEN 0 AND 20),
    ADD COLUMN approvers uuid[] NOT NULL DEFAULT '{}',
    ADD COLUMN vetoes_needed smallint NOT NULL DEFAULT 0 CHECK (vetoes_needed BETWEEN 0 AND 20);
-- action_shared is a per-member copy kept in sync by a trigger (20270203030000_platform_actions_decisions.sql:148-163);
-- it is replaced so the new columns follow every UPDATE of proposed_actions:
CREATE OR REPLACE FUNCTION lh_action_shared_sync() RETURNS trigger ... -- today's body + the three columns
-- A member changes approval_policy only while an approved actions.approval_policy plan of theirs applies
-- (lh.approval_policy_plan names it); the system role is not limited:
CREATE TRIGGER households_approval_policy_guard BEFORE UPDATE OF approval_policy ON households ...
```

- When a plan is made, a plan the quorum governs (C3 on shared records, `Assessment.Quorum`; `assess` no longer sets
  `NeedsSecond` itself) takes its quorum (`Proposals.applyQuorum`): the eligible approvers are the household's adults
  other than the author (every login is an adult in R2), **snapshot** into `approvers`, so a member who joins later
  does not change an open plan and cannot approve or veto it. `approvals_needed` = the policy's count **clamped to the
  number of eligible approvers**: `any_other_adult` → `min(1, n)` (today's behaviour with two adults), `all_adults` →
  `n`, `majority` → more than half of `n`, `none` → 0. **A one-member household gets 0, which removes the dead end.**
  The veto rule is snapshot the same way into `vetoes_needed`: `any` → `min(1, n)`, `majority` → more than half of
  `n`, `none` → 0 (nobody vetoes; an objection still reaches the author). So a policy changed later, weaker or
  stricter, never changes an open plan. A stored rule this release does not know is read as the strictest
  (`all_adults`, `any`); at most 20 other adults (`MaxApprovers`), beyond that a plan the quorum governs is refused.
- A plan completes when the author approved and the distinct approvals among `approvers` (rows of `action_reactions`,
  already unique per proposal, member and kind) reach `approvals_needed`; whoever comes last (the author's approval or
  an approver's) finishes it. A veto after one's own approval withdraws it; an approval after one's own veto is
  refused. The plan is rejected (`rejected_by_other`) once the vetoes reach `vetoes_needed`, or leave fewer
  approvers than `approvals_needed` (under `all_adults`, one veto). The decisions on one plan take a transaction lock
  of their own before any row lock (`lockDecision`), so two approvals at once cannot both miss each other.
- **Compatibility:** the new code also writes `needs_second = (approvals_needed > 0)`, an ordinary column, so the
  previous release keeps working on new plans. Rows written by the previous release after a rollback
  (`needs_second = true`, `approvals_needed = 0`, `vetoes_needed = 0`, `approvers = '{}'`) are read as one approval
  needed from the other adults now, any one of whom vetoes (in a one-member household: none, so the author's approval
  completes them). The Go insert into `action_shared` writes the new columns; the previous release omits them and gets
  the defaults, which the read rule covers. `needs_second` is dropped in a contract release. *As built (T10):*
  `20270204230500_platform_actions_needs_second_contract.sql` gives the plans of the old shape (every status) the
  quorum they were read with (the household's other users oldest first, one approval, one veto; none in a one-member
  household) in `proposed_actions` and `action_shared`, with the guards and the touch triggers off for those
  statements, replaces `lh_guard_action_quorum`, `lh_guard_action_shared` and `lh_action_shared_sync` without the column
  and the old shape, and drops `needs_second`. Go reads `NeedsSecond` as `approvals_needed > 0`; the legacy read rule is
  gone.
- Proto: `Decision` gains `approvals_needed` (37), `approvals_given` (38), `repeated string approved_by` (39);
  `spouse_approved` (14) stays filled (`approvals_given ≥ 1`) for one release. The decision card shows "n of m
  approved" when more than one approval is needed or the household has more than two members, today's words
  otherwise.
- **Changing the policy is itself guarded.** The quorum protects the *other* members, so the member it binds must
  not be able to switch it off alone. RLS lets any member update their household row
  (`…households_users.sql:36-37`), so the rule sits in Go, with the trigger above as its backstop:
  `ActionsService.SetApprovalPolicy` makes a plan of kind `actions.approval_policy` (origin `user`, a row per changed
  rule on the household's record, which every member sees: C3 on shared records) and approves it as its author. It
  needs the approvals the *current* policy requires (`SecondApproveDecision`), and a veto under the current policy
  stops it (`VetoDecision`). When the current policy asks nobody (a one-member household, or `none`) it applies at
  once, in the same transaction. A weaker policy applies only to plans made after it was approved. The owner role
  does not bypass this rule. One change waits at a time; agents cannot call it; the plan is neither edited nor
  reverted (the earlier policy is proposed again instead). The action's `Execute` applies only SetApprovalPolicy's
  plan with its quorum met, so a rule's step or a proposal made any other way is cancelled at execution.
  `GetApprovalPolicy` reads the policy and the change waiting for approval. The composition root registers the action
  (`actions.NewApprovalPolicyAction()`) with the modules' actions.
- **The quorum in the database** (owner decision 24, WP Q1, migration
  `20270204180000_platform_actions_quorum_guard.sql`). Go decides; triggers on `proposed_actions` and `action_shared`
  refuse what skips Go's rule, so the application role cannot mark a shared plan approved without its quorum by any
  statement. Of the two designs the roadmap named, the guard **mirrors the rule in SQL** over the rows Go already
  writes: the quorum columns and `action_reactions` are already the record of who approved, and a signed record would
  need a key the application role does not hold (it holds every key it has), so it would prove nothing more. The guard
  (`lh_guard_action_quorum`, `BEFORE INSERT OR UPDATE`):
  1. *The snapshot is the household's.* When a plan starts to be C3 on shared records (inserted so, or raised to C3
     later), `approvers` must be exactly the household's other users, `approvals_needed` and `vetoes_needed` what the
     stored policy gives for them, `needs_second = approvals_needed > 0` (`lh_action_quorum_of` mirrors
     `parsePolicy`, `Quorum.of` and `VetoRule.of`, a test compares them over every policy shape). A row in the shape of
     the release before the quorum (`needs_second` alone) passes only when the policy asks at most one approval, the
     strength Go reads it with.
  2. *The snapshot is fixed.* Once a plan carries a quorum (C3 on shared records, `approvals_needed > 0` or
     `needs_second`), its `approvers`, `approvals_needed` and `vetoes_needed` never change and `needs_second` never
     goes back to false. Nor does what it does: a member's statement changes none of its `owner_id`, `household_id`,
     `action_kind`, `params`, `diff`, `preview` and `preview_digest` (Go never does, an edit supersedes the plan), so
     approvals cannot be carried over to another change; a statement without a member scope (a migration's data
     rewrite) is not limited.
  3. *The approvals count.* Such a plan becomes `approved` or `executed` only with `author_approved_at` and as many
     distinct `approval` reactions of its approvers, each without that member's `veto`, as `approvals_needed`, and
     while the approvers' vetoes are fewer than `vetoes_needed` (a plan of the old shape: one of the other users now,
     one veto stops it). A quorum of 0 (a one-member household, `none`) asks nothing.
  4. *Kinds other guards trust* (`actions.approval_policy`, read by `households_approval_policy_guard`;
     `identity.invite`, read by the `household_invites` guard; `identity.relationship`; `identity.birth_date`, read
     by `household_persons_birth_date_guard`) are approved only as C3 on shared records, so rule 2 also fixes their
     params once made (`lh_action_kind_needs_quorum`; a later kind of that sort replaces the function in its own
     migration; `identity.birth_date` was added by wave 4's final review, before r2.1 shipped).
  5. `action_shared` takes `status`, `risk_class`, `needs_second`, `author_approved_at` and the quorum columns from its
     plan on every INSERT and UPDATE (`lh_guard_action_shared`), so the other members' copy never shows a decision
     the plan does not have; a member's UPDATE keeps what they approve (`action_kind`, `origin`, `surface`,
     `only_shared`, `diff`) and never lowers `mail_taint`.
  Go maps the guard's refusal (SQLSTATE 42501, message `proposed_actions: …`) to `ErrForbidden`. **Not covered:** the
  class and the shared flag are the Go classifier's verdict (SQL cannot tell what a diff means), and the application
  role chooses its scope (`app.user_id`): a role that impersonates the other member forges their approval too. The
  guard closes code paths that skip the rule (a bug, a module or plugin writing `proposed_actions`, one injected
  statement), not a role that is wholly compromised. Expand only: functions and triggers, no column, no rewrite; the
  previous release computes the same quorum, so every row it writes passes.

### 3. Hide a booking from some members (on demand)

Today's semantics — hidden from every other member, derived rows go private in the same transaction — are correct
for N members if read as "hidden from all the others", and stay as the default. Hiding from a **subset** uses a
RESTRICTIVE policy, which Postgres ANDs with the permissive policies of `lh_enable_rls`
(`migrations/20261120000000_platform_helpers.sql:61-91`), so it can only take rows away:

```sql
-- +goose Up (expand)
ALTER TABLE transactions ADD COLUMN hidden_from uuid[] NOT NULL DEFAULT '{}';
-- today's CHECK forbids a hidden booking that is household-visible; allow it exactly when it has an audience:
ALTER TABLE transactions DROP CONSTRAINT transactions_hidden_private,
    ADD CONSTRAINT transactions_hidden_private CHECK (
        hidden_by IS NULL OR visibility = 'private'
        OR (visibility = 'household' AND cardinality(hidden_from) > 0));
ALTER TABLE transactions ADD CONSTRAINT transactions_hidden_from_reason
    CHECK (cardinality(hidden_from) = 0 OR hidden_by IS NOT NULL);
-- lh_enable_hiding(tbl) creates:
CREATE POLICY transactions_hidden_from ON transactions AS RESTRICTIVE FOR SELECT
    USING (owner_id = (SELECT lh_user_id()) OR NOT ((SELECT lh_user_id()) = ANY (hidden_from)));
```

- "Hide from everyone" keeps writing `private`; a subset keeps `visibility = 'household'` and sets `hidden_from`.
  Two-member households never see a change.
- Derived rows (splits, pairs, links, search chunks, tax items) stay **private** to the owner: they hide from more
  people than needed, never fewer. A derived table may later opt in by calling `lh_enable_hiding` and receiving the
  audience.
- The per-day undisclosed sums that other members' reconciliation uses (`finance_undisclosed_days`,
  `20270203180000_finance_hidden_bookings.sql:15-20,96-134`) are kept per hidden-from member; their trigger is
  replaced in the same migration.
- The policy is in the database, so a previous release rolled back onto it still cannot show the booking to the
  hidden members.

As built (H6, 2026-12-26; `migrations/20270204150000_finance_hidden_from.sql`,
`migrations/20270204150100_platform_history_hidden.sql`, `internal/finance/hide.go`):

- **Schema** as above. `lh_enable_hiding(tbl)` adds `hidden_from` (if missing), a CHECK
  `<tbl>_hidden_from_members` (no NULL in the list, never the owner) and the policy `<tbl>_hidden_from`. The CHECK
  `transactions_hidden_from_reason` is stricter than sketched: a list only on a hidden, *household-visible* booking
  (`cardinality(hidden_from) = 0 OR (hidden_by IS NOT NULL AND visibility = 'household')`). A trigger clears the list
  when a booking is shown again (`hidden_by` NULL) or goes private, so the previous release's «show again» passes the
  CHECK; a trigger on `accounts` makes an unshared account's bookings hidden from some members private, since the
  previous release moves only bookings that are not hidden. They stay private once the account is shared again
  (hidden from everyone, as a hidden booking of a re-shared account is today). The co-owner guard keeps the list
  owner-only.
- **Whom.** The list holds other members of the household (validated against `users` in the owner's scope;
  `ErrHideMembers`, an invalid argument, otherwise), sorted and without duplicates. An empty list or one naming every
  other member is hiding from everyone, the private booking: a household of two never gets a list, and a member who
  joins later does not see the booking either. A list therefore always leaves someone; hiding again with other members
  changes it (`SetTransactionHiddenRequest.hidden_from`, `SetTransactionHiddenFrom`).
- **Derived rows, everywhere.** Finance reads every hidden booking as private: `scanTransaction` reports `private` for
  a hidden booking also to a member who still reads its row, without the mark (`hidden_by`, `hidden_from` and the rule
  only reach the owner); the SQL readers that decide what is shared test `visibility = 'household' AND hidden_by IS
  NULL` (household lists and totals, the ports' `Shared`, pairing, stories, names, receipt links, debit alerts, splits,
  cash withdrawals, the rule and review queues, citations), so events, search chunks, history, splits, pairs, links and
  the other modules' rows of such a booking are private to whoever derives them. `port.Outflow.Hidden` stays the
  caller's own hidden booking. A member who still sees it reads it as the owner's private booking: no category, split
  or unlock of theirs (Go refuses as for any private booking of another member). The insert checks of
  `finance_tx_unlocks`, `finance_tx_splits` and `finance_tx_split_parts`, which accepted only the booking's own
  visibility, also accept `private` for a hidden booking. History (`lh_history_update`, `lh_history_marker`) writes a
  hidden booking's rows private and makes its earlier household history private when it is hidden from some members,
  as unsharing does. Comment threads already follow the record under the reader's RLS (`lh_comment_subject_vis`): a
  thread on such a booking is invisible to the members it is hidden from.
- **Undisclosed sums** carry `member_id`: NULL is the cell every other member reads (the private bookings, as
  before), a member's id a cell of the bookings hidden from that member only. A RESTRICTIVE policy
  (`finance_undisclosed_days_member`) shows a member's cell to that member and to the owner, so the readers, the
  previous release's included (`owner_id <> me`), add exactly what is hidden from the caller; the unique key is
  `(account_id, day, currency, member_id) NULLS NOT DISTINCT`.
- **Rules** carry `hidden_from` (`'{}'`: everyone else). A booking that matches at import is stored with the rule's
  members, re-checked against the household then (a member no longer in it is left out; nobody left is everyone).
  Making the same rule again takes the new members, and the bookings the rule hid take them too.
- **Web.** In a household of more than two the booking drawer lists the other members as checkboxes, all ticked
  (everyone); a household of two sees the section it saw before. The marks name the members (`скрыто от Бориса и
  Веры`). The rules card lists no rule's members yet (`HideRulesCard.tsx`, not H6's file).
- **Rollback.** The previous release on the migrated database cannot show a booking hidden from some members to them
  (every read goes through the policy); its hiding leaves such a booking alone, its «show again» and its unsharing
  work (the triggers above). Going down refuses while such a booking exists. Checked by
  `TestHiddenFromSomeRollbackToPreviousRelease` and `TestHiddenFromSomeRollbackStep` (the operator's step,
  `internal/finance/testdata/rollback_hidden_from_some.sql`).
  What the previous release *writes* about such a booking is not covered: it reads the row as a shared booking (it
  knows no `hidden_from`), so a category event, search chunk, split or link it derives from it, in the owner's scope or
  a remaining member's, is household-visible and reaches the members the booking is hidden from. Before an image older
  than H6 starts on a database with such bookings, the operator makes them private (hidden from everyone: never fewer)
  with the statement under «Rolling back past H6» in the rehearsal report, which `TestHiddenFromSomeRollbackStep` runs.
  A household of two has none, so there the statement changes nothing.

### 4. Tasks by member id

The table already stores `assignee_id` (`migrations/20261201030000_tasks_recurring.sql:19-26`); only the API maps it to
"me" or "partner". The API gains `assignee_member_id`, `assign_to_member_id` and `rotation_member_ids`; rotation
becomes round-robin over `tasks.rotation_members uuid[]` (NULL = all adults in member order); `partnerOf` becomes
`nextAssignee`. `ASSIGN_TO_PARTNER` and `ROTATION_ALTERNATE` stay as aliases valid only when exactly one other adult
exists; otherwise the call fails with reason `tasks.ambiguous_member`. The stored value `rotation = 'alternate'`
(`20261201030000_tasks_recurring.sql:20`) is read as round-robin, which is the same order for two members. The
CHECK does not change.

As built (H3, 2026-12-25):

- **Member order** is the order members joined (`users.created_at`, then `id`), the order `partnerOf` and «who did
  what» already used. `nextAssignee` is the member after the current assignee in the turn order, the first one after
  the last, and the first one when the assignee does not take turns; in a household of one it is the assignee itself.
  A swap passes the occurrence to `nextAssignee` (for two members the other one; "nobody to swap with" when that is
  the assignee). A turn order keeps only ids that are members when the turn passes, and goes round every adult when
  none of them is left, for a completion and a swap alike, so neither fails on it.
- **`ROTATION_ALTERNATE` and `ROTATION_ROUND_ROBIN` are one number**, so the server cannot tell them apart: rotation 2
  is always the round robin, which for two members is the old alternation. The "exactly one other adult" rule therefore
  applies to "the other member" alone: `ASSIGN_TO_PARTNER`/`ASSIGN_TO_MEMBER` and `ASSIGNEE_PARTNER`/`ASSIGNEE_OTHER`
  without `assign_to_member_id`. With a member id they name that member (any member of the household, the caller too).
- **The Go name `tasks.AssignPartner`** (deprecated) keeps its meaning from before H3, the first other member in
  member order, and is never ambiguous; it is a value of its own, no longer the API's "partner". Its one caller, the
  demo seed in `cmd/lifeholder` (root, F2), keeps seeding a household of three, so `main` (and the 3-member demo
  dumps the next rehearsals seed with it) stays green between H3's merge and F2's. No API can send it (REST refuses
  the value); F2 switched the seed to `AssignMember` with the member id (wave 1), so only the deprecated name is
  left; it goes with the next contract step.
- **The ambiguity error.** The RPC answers a field violation of `assignee` with the rule id `tasks.ambiguous_member`
  (`invalid_argument`), which the tasks form reads; REST answers `bad_request` with the reason in its detail. It
  stays a field violation after F3 (final review of wave 1): a field rule names the field the person has to fix, and
  `APP_ERROR_EXTENSION` is the way for packs' and plugins' reasons (`internal/platform/apperr/extension.go`), not
  for a core module's. Moving it would change the answer's code and detail, an API change with a release note of
  its own.
- **`rotation_members`** is written only with a round robin; turning the rotation off, making the task private, or
  `clear_rotation_members` sets it to NULL, and a rotation switched on without a list goes round every adult. The
  previous release switches rotations off without knowing the column, so a list is read only while `rotation =
  'alternate'`. Its CHECK is a shape (1-20 ids, no NULL); membership is checked in Go, as an array has no foreign key.
- **Short names.** The module reads the aliases' new short names (`round_robin`, `member`, `other`) next to the old
  ones, so the declaration order in `tasks.proto` can flip without touching it; the flip itself waits, because the
  alias test in `internal/home` (owned elsewhere) still pins the old order. REST (`api/tasks.yaml`) keeps its two-member
  shape and carries no member ids until it goes.
- **Wording.** Template notes and the tasks page no longer say "the spouse" / "the other one of you": the page names
  members (member chips, pickers by name, «who did what» by member id).

### 5. Settle-up

First a gate: settle is enabled only for households with exactly two adults, and the API answers with an explicit
error instead of silently returning nothing (`compute.go:384,546`); the web hides it. The gate (H1) is one decorator
over the module's use cases, `internal/settle/gate.go`: every operation of both APIs and `settle_balance` answers
`settle_needs_two_adults` (params: `adults`), the page shows a notice instead of its figures, and the runs stay
ungated (no balance, so no to-do). Leaving the module out of the navigation for such a household goes with
`Me.enabled_modules` (K2, F6). Later, on demand, an N-way
version: per-member shares (equal, fixed summing to 100, or income-proportional), balances per member and at most
N−1 transfers by greedy matching; the old single balance stays filled when N = 2.

**As built (H7, 2026-12-27; owner decision 5 moved it into R2).** Every member's net balance (`Member.net`) and the
plan (`GetSettleResponse.transfers`: payer, payee, amount, `due` when the payer owes at least the threshold in total)
for every household size; the largest debt goes to the largest credit, ties by member order, so the plan is the same
on every read. A bank or manual transfer between any two members is a settlement; the payer of a due transfer gets
the to-do. The fixed split of three or more is every member's share (`settle_settings.fixed_shares`, expand-only
migration `20270204170000`); a household of two keeps `fixed_user_id`/`fixed_pct`, its balance and proposal, computed
as before (rehearsed with settle rows: unchanged). The equal and income splits needed nothing new. The gate moved: the
RPC API serves two or more adults and answers a household of one with `settle_needs_two_adults`; REST and
`settle_balance` keep the two-member shape and the exactly-two gate (the tool's N-way answer changes its description,
which the tools golden pins: a later change). A joint-account deposit is proposed only for two members.

### 6. Wording and defaults

Export lists members by display name and writes a members manifest (the export wiring and the payroll agent's
answers use member names instead of "partner"); the agent's household sentence is built from data
("a household of {adults} adults and {children} children in {country}"); document extraction moves to a new schema
version with `person: self | other_member | joint | unknown` plus a name hint matched against members (old extractions
read `spouse` as `other_member`); the default home-office share is 100 / adults living in the home; the web uses a
palette by member index and member pickers.

As built (H4, 2026-12-26):

- **Export** (`internal/export/{store.go,archive.go}`): the owner column is `me` for the archive's member and the
  member's display name for another member's rows, unique in the archive ("Anna (2)", "member 3" for a nameless one);
  `manifest.json` lists `members` (`id`, `name`, `owner`, `me`) in member order, `partner` stays filled in a household
  of two; `export.MemberLabel` gives a source the same label for a person column (the tax items, in the root's export
  wiring). The README's owner line and privacy wording name other members. The export golden is
  `internal/export/testdata/members.golden.json` (one to four members).
- **Payroll agent:** a total's `person` is `me` or the other member's display name.
- **The agent's household sentence** counts the adult and child persons (a login without a person yet counts as an
  adult) and names the household's country: "a household of two adults in Germany", «семьи из двух взрослых в
  Германии»; the rest of the prompt is unchanged (`internal/agent/testdata/instruction.golden.txt`).
- **`document_extraction.v2`:** `person` is `self | other_member | joint | unknown`. The name hint is not a schema
  property: a new property would have to be required (structured output), which the fixed answers of the fake models
  compiled into every binary would fail. Instead, when the model says one person, the member whose display name the
  transcription or title prints (exactly one, every word of the name) decides `self` or `other_member` and is stored
  as `tax_relevance.person_member_id`. `documents.NormalizeTaxPerson` reads v1's `owner` and `spouse` as `self` and
  `other_member`. The redaction layer's unmasked classes move to the task's new name.
- **Home office:** `taxworkroom/port.SharedPctFor(adults)` (100 / adults, whole percent) and `NewSetupFor`; `NewSetup`
  keeps the two-adult 50 % until the tax core's callers read the household's persons (T8).
- **Web:** a member's avatar tone is their place in the member list (a-e, then again), `memberTone(me, id)`;
  comment questions go to the one other member by name or to a chosen one of several, with a mention button each and
  reviews to any member; a shared document shows the other members' initials.

### 6a. Emergency release

Today the dead-man switch releases by turning the member's marked items household-visible
(`internal/emergency/doc.go:10-17`), so the audience is "everyone else in the household". That is right for a couple
and wrong for a flatmate. The rules:

- **Recipients.** The switch names its recipients: by default every other adult, and the release to-do goes to each
  of them.
- **Confirmation in larger households.** In a household with more than two adults, arming the switch asks the member
  to confirm the recipient list.
- **Subsets.** A list smaller than "all other adults" can be armed only once subset visibility exists: H6's
  RESTRICTIVE pattern, with `hidden_from` set to the non-recipients. Until then the form refuses a subset and says
  why.
- **Wording.** The binder and the to-do texts name the recipients instead of "the spouse".

As built (H5, 2026-12-26; `internal/emergency/service.go`): the recipients are the other members, the release's
audience (household visibility) and its to-dos. `SaveSwitch` refuses a list that leaves another adult out
(`ErrSubsetRecipients`, with the reason), arming without the member's confirmation in a household of more than
two adults (`ErrConfirmRecipients`) and arming by a member alone in the household (`ErrNoRecipients`).
`SaveEmergencySettingsRequest` has no recipient list yet: the RPC's `SaveSettings` arms for every other adult,
and the page asks for the confirmation first, each recipient ticked, refusing a subset with the reason. The
to-do texts name the recipients; the printed binder's texts are K7's (`binder_texts.go`).

### 7. API renames with aliases

| Today | New | Mechanism |
|---|---|---|
| `WHOSE_SPOUSE = 2` (`actions.proto:129`) | `WHOSE_OTHERS = 2` | `option allow_alias = true`; both parse; the old name stays declared first for one release, then the order flips (see below) |
| `spouse_approved = 14` (`actions.proto:249`) | `approvals_needed`, `approvals_given`, `approved_by` | new fields; the old one filled for one release, then reserved |
| `ASSIGNEE_PARTNER`, `ASSIGN_TO_PARTNER`, `ROTATION_ALTERNATE` (`tasks.proto:124,131,139`) | `ASSIGNEE_OTHER`, `ASSIGN_TO_MEMBER`, `ROTATION_ROUND_ROBIN` + member-id fields | aliases + new fields |
| `PERSON_PARTNER` (`budget.proto:59`) | `PERSON_OTHER` + `member_id` | alias + new field |
| `TAX_PERSON_ROLE_SPOUSE` (`tax.proto:132`) | `TAX_PERSON_ROLE_PARTNER` | alias; unit roles (ADR 0006) replace it later |
| `GetBriefResponse.spouse_shared_changes = 7` (`home.proto:201`) | `others_shared_changes = 8` | new field number; both filled one release, then 7 reserved |
| `APP_ERROR_SHARED_BY_SPOUSE = 97`, `APP_ERROR_SPOUSE_ENTRIES = 98` (`errors.proto:457-462`) | `…_SHARED_BY_OTHER_MEMBER = 123`, `…_OTHER_MEMBERS_ENTRIES = 122` | AppError values are never renamed: add the new values, the web maps both, then return them (see below) |
| tool output field `hidden_from_spouse` (`internal/finance/tools.go:120,208`) | `hidden_from_others` (later `hidden_from`, member ids) | both keys emitted for one release; MCP golden updated in the same change |
| legacy REST `shared_by_spouse` (`internal/finance/http.go:164-165`) | unchanged | goes with the REST API |

A proto field is never renamed in place: a rename is a new field with a new number.

**Order of a rename (H1, 2026-12-25).** Every rename takes two releases, so that a client of the previous release (an
open tab, an MCP client, the REST bridge) never meets a name it does not know:

1. *Expand* (H1): the new name exists and parses everywhere; answers keep the old one. An alias is declared **after**
   the old name: protojson, protobuf-es and `protoconv.Short` all write the first declared name of a number, and the
   REST bridge and the modules' RPC adapters read requests by short name (`AssignTo(protoconv.Short(...))` in tasks,
   `protoconv.Short(req.GetPaydayPerson())` in budget, the contract tests' `RESTShape`), so declaring the new name
   first would change what those modules receive. New AppError values are in the catalogue and the web translates both
   reasons; the server still returns the old ones. New fields (`others_shared_changes`, `hidden_from_others`) are
   filled next to the old ones.
2. *Switch* (the next release, by the owner of each consumer): the module reads the new short name (with the member-id
   fields where the table names them: H3 for tasks; budget's `member_id` with whoever next owns `internal/budget`),
   then the declaration order flips so answers write the new name; `internal/cash/rpc.go` returns
   `OTHER_MEMBERS_ENTRIES` and the finance RPC `SHARED_BY_OTHER_MEMBER` (REST keeps the old reasons until it goes).
3. *Contract* (a later release): old fields are reserved; old enum names stay as aliases, since removing one is a
   breaking JSON change.

### 8. Provisioning

Configuration seeding (`HOUSEHOLD_MEMBERS`) keeps working. Invites (`household_invites` with a token hash and expiry,
created by an owner-role member) bind the OIDC subject on first login as seeding does (`service.go:221-268`). An admin
command creates further households.

**An invite changes who decides (review note, wave 1).** Every plan made after a member joins asks that member
(§2), so an adult who can add a login alone can outvote the others: under `any_other_adult` an account of their own
gives the one approval a C3 plan needs, the approval policy change included. Owner decision 17 (the owner role does
not bypass a policy change) therefore covers invites too: creating an invite in a household with other adults is a
C3 plan on shared records under the approval policy, as `SetApprovalPolicy` is (approved by its author, decided by
the other members' approvals and vetoes, at once in a household of one); the owner role alone does not add an adult.
Seeding through `HOUSEHOLD_MEMBERS` stays the operator's. H5 builds it so and tests that one adult of two cannot
add a member alone. `users.email` stays unique, so one person belongs to one household; a membership
table for people in several households is deferred.

As built (H5, 2026-12-26; `internal/identity/invites*.go`, migration `20270204140000_identity_household_invites.sql`):

- **The invite** names an address (lower case), an optional name, the role `member` and a lifetime of 1-30 days
  (7 by default); `token_hash` is the SHA-256 of a 32-byte link token shown once to the inviter. Only the owner
  role invites (`InviteMember`); an address that is a login of the household already, or has an open invite of
  the household, is refused; agents cannot call it. Any member revokes an open invite (`RevokeInvite`);
  `ListInvites` shows the invites and the plans that wait.
  *Review note (final review of wave 3):* H5 first refused an address that signs in to *any* household of the
  installation, read as the system role: an owner could ask whether an address has a login in another household,
  which RLS otherwise never tells (users are read within a household). The invite now checks only the household's
  own logins; another household's login is invited as any address is and never binds (its sign-ins resolve by
  subject, and an acceptance never moves a login). Only `lifeholder household create`, the operator's, still
  refuses an address of the installation.
- **Under the quorum.** In a household with other members the invite is a C3 plan on shared records
  (`identity.invite`, its diff rows on the household's record), approved by its author with the call; the
  approved plan's execution writes the invite in the author's scope. The insert guard of `household_invites`
  holds the rule in the database: a member writes an invite only with the owner role, and only while an approved
  `identity.invite` plan of theirs names it (`proposal_id`) and holds exactly that invite (its id, address, name,
  role and token hash, so a plan writes the one invite the others approved, once) or while they are the
  household's only login. A member changes nothing of an invite but its revocation, and deletes none. The
  decision engine reaches identity through
  `Service.UsePlanner`, which the composition root connects; without it an invite with other members answers
  `unavailable` instead of being written alone.
- **The acceptance** is the first sign-in (`ResolveUser` → `AcceptInvite`, as the system role): a verified address
  that HOUSEHOLD_MEMBERS does not list and that one household's open invite names gets a login of that household
  (the role of the invite, the household's language), or binds the unbound owner login `household create` made;
  the invite is accepted, the login's adult person is written in its own scope. Open invites of two households
  for one address, or an address that signs in elsewhere, accept nothing. The previous release binds
  HOUSEHOLD_MEMBERS only: after a rollback an open invite waits.
- **The link** `<origin>/invite/<token>` is a public page that names the address to sign in with while the invite
  is open (404 otherwise); it reads the invite by the token's hash and changes nothing.
- **Further households:** `lifeholder household create --country <cc> --owner <email>` writes a household with an
  owner login and the owner's invite (the same binding); it refuses a country that would stop the next start (one
  country per installation unless `LIFEHOLDER_MULTI_COUNTRY=1`) and fills region, zone and currency from the
  country's compiled pack. `lifeholder household reinvite --owner <email>` renews the invite of an owner who never
  signed in.
- **Not built yet:** binding an invite to an existing person without a login.
- **The first-run setup** (H5b, 2026-12-27; `internal/identity/setup*.go`, `web/src/app/Setup*.tsx`, migration
  `20270204190000_identity_household_setup.sql`): the pack of a fresh installation is chosen by the owner of its
  first household, once, as ADR 0004 §4 describes ("As built in H5b").

**Leaving a household is not designed in R2** (an owner decision, PLAN §12). Separation or a flatmate moving out needs
these steps:

- export the leaving member's own data (the export module can do that today);
- deactivate the login (there is no `users` column for it yet);
- decide what happens to household-visible rows the member owns. `lh_enable_rls` lets only the owner update a row,
  so the remaining members cannot edit those rows without an ownership transfer.

R2 adds no shortcut: nothing deletes or reassigns rows automatically.

### 9. Tests

`dbtest.SeedHouseholdN(t, adults, children)` next to the two-member seed; suites with one and three members for
approvals, tasks, settle, hiding, tax units and export. The existing two-member tests stay as the N = 2 case.

## Consequences

- One-member households work fully; three-adult households work everywhere except settle (gated) and subset hiding
  of derived rows (fails closed).
- The approval rules are one household setting instead of code; today's two-member behaviour is the default.
- API clients see new names next to old ones for one release.
- Persons without logins make children and dependants first-class for tax and allowances without touching RLS.

## Alternatives considered

- **Replacing `transactions_select` with an audience-aware policy.** More invasive and easy to get wrong; a
  RESTRICTIVE policy leaves `lh_enable_rls` untouched.
- **A third visibility value `restricted`.** Every Go reader that tests `visibility = 'household'` would need review.
- **An audience column on every RLS table now.** 214 tables use `lh_enable_rls`; private derived rows are safe.
- **`needs_second` as a generated column.** The previous release inserts it and the sync trigger writes it; a generated
  column would reject both.
- **Per-plan reviewer lists.** Pushes a decision onto every plan; one policy suffices.
- **Teen logins in R2.** Needs an adults-only visibility level across every policy; no R2 or R3 feature requires it.
