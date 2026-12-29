# ADR 0006: The tax system seam, tax units and facts

- Status: Proposed
- Date: 2026-12-24
- Related: ADR 0004 (packs), 0005 (region), 0007 (payroll), 0008 (households), 0011 (rollback)

## Context

The tax module (`internal/tax`, about 50k lines, plus satellites) has a reusable **engine** and mostly German
**content**.

Reusable today:

- per-year parameters with `Source{Label, URL, Verified}` (`internal/tax/params.go:21-33`);
- a rule engine `Rule{ID, Check}` → drafts → findings, suggested items and evidence (`rules.go:25-226`) with
  counterfactual savings (`rules.go:131-145`);
- the findings lifecycle and re-evaluation (`service.go:713-935`), private-derived findings (`build.go:30-63`);
- a data-driven filing sheet (`sheet.go:16-66`), CSV/HTML export, the registers (purchases, insurances, trips,
  notices, donations), the plan/apply agent tools and the filed-year guard.

German or pinned:

- 77 rules (about 8 country-neutral in principle), 13 parameter families, the §32a tariff, splitting, solidarity
  surcharge, church tax, the Kennzahl sheet.
- The vocabulary is pinned in five layers that must change together: Go constants (`model.go:83-180`), DB CHECKs
  (`migrations/20261120070000_tax_core.sql:36-38,54-55,63,81,86`, rebuilt by regex blocks in later files), the REST
  schema (`api/tax.yaml`), proto enums and validation (`proto/lifeholder/tax/v1/tax.proto:135,218,243-249,317-340`)
  and web constants (`web/src/modules/tax/constants.ts:5-94`).
- Rule ids are global and pinned in the database: `rule_id ~ '^R[0-9]{3}$'`, `origin ~ '^(manual|rule:R[0-9]{3})$'`
  (`tax_core.sql:63,81`). Code compares them (`service.go:941,986`), queries by them
  (`markPrivateDeadlineAnnounced`, `store.go:536-548`), and plans store them in `proposed_actions.cites`.
- The result is `Result{Joint, Separate}` (`compute.go:261-305`); `Variant` in the API carries German fields in
  numbers 1-12 (`zve`, `est`, `credit_35a`, `soli`, `kist`, …).
- The household is the tax unit: every non-first member is the spouse (`store.go:175-185`), two members mean a married
  couple (`compute.go:293`). A tax year is unique per owner and year and one household-visible year per household
  (`tax_core.sql:23-26`); the year is created with `INSERT … ON CONFLICT DO NOTHING` (`store.go:61-62`).
- Facts are a fixed struct of sources (`sources.go:322-348`) with a closed proto enum `SourceStatusName`
  (`tax.proto:218`); capital income is shaped like the German KAP form (`sources.go:190-232`).
- Rules reach into 55 internal fields of `RuleContext` (`rules.go:96-129`).

The Netherlands needs per-person tax over three boxes, credits with phase-outs, a searched allocation of shared items
between fiscal partners, 1 January balances, provisional parameters that become final a year later, and a
provisional assessment (voorlopige aanslag) paid in instalments that can also be refunds.

## Decision

### 1. A tax system per jurisdiction that evaluates its own rules

```go
package taxsys // internal/platform/taxsys in R2; aliased as sdk/taxsys when published

type System interface {
	Jurisdiction() string                     // "DE", "NL" = tax_years.jurisdiction; rule namespace "de", "nl"
	Years() []YearParams                      // today SupportedYears (params.go:192-199)
	Catalogue(year int, loc i18n.Locale) Catalogue
	UnitPolicy() UnitPolicy                    // unit kinds, member roles, who may form a unit (§4)
	FactNeeds(year int, u Unit) []FactRequest  // what the engine gathers (§5)
	Evaluate(ctx context.Context, s Snapshot) (Evaluation, error)          // compute + rules + worksheet, pure
	Estimate(ctx context.Context, s Snapshot, sc Scenario) (Result, error) // what-ifs, tools, prepayment checks
	Deadlines(year int, u Unit, settings json.RawMessage, d region.DeadlineRules) []Deadline
	Prepayments(year int, notices []Notice, d region.DeadlineRules) []Instalment // signed: > 0 due, < 0 refunded
	Texts() TextCatalogue                     // keys local to the pack ("R010.variant")
	Validate(f Field, value string) error     // categories, forms, person attributes, year settings
}

type NoticeParser interface{ ParseNotice(text string) (Notice, error) } // optional, by type assertion

type YearParams struct {
	Year    int
	Version string     // "de-2026-11-19", "nl-2026.1": recorded on the year and its findings
	State   ParamState // proposal | provisional | final
	List    []NamedParam // {Key, Value, Unit, Source{Label, URL, Verified, Checked}, State}
}

type Snapshot struct {
	Year    Year             // id, year, status, settings, params version of the last evaluation
	Unit    Unit             // kind + members (persons with pack attributes, roles, validity)
	Items   []Item           // category, form_ref, amount, qualifying part, person, status, evidence
	Notices []Notice
	Facts   FactSet          // typed accessors by kind, each with its SourceState
	Viewer  uuid.UUID
	Shared  bool             // private inputs make findings private (build.go:30-63)
}

type Evaluation struct {
	Result    Result
	Drafts    []Draft     // RuleID local ("R010"); the engine stores "de:R010"
	Worksheet Worksheet   // sections of lines {Ref, LabelKey, Value, Person, Sources, Prefilled}
	Wanted    []Wanted    // deadlines to announce (replaces the hard-coded checks, service.go:935-949)
}

type Wanted struct {
	Kind    string   // a deadline kind of Deadlines
	Private bool     // only private data calls for it: announced to the viewer once, remembered on
	Rule    string   //   the viewer's private findings of Rule (DE: R021, R030/R130)
	Figures []Figure // {Key, Value int64} added to the announcement's payload (DE: room_eur, effect_eur)
}

type Result interface {
	Variants() []Variant
	Chosen(settings json.RawMessage) Variant
}

type Variant struct {
	Key          string          // "de:joint", "de:separate", "nl:optimal", "nl:declared", "nl:even"
	Total        decimal.Decimal // tax due by the unit
	Withheld     decimal.Decimal // wage tax, withholding, prepayments credited
	Refund       decimal.Decimal // > 0 refund
	MarginalRate decimal.Decimal
	PerPerson    []PersonOutcome
	Lines        []Line          // {Key: "de:est" | "nl:box3.tax", LabelKey, Amount, Person, Ref}
	Allocation   []Share         // NL: {Item: "nl:box3", Person, Share}; empty for DE
	Choice       json.RawMessage // what "adopt this variant" writes into tax_years.settings
	Explanation  string          // text key
}
```

**Why the pack evaluates its rules.** Each pack keeps its own private rule context, so the German rules never need an
exported API over the 55 internals, and NL rules work on the NL model. The engine keeps everything around the
evaluation:

| Engine (core, country-neutral) | Tax system (pack) |
|---|---|
| tax units, tax years (status, freshness, filed snapshots), persons rows, items, findings lifecycle, private-derived findings | tariff, credits, input and result types, compute, allocation search |
| fact gathering with per-source state (`sources.go:322-488`) | which facts are needed and how they become input |
| suggestion sync and pruning, evaluation orchestration, re-evaluation after confirmed items (`service.go:713-935`) | rules (`de:R010` …), their texts, variants, wanted deadlines |
| registers: purchases, insurances, trips, donations, notices with payment matching; a register serves only jurisdictions whose catalogue declares it (§6) | which registers it uses; category, form, insurance-type and purchase-line vocabularies; classification prompts and rules (today `tax_purchase_class.v1` in `internal/tax/texts_prompts.go`, `tax_insurance_doc.v1` in `internal/tax/insurance_doc.go`); deductibility; form-number mapping |
| worksheet rendering, progress, CSV/HTML export | worksheet population |
| deadline announcement windows and per-year dedupe (`announced_deadlines`, `cmd/lifeholder/adapters_deadlines.go:179-290`) | the deadline list |
| parameter mechanics: source, state, version recording, "to verify" display | parameter values per year |
| plan/apply tools, decision queue, filed guard | tool descriptions and enums from the catalogue |

### 2. Phase A for Germany: wrap, do not rewrite

`deSystem` lives in package `tax` and delegates to today's code: `Evaluate` = `NewRuleContext` + `Rules()` +
`lateRules` + `BuildSheet` (`rules.go:124-226`, `sheet.go:141-226`); variants `de:joint` and `de:separate` from
`Result{Joint, Separate}`; `Choice` = `{"assessment": "joint"}`, which the German settings codec writes to the
existing `assessment` column; `Deadlines` = `Deadlines` + `MoreDeadlines` with the region rules (ADR 0005); `Wanted`
= the logic lifted out of `announceDeadlines`; `Prepayments` = the prepayments of the latest notice. The funnel
`Service.params(year)` (`service.go:129-135`) becomes `s.system(y)`. **No rule, text, parameter or sheet line changes
in phase A**; a German tax golden (evaluation drafts, sheet, estimate, deadlines and announced kinds for years 2025
and 2026 over the demo seed and the test fixtures) pins it.

Schema (expand):

```sql
-- +goose Up
ALTER TABLE tax_years
    ADD COLUMN jurisdiction   text  NOT NULL DEFAULT 'DE' CHECK (jurisdiction ~ '^[A-Z]{2}$'),
    ADD COLUMN settings       jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(settings) = 'object'),
    ADD COLUMN params_version text  CHECK (length(params_version) <= 40),
    ADD COLUMN params_state   text  CHECK (params_state IN ('proposal', 'provisional', 'final'));
```

`DEFAULT 'DE'` is a compatibility default: the previous release inserts tax years without a jurisdiction
(`store.go:61-62`). The new code always sets it from the household's country. The contract release drops the default.
`assessment` and `with_advisor` stay as German columns, read and written by the German settings codec.

**Phase A as built (T1).** The parts of §1 that need data the engine does not gather generically yet arrive with
their work packages, so nothing is a stub:

- `System` has `Jurisdiction`, `Years`, `Evaluate`, `Estimate`, `Deadlines(year, settings)` and `Prepayments`.
  `Validate` and the region rules parameter of `Deadlines` come with T2, `Catalogue` and `Texts` with T4, `FactNeeds`
  and the `FactSet` with T6, `UnitPolicy` and the unit (in `Snapshot` and `Deadlines`) with T8.
- `Snapshot{Year, Viewer, Shared, Today, Native}`: `Native` carries the system's own snapshot (`tax.Snapshot`) until
  facts and units describe it; a system rejects a value of another type. `Year` carries the settings object the
  codec reads, the jurisdiction and the parameter version and state of the last evaluation.
- `Deadline{Kind, Due, Source, Listed, Window}`: `Listed` deadlines are the year's list (the overview); the others are
  only announced when wanted (DE: the §39a date, the prepayment dates, the Basisrente payment date, each with its
  window). The voluntary-return horizon of earlier years (`pendingDeadlines`) is still applied by the engine.
- `Scenario{Base, Changes}`: `Changes` are the system's own scenario arguments as JSON (DE: `estimate_tax`'s).
- `Draft` and `ItemDraft` are generic structs; the engine stores them through a lossless mapping to its own types.
  `Variant.Lines` are `de:zve`, `de:est`, `de:credit_35a`, `de:soli`, `de:kist` and `de:capital_tax`; a person's
  are `de:est`, `de:soli`, `de:kist`, `de:capital_tax`, `de:capital_withheld` and, when assessed separately,
  `de:zve`. Their label keys come with the catalogue (T4).
- `Prepayments` is `PrepaymentPlan` restricted to the year: each quarter at the amount of the newest notice made known
  by its day, an increase made known later as an Erhöhungsbetrag a month after the Bekanntgabe.
- Settings: `taxsys.MergeSettings` applies a `Choice`; the German codec keeps `assessment` and `with_advisor` in
  their columns and every other key in `settings`. `UpdateYear` writes through it.
- A new year names its jurisdiction: the German system's while it is the only one; the household's country selects
  the system once a second one is registered (ADR 0004 §4). Every evaluation records `params_version`
  (`de-2026-11-19`) and `params_state` (`final`).
- A stored year of a jurisdiction the binary has no system for (a newer release's year after a rollback) is not
  listed, computed or evaluated (its evaluation job ends without a retry), and `UpdateYear` refuses it. The
  registers, items, persons and event handlers that write into a year by number do not check it yet: no such year
  can be stored until a second system exists, and the work package that registers one adds the check there.

**As built (T2).** `System` gains `Validate(f Field, value string)` (§6) and the region's `DeadlineRules` as the last
parameter of `Deadlines(year, settings, rules)` and of `Prepayments(year, notices, rules)`: the prepayment days and the
Erhöhungsbetrag a month after the Bekanntgabe are rolled off the household's holidays too. The engine resolves the
rules once per snapshot (`Snapshot.DeadlineRules`, `Service.DeadlineRules`, ADR 0005 §3 R-3); nil is the installation
default.

### 3. Rule ids: namespaced, in three releases

Stored form `<namespace>:<local id>` (`de:R010`, `nl:ALLOC01`; `core:` for country-neutral rules the engine may own
later). Text keys stay local inside the pack.

1. **Expand.** CHECKs accept both forms. The store reads both and normalises; on write it looks up an existing row by
   either form and keeps the stored form; new rows are still written bare. `markPrivateDeadlineAnnounced` and the
   announcement checks query both forms. Readers of ids outside the tax tables (`proposed_actions.cites`, event
   payloads, entity history) go through `taxsys.NormalizeRuleID`. No behaviour change.

   ```sql
   ALTER TABLE tax_findings DROP CONSTRAINT tax_findings_rule_id_check,
       ADD CONSTRAINT tax_findings_rule_id_check
       CHECK (rule_id ~ '^(R[0-9]{3}|[a-z]{2,8}:[A-Za-z0-9][A-Za-z0-9_.-]{0,39})$');
   ALTER TABLE tax_items DROP CONSTRAINT tax_items_origin_check,
       ADD CONSTRAINT tax_items_origin_check
       CHECK (origin ~ '^(manual|rule:(R[0-9]{3}|[a-z]{2,8}:[A-Za-z0-9][A-Za-z0-9_.-]{0,39}))$');
   ```

2. **Rewrite** (the next release, after the expand is deployed and rehearsed): stored ids become qualified, and the
   code writes qualified ids for new rows. Rolling back to the expand release is safe, because it matches both forms.
   The owner role is `NOBYPASSRLS`, so FORCE is lifted on every table the statements read or write:

   ```sql
   ALTER TABLE tax_years    NO FORCE ROW LEVEL SECURITY;   -- read for the jurisdiction
   ALTER TABLE tax_findings NO FORCE ROW LEVEL SECURITY;
   ALTER TABLE tax_items    NO FORCE ROW LEVEL SECURITY;
   UPDATE tax_findings f SET rule_id = lower(y.jurisdiction) || ':' || f.rule_id
     FROM tax_years y WHERE y.id = f.tax_year_id AND f.rule_id ~ '^R[0-9]{3}$';
   UPDATE tax_items i SET origin = 'rule:' || lower(y.jurisdiction) || ':' || substr(i.origin, 6)
     FROM tax_years y WHERE y.id = i.tax_year_id AND i.origin ~ '^rule:R[0-9]{3}$';
   ALTER TABLE tax_items    FORCE ROW LEVEL SECURITY;
   ALTER TABLE tax_findings FORCE ROW LEVEL SECURITY;
   ALTER TABLE tax_years    FORCE ROW LEVEL SECURITY;
   ```

   The unique indexes that include `rule_id` and `origin` (`tax_core.sql:70-73,99-100`) hold, because the rewrite is a
   bijection within a year. History triggers skip writes without a scope, and `updated_at` moves on rewritten rows;
   both tables are small. The rehearsal checks that the count of findings per local id and year is unchanged.
3. **Contract** (one release later, marked as a rollback boundary): the CHECKs require a namespace and the
   read-both code goes.

**Step 1 as built (T2).** Migration `20270204020000_tax_vocabulary_expand.sql` has the two CHECKs above. `taxsys`
has `NormalizeRuleID` (to the local id), `QualifyRuleID`, `RuleIDForms` and their origin variants
(`internal/platform/taxsys/ruleid.go`; `taxtest.LocalRuleID` delegates to it). In the store (`internal/tax/ruleids.go`):

- `scanFinding`, `scanItem` and the count helpers of the plan summaries read a qualified id back bare;
- every lookup, update and delete by rule id or origin is `= ANY(ruleForms(...))` or `= ANY(originForms(...))`, a
  literal origin names both forms (`IN ('rule:R036', 'rule:de:R036')`), and the self-joins of findings compare the
  ids without namespace; a scan of the store files fails a statement that compares only one form;
- `upsertFinding` updates the row found by either form and keeps its form; new rows are written bare;
- an item is not inserted beside its qualified twin: the unique indexes guard one form only, so `insertItem` looks
  for the other forms of the origin first.

`markPrivateDeadlineAnnounced` and the filed guard's lookups match both forms. Readers of ids outside the tax tables:
the event payloads are written from findings read bare, and no tax plan writes rule ids into `proposed_actions.cites`
today; any that will use `NormalizeRuleID`. A test evaluates a household, rewrites its ids as step 2 will, and
evaluates again: the same findings and items, nothing created, the stored ids keep their form
(`internal/tax/ruleids_db_test.go`).

**Step 2 as built (T7).** Migration `20270204120000_tax_rule_ids_rewrite.sql`, a data rewrite; the CHECKs stay as step
1 left them, so the expand release still runs on the rewritten data:

- the two `UPDATE`s above under the FORCE lift of the three tables. The touch triggers of `tax_findings` and
  `tax_items` are off around them, so `updated_at` keeps saying when a person or an evaluation last changed a row
  instead of moving (as T3's backfill did); history records nothing (no scope);
- a bare row whose qualified twin is stored already (no release writes one: both look for the other form first) is
  left bare instead of failing the start; the store reads the two as one. The statements are idempotent: T10 runs
  them again before it tightens the CHECKs, for the rows the expand release writes after a rollback. Down strips
  the namespace again.

In the code:

- `taxsys.QualifyOrigin`; `upsertFinding` inserts `de:<id>` and `insertItem` `rule:de:<id>` whatever form they are
  given, and the rekey of R014 items onto their policy writes `rule:de:R036`. The scan of the store files also fails
  a written origin literal that is not qualified.
- Reads, lookups, updates and the twin check still take both forms, since the expand release writes bare ids after
  a rollback; an update keeps the form a row has. The tax package still compares local ids: `Draft.RuleID`,
  `Finding.RuleID`, `Item.Origin`, the API, the MCP tools and `lifeholder verify` show `R010` as before.
- Readers outside the tax tables. `proposed_actions.cites` is written and read through `taxsys.CanonicalRuleID`: a
  cite names no year whose system could normalise it, so a bare id (`LegacyNamespace`, `de`) reads as `de:R010`, and
  instruction cites stay. The tax event payloads keep what they carried: `tax.finding_created` the rule id as the
  engine reads it (local), `tax.deadline_upcoming` none, and no Go reader parses a rule id out of either (the
  pipelines declare no payload field of `tax.finding_created`), so `cmd/lifeholder/adapters_deadlines.go` needed no
  change. Entity history keeps what it recorded: a run from before the rewrite that rekeyed an R014 item (`origin`
  → `rule:R036`) no longer matches the row (`rule:de:R036`), so "revert this run" lists that item as changed since.
- Tests (`internal/tax/ruleids_db_test.go`): the store over both forms (this release's rows, then the expand
  release's); the migration over every member's rows, twins, `manual` and other namespaces, `updated_at` and the
  findings per local id and year, run twice and down again; an evaluated household made bare, evaluated, rewritten
  and evaluated again with the same views and nothing new.

**Step 3 as built (T10, the contract release).** Migration `20270204230000_tax_rule_ids_contract.sql` repeats T7's
two UPDATEs (for rows an expand image wrote bare after a rollback), refuses with the counts and how to list them while a
bare id remains (a bare twin beside its qualified row), and tightens the CHECKs to the namespaced form. In the code:

- the store writes and matches the stored form only (`storedRules`, `storedOrigins` = ANY); the twin check, the
  both-form literals and `sameRuleSQL` are gone; rows still read back local inside the engine;
- **one convention outside the engine**: a rule id is qualified in the API (`TaxFinding.rule_id`, `TaxItem.origin`),
  the MCP tools, the `tax.finding_created` payload and the decision cites (`tax.PublicRuleID`, `PublicOrigin`;
  `core:PRIV01` and the cites were already); `taxsys.ValidRuleID` is the contract's CHECK, `CanonicalOrigin` joins
  `CanonicalRuleID` for readers without a system;
- entity history's revert compares and restores `tax_findings.rule_id` and `tax_items.origin` in their stored form
  (`internal/history/revert.go`), so a run recorded before the rewrite neither reads as changed since nor restores a
  value the CHECK refuses.

### 4. Tax units, separate from the household

Persons and relationships are household facts (ADR 0008). A tax system derives who files together from them; the
engine stores the result explicitly, so a household of three adults can hold two units and an adult child's year can
be private.

```sql
-- core tax ledger (expand)
CREATE TABLE tax_units (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'household' CHECK (visibility IN ('private', 'household')),
    jurisdiction text NOT NULL CHECK (jurisdiction ~ '^[A-Z]{2}$'),
    kind         text NOT NULL CHECK (kind ~ '^[a-z]{2}:[a-z_]{1,40}$'),   -- de:couple, de:single, nl:fiscal_partners
    valid_from   date,
    valid_to     date,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE tax_unit_members (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'household' CHECK (visibility IN ('private', 'household')),
    tax_unit_id  uuid NOT NULL REFERENCES tax_units (id) ON DELETE CASCADE,
    person_id    uuid NOT NULL REFERENCES household_persons (id),
    role         text NOT NULL CHECK (role ~ '^[a-z]{2}:[a-z_]{1,40}$'),  -- de:taxpayer, de:spouse, nl:partner
    from_date    date,
    to_date      date,                                                     -- NL part-year partnership
    UNIQUE NULLS NOT DISTINCT (tax_unit_id, person_id, from_date)      -- from_date is NULL for whole-period members
);
SELECT lh_enable_rls('tax_units');
SELECT lh_enable_rls('tax_unit_members');

ALTER TABLE tax_years   ADD COLUMN tax_unit_id uuid REFERENCES tax_units (id);
CREATE UNIQUE INDEX tax_years_unit_year_idx ON tax_years (tax_unit_id, year) WHERE tax_unit_id IS NOT NULL;
ALTER TABLE tax_persons ADD COLUMN person_id uuid REFERENCES household_persons (id),
                        ADD COLUMN attrs jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(attrs) = 'object');
```

- **Backfill in Go at startup, idempotent:** for every household with tax years, one German unit — `de:couple` with
  roles `de:taxpayer` (the first member by creation, as `store.go:175-185` does) and `de:spouse` when the household's
  two persons have a married or registered relationship (ADR 0008 migrates today's implicit assumption into such a
  relationship), otherwise `de:single`; every tax year and tax person gets its link. A German info finding
  `de:UNIT_CONFIRM` asks the household once to confirm. Years created later by a previous release (after a rollback)
  are linked at the next start.
- **German units read the relationship**, not `len(persons) == 2`. The member count stands in for marital status
  on 20 non-test lines in 11 files (verified with `grep`), and every one must change:
  - `compute.go:293,566`
  - `rules_unterhalt.go:70`
  - `rules.go:1127-1128`
  - `rules_small.go:366`
  - `rules_medical.go:227`
  - `medical.go:150`
  - `rules_trips.go:270`
  - `rules_vorsorge.go:190,305-320`
  - `bescheid_sim.go:276,285`
  - `bescheid_compare.go:122,207`
  - `sheet_kz.go:111-114`

  They read `unit.Couple()` and the unit's member roles instead of `Persons[1]`. An archtest rule forbids
  `len(…Persons) == 2`, `< 2` and `Persons[1]` in `internal/tax` and `packs/*/tax`. For today's households the result
  is identical, which the German tax golden checks.
- **Uniqueness, expand/contract.** `UNIQUE (owner_id, year)` and the household index (`tax_core.sql:23-26`) stay during
  the rollback window. The previous release keeps creating years with `INSERT … ON CONFLICT DO NOTHING` (any unique
  violation) and then reads the household-visible year, so it cannot create duplicates. Features that need several
  years per owner and year — a second unit in one household, two jurisdictions in the year of a move — switch on only
  after the contract release:

  ```sql
  -- contract (rollback boundary)
  ALTER TABLE tax_years DROP CONSTRAINT tax_years_owner_id_year_key;
  DROP INDEX tax_years_household_year_idx;
  ALTER TABLE tax_years ALTER COLUMN tax_unit_id SET NOT NULL, ALTER COLUMN jurisdiction DROP DEFAULT;
  ```

  The engine reads the presence of the old constraint at startup and keeps those features off until it is gone.

As built (T8, 2026-12-27; `migrations/20270204160000_tax_units.sql`, `internal/tax/units.go`,
`internal/platform/taxsys/units.go`):

- **Schema** as above, without `tax_persons.attrs` (T2 added it). Triggers keep a member's unit and person, a year's
  unit and a tax person's person (which must be the person of the row's login) inside the row's household. A stored
  unit never changes: a year whose derivation changes is linked to the matching unit, found or written, so what an
  earlier evaluation computed with stays readable. Units take the visibility of their year.
- **The German policy** (`deriveUnit`, the German system's `taxsys.UnitPolicy`): a year computes for the household's
  logins in the tax order (the owner role first). Two logins married or registered partners on any day of the year
  are `de:couple` (`de:taxpayer`, `de:spouse`); cohabiting, parent and child, or a partnership outside the year is
  `de:single` with two taxpayers; **no relationship at all between two logins is still a couple, marked assumed**
  (a household whose persons were filled before its first tax year has no migrated relationship, which is not "not
  married"); the migrated marriage nobody confirmed is a couple marked pending. A household without persons (a
  database before the fill, a pure test) derives from its logins alone and is never stored. While `UNIQUE (owner_id,
  year)` exists a household year holds one unit with every login, so three adults stay three separate assessments
  as before, also with a married couple among them; the engine reads the constraint at start (`MultiUnitEnabled`).
- **Computation:** the unit is derived from the relationships as they are at every snapshot and evaluation, so a
  correction counts at once; the stored unit is its record. `Input.Unit` carries it; an input whose persons the unit
  does not name exactly (a what-if that adds a person) falls back to the persons alone. Household items without a
  person still split by count when persons are no couple (two: half each; three or more: the whole each, as before;
  `separateShare`).
- **Links:** the start (`tax.Module.Start`, after identity's fill in the start order) links every year without a
  unit and every tax person without a person, in the scope of the year's owner, under a per-household advisory lock;
  the creation of a year and every evaluation link it again. The log line is `tax: tax units linked` with `years`.
- **`de:UNIT_CONFIRM`** (info, household-visible, variants `pending` and `assumed`) is raised by the German system
  after its catalogue, not as a catalogue rule, so the rule list the German tax golden pins is unchanged; it resolves
  itself once a member confirms or enters the relationship.
- **Lines that read the unit:** the 20 lines above, `rules_bescheid.go`'s class simulation, the "not in the joint return" hints of trips and moves (`rules_trips.go`, R100 and R104 as R103), and the notice
  comparison's column order. A separate notice of either of two persons is compared with that person's tax whether
  they are a couple or not. The archtest is `internal/archtest/tax_units_test.go` (`len(…persons) == 2`, `< 2`,
  `…persons[1]`, case-insensitive, in `internal/tax` and `packs/*/tax`).
- **Reading the household:** the unit is derived in the transaction that reads or writes the year, from
  `household_persons` and `household_relationships` in the caller's scope, not through `identity/port.Persons`,
  which opens its own transaction.
- **Birth dates** are read with the persons; no German rule uses them yet. A login's birth date is that person's
  (owner decision 23, ADR 0008 §1).
- **Prompts:** `tax_purchase_class` and `tax_insurance_doc` are base prompts that name no country; the German wording
  is `packs/de/data/prompts/tax_*.yaml`, and the classifier describes the running year's unit from its slots
  `unit.couple`, `unit.single`, `unit.separate`. A German couple sends v1's instructions word for word.

**Contract as built (T10).** `20270204230200_tax_years_contract.sql` drops `UNIQUE (owner_id, year)` and
`tax_years_household_year_idx`, makes `tax_unit_id` NOT NULL and drops the `jurisdiction` default; the preflight
`20270204230100` refuses while a year has no unit (the previous release's start links them). A year is written with its
unit: `ensureYear` derives the unit, stores it (`storeUnit`: the unit and its members in one transaction) and inserts
the year with it under the household's unit lock; a household whose logins have no persons gets no year
(`ErrNoUnit`). `MultiUnitEnabled` is true from this release on; the German policy still derives one unit per household
year, so no result changes, and no feature derives several units yet.

### 5. Facts: requested by the system, provided by contributions

```go
type FactKind string // core: "wages", "workdays", "capital_income", "balances_at", "purchases", "insurances",
                     // "donations", "notices", "dependants"; pack kinds: "de:capital_kap"

type FactRequest struct {
	Kind FactKind
	On   *civil.Date // balances_at: the reference date (NL: 1 January)
}

type FactSource interface {
	Kind() FactKind
	Gather(ctx context.Context, sc scope.Scope, u Unit, year int, r FactRequest) (any, SourceState, error)
}
```

- Providers `Contribute[taxsys.FactSource]`. The engine gathers exactly `FactNeeds`; a kind without a provider is
  "not connected", as nil sources are today (`cmd/lifeholder/wire_tax.go:14-16`). This replaces the fixed source
  struct; the API's `SourceStatusName` enum gains a string `source_key`.
- **Balances on a date** come from two new generic ports, `finance.BalanceAt(ctx, sc, account, date)` and
  `invest.ValuationAt(ctx, sc, account, date)`, plus networth's ownership shares of household items. Both ports are
  useful outside tax (net worth, allowance asset tests).
  - **Each value carries its origin.** Possible origins: a provider balance (Enable Banking), a balance computed
    from an anchor balance plus bookings, a broker mark (IBKR Flex), or a **value the person entered or took from the
    institution's annual statement** (the Dutch jaaroverzicht states the 1 January value). An entered value
    overrides a computed one.
  - **Some balances are unknown.** File-imported accounts without a balance, and brokers without a price feed,
    report "unknown", and the system raises a finding instead of guessing. A security-price plugin kind
    (`QuoteSource`) is later work.
  - **Box 3 classification is NL pack data.** Each account and asset is classified as bank deposit, other asset or
    debt, with legal ownership shares. This lives in a table of the NL ledger (`nl_box3_assets`) that references
    `accounts` (an anchor table) and otherwise uses `(subject_kind, subject_id)` (ADR 0003 §2). Defaults: account
    kind `checking`/`savings`/`cash` = bank, broker accounts = other, networth liabilities = debts, own-home mortgages
    excluded (box 1).
- **Capital tax** goes behind a ledger contributed by the pack:

  ```go
  package investtax // internal/platform/investtax
  type Ledger interface {
	Jurisdiction() string
	YearFacts(ctx context.Context, sc scope.Scope, year int) (any, error)      // DE: today's KAP figures
	Checks(ctx context.Context, sc scope.Scope, year int) ([]Finding, error)   // DE: kapchecks.go
  }
  ```

  The German ledger is today's code (`internal/invest/ledger.go`, `kapchecks.go`, `fundtype.go`, `params.go`,
  `wht.go`). It also includes the broker tax-certificate extractor (`broker_pdf.v1`, `internal/invest/pdf.go`) and the
  German-only tables `broker_tax_statements` and `exemption_orders` (whose `amount <= 2000` is the joint
  Sparer-Pauschbetrag, `20261120060000_invest_broker.sql:183`). The German pack registers the ledger through
  `Registrar.CapitalTax` (ADR 0004 §1). NL needs no ledger for 2025-2028; invest keeps cost bases for a future
  actual-return regime.
- **Privacy across partners.** Box 3 and allowance tests need both partners' balances, but a member's private items
  are never added up in another member's scope (`internal/networth/doc.go:7-11`). Each person's own scoped job writes
  **aggregates without account ids** into `tax_unit_facts` with household visibility, only after that person opts in
  for the unit (the networth opt-in pattern). Without it, the system computes on what the viewer can see and the
  engine raises `core:PRIV01` ("a partner's data is not shared; the advice is incomplete").

  ```sql
  CREATE TABLE tax_unit_facts (
      id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
      owner_id     uuid NOT NULL REFERENCES users (id),
      household_id uuid NOT NULL REFERENCES households (id),
      visibility   text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
      tax_unit_id  uuid NOT NULL REFERENCES tax_units (id) ON DELETE CASCADE,
      year         int  NOT NULL CHECK (year BETWEEN 2020 AND 2100),
      kind         text NOT NULL CHECK (kind ~ '^([a-z]{2}:)?[a-z0-9_.]{1,60}$'),
      figures      jsonb NOT NULL CHECK (jsonb_typeof(figures) = 'object'),
      computed_at  timestamptz NOT NULL,
      UNIQUE (owner_id, tax_unit_id, year, kind)
  );
  SELECT lh_enable_rls('tax_unit_facts');
  ```

**As built (T6).**

- `internal/platform/taxsys/facts.go`: `FactKind` (the core kinds above plus `documents` and `subscriptions`, the shape
  of `tax_unit_facts.kind`), `FactRequest{Kind, On}`, `SourceState` (moved from `tax`), `FactSource`, `FactSources`
  (one provider per kind; `Gather` asks exactly the needs at once and keeps their order: no provider is
  `not_connected`, an error is `failed` and never fatal) and the gathered `FactSet` (`FactOf[T]`). `FactNeeds` is the
  optional interface `FactNeeder` (`taxsys.Needs`), so `System` itself is unchanged this wave. The providers take no
  unit yet: T8 adds the unit as a field of `FactRequest`, so no provider changes its signature. The `FactSet` reaches
  the German system inside its native snapshot, which already holds the facts by kind; `Snapshot.Facts` is added when a
  second system reads facts generically.
- The German needs are `wages`, `workdays`, `de:capital_kap`, `documents`, `subscriptions`, in the overview's order.
  The engine asks, per kind, a provider contributed through `Service.UseFactSources`, else for `de:capital_kap` the
  German capital-tax ledger (`Service.UseCapitalTax`), else the legacy field of `tax.Sources`, adapted to its kind; the
  fixed struct stays as that fallback until the root contributes every source. `SourceStatus` gains `Key`, the fact
  kind: the string `source_key` the API adds next to `SourceStatusName` (T4).
- **Balances on a date.** `finance/port.BalanceReader` (`BalanceAt`, `BalancesAt`): a value of the day in
  `balance_statements` wins; else the bank's balance walked to the day with the bookings in between exactly as net
  worth walks it (`provider` on the bank's own day, `computed` otherwise); else, for an account without a bank
  balance, the newest statement before the day walked the same way; else `unknown`. `invest/port.ValuationAtReader`
  (`ValuationAt`, `ValuationsAt`): net worth's figures of the day with their origin, `broker_mark` when every position
  has a market price of the day or the 16 days before it (the ledger's year-end window) and the account holds no cash,
  `computed` when one is valued by its own trade of that window or cash the events add up to counts, otherwise `unknown` (`price_missing`, `cash_unknown`, `no_events`). The
  `balances_at` provider is `tax.BalanceFacts` over both ports and `finance/port.Statements`, which applies entered
  values to broker accounts; its value is `[]taxsys.Balance` (subject, owner, visibility, kind, day, amount or nil,
  origin, reason). No German rule reads it.
- **`balance_statements`** (`migrations/20270204100000_finance_balance_statements.sql`, expand) is a core table hosted
  by finance: `(subject_kind, subject_id)` names a finance `account` or an invest `broker_account`, `on_date`,
  `amount`, `currency`, `origin` (`entered` or `statement`), an optional document and note; one value per household,
  subject and day, with the account's visibility; standard RLS, only the row's owner changes it
  (`finance.Balances.PutStatement`, `DeleteStatement`). No API writes it yet.
  *Final review of wave 2:* a bank account's values follow it: sharing or unsharing the account changes the owner's
  values in the same transaction, and deleting it deletes them. A private account, bank or broker, takes only its
  owner's values (`balanceAtSQL`, `BalanceFacts`), so a value another member entered while it was shared, or for a
  broker account by its id, never overrides the owner's figure. A broker account's values do not follow invest's
  visibility change yet: finance cannot read invest's accounts, so the WP that adds the API writing them also makes
  invest's `SetVisibility` carry them (through a finance port) and checks in `PutStatement`'s caller that the member
  sees the broker account.
- **Capital tax.** `internal/platform/investtax`: `Ledger` as above, its `Finding`, the optional `Extractor`
  (`Extraction{Task, Schema, Instructions}`), `Ledgers` by jurisdiction and `Facts(ledger, kind)`, a ledger's year facts
  as a fact source. The German ledger is `invest.Service.CapitalTax()`: `CapitalIncome` as its year facts
  (`invest/port.CapitalIncome`, which `tax` turns into the KAP broker years the root's adapter made before),
  `kapchecks.go`'s loss certificates and Freistellungsauftrag plan as findings (`de:loss_certificate`,
  `de:exemption_over_allowance`, `de:exemption_split`), and `broker_pdf.v1` (`pdf.go`) as its extraction. invest's PDF
  import still runs the task directly; `broker_tax_statements` and `exemption_orders` stay invest's tables until the
  German pack modules move.

**As built (T9, 2026-12-27;** `migrations/20270204200000_tax_unit_facts.sql`, `internal/tax/unit_facts*.go`,
`internal/tax/store_unit_facts.go`, `web/src/modules/tax/UnitFactsCard.tsx`**).**

- **Schema** as above for `tax_unit_facts`, plus the opt-in `tax_unit_fact_shares (owner_id, household_id,
  visibility = 'household', tax_unit_id, UNIQUE (owner_id, tax_unit_id))`: the row exists while the member shares,
  household-visible so every member sees who shares; standard RLS, so only the member writes it. A guard trigger keeps
  both tables' unit inside the row's household and refuses a household-visible aggregate without its owner's opt-in;
  deleting the opt-in deletes the member's shared aggregates of the unit in the same transaction (trigger). The
  opt-in is per stored unit: a year whose derivation changes is linked to another unit (§4), which asks again.
- **The stored kind** is the request's kind, and for a fact on a date its day: `balances_at.20260101`
  (`tax_unit_facts.kind`'s shape allows the dot). A **unit-fact kind** is one with an aggregator; today
  `balances_at`, whose aggregate (`tax.BalanceAggregate`) sums the member's own private accounts by account kind and
  currency, with known and unknown counts and the origins of the known values: no account id, no name, no booking.
  The household's accounts are left out (everyone reads them anyway).
- **The member's job** `tax.unit_facts` (queued at the opt-in, daily through `tax.unit_facts_all`, which fans out over
  the members who share, and on start) gathers, in the member's scope, the unit-fact kinds the system needs for every
  year linked to a shared unit, through the same providers as an evaluation, and upserts one aggregate per kind under a
  `FOR SHARE` lock of the opt-in (a concurrent opt-out waits, then deletes what it wrote). A failed or not connected
  provider keeps the stored aggregate; a kind the system no longer needs is deleted. A changed aggregate queues every
  member's evaluation of the year, and so does an opt-in or opt-out for every year of the unit that needs a unit fact.
  *Final review of wave 5:* the job also deletes the member's aggregates of a unit and year that no year links any more
  (a year relinked to another unit): nobody reads them and the card shows only the year's unit, so the member could not
  opt out of them otherwise. The opt-in of the old unit stays and applies again if a year links that unit again.
- **`core:PRIV01`** (info, private to the viewer, keyed by the other member's person, params `member`, `facts`,
  `year`; variant `pending` while that member shares and the job has not written yet) is raised by the engine after
  the system's drafts and the parameter findings, for each other member of the unit with a login whose aggregate of a
  needed kind the viewer cannot read. When the system needs no unit fact the evaluation reads nothing more.
- **Reading:** `Service.UnitFacts(ctx, sc, year)` returns the other members' shared aggregates of the year's unit. No
  system consumes them yet: the NL system (NL-1) adds them to what the viewer's scope gathered for box 3.
- **API:** `TaxService.GetTaxUnitSharing` and `UpdateTaxUnitSharing` (year; members with a login, who shares, when
  their newest aggregate was written, the facts the year needs). The card «Partners' figures» on the year page
  (`/papers/tax/<year>/year/params`) shows them with the caller's switch; it says when the year's system needs nothing.
- **Germany:** the German system needs no unit fact, so its households see the card say so, an opt-in writes nothing
  and `core:PRIV01` never appears; the German tax golden is unchanged.
- **Tests:** `internal/tax/unit_facts_db_test.go` is the RLS suite: a partner's private accounts are never readable,
  not even through what the viewer's scope gathers; only the aggregate after the partner's opt-in, and only while it
  lasts; nobody writes another member's opt-in or aggregate, nor a shared aggregate without an opt-in.

**As built (T9b, 2026-12-27, owner decision #27;** `migrations/20270204220000_tax_unit_facts_members.sql`**).** A
member's shared aggregates are visible to the **members of the tax unit** only, not to the whole household:

- A RESTRICTIVE SELECT policy `tax_unit_facts_unit_members` (ANDed with `lh_enable_rls`'s permissive ones): the owner
  reads their own rows; anyone else only when their person is a member of the row's unit (`tax_unit_members`, any
  period). UPDATE and DELETE read through it. The column `visibility = 'household'` keeps its meaning "shared with the
  unit"; the previous release reads through the policy too.
- The guard `lh_tax_unit_facts_check` also refuses an opt-in of someone who is not a member of the unit (the service
  refused it already); `tax_unit_fact_shares` stays household-visible (who shares is no figure).
- Service: `listUnitFacts` (behind `UnitFacts` and the evaluation) asks for the caller's membership itself, so no
  reader depends on the policy alone. A viewer outside the year's unit gets no `core:PRIV01`: no opt-in would let that
  viewer read an aggregate; the evaluation computes on what the viewer sees.
- Today the engine stores one unit per household year holding every adult, so every household, the reference one (one
  couple unit with both members) included, reads exactly what it read with T9. The narrowing bites once a household
  has several units (T10). Tests: `internal/tax/unit_facts_members_db_test.go`.
- *Final review of wave 6 (open for T10):* the policy is as strong as `tax_unit_members`, and that table is written
  under `lh_enable_rls`'s owner policy: any adult of the household may insert a row of their own that puts any
  household person, themselves included, into any unit of the household (`lh_tax_unit_members_check` checks only the
  household). No RPC writes it today (only the engine's derivation, in the year owner's scope), so nothing reaches it
  from outside; but a writer bug would make its author a member and let them read the unit's shared aggregates.
  Before several units per household year are switched on (T10), membership needs a writer the database trusts (a
  guard that only the unit's creator, or the system role, adds members) and the policy needs the member's
  `from_date`/`to_date` to overlap the aggregate's year (today any period counts, so a partner who left reads later
  years).

**As built (T10, the open item above).** `20270204230600_tax_unit_members_guard.sql`: a `tax_unit_members` row is
written only by the unit's derivation (its creator, `owner_id = lh_user_id()`, in the transaction that created the unit:
the unit's `created_at = now()`, which no member scope can move, since a trigger refuses every scoped UPDATE of
`tax_units` and `tax_unit_members`, "a stored unit never changes"), by a statement without a member scope, or through a
plan the added person approved (owner decisions #21 and #23): the transaction names, in `lh.tax_unit_member_plan`, an
approved plan of kind `tax.unit_member` of the writer whose params name the unit and the person, and the person's login
approved it (as its author or with an approval reaction and no veto), and so did every login already in the unit,
whose aggregates the added person reads from then on (`lh_tax_unit_plan_approved_by`; review of T10: without it a third
adult added themselves with the quorum's one other approval); the kind is one the quorum governs
(`lh_action_kind_needs_quorum`), so the other adults approve it too and its params are fixed. No code proposes such a
plan yet; a person without a login joins a unit only through the derivation. The RESTRICTIVE policy
`tax_unit_facts_unit_members` and `listUnitFacts` require the member's `from_date`/`to_date` to overlap the aggregate's
year. A member row has its unit's visibility (final review of wave 7d): the creator's derivation path does not check
which persons it writes, so the engine's own comparison is what keeps a year off a foreign unit (`findUnit` links a year
only to a stored unit whose members equal the derived ones), and a `private` member row in a `household` unit is one the
other logins do not see: the unit would compare equal to a derivation without that member and link another login's
year to a unit with a hidden reader (the check of every login already in the unit would miss it too). Tests:
`TestUnitsTablesGuarded` (`internal/tax/units_db_test.go`).

### 6. De-enumeration without renames

- **Database (expand only).** Category, form, tax-class, state and church CHECKs become shapes (category
  `~ '^([a-z]{2}:)?[a-z0-9_]+(\.[a-z0-9_]+)+$'`); `Validate` checks values. `tax_items.kz` keeps its column and CHECK
  (`20261125030000_tax_items_ext.sql:21`, three digits); a sibling `form_ref text` (`length ≤ 60`) carries references
  of other systems; the German code writes both and readers use `COALESCE(form_ref, kz)`, so the previous release
  keeps working. `tax_persons.attrs` holds pack person attributes (NL: birth date class, ruling); the German columns
  stay. `tax_notices` keeps its column names (`bekanntgabe`, `finanzamt`, `steuernummer`,
  `20261220040000_tax_notices.sql:17-45`); Go and the API call them `served_on`, `authority` and `reference`. Its
  `kind` stays closed (`assessment`, `prepayment`); instalments are signed. The register vocabularies open the same
  way (ADR 0002 §3): `tax_purchases.category` and `.depreciation`, `tax_insurances.ins_type`.
- **Database as built (T2).** One migration (`20270204020000_tax_vocabulary_expand.sql`) for all of them. The columns
  of the purchase register are `tax_purchase_lines.category` and `.depreciation`. Shapes: item category as above
  (≤ 60 characters), finding form `^([a-z]{2}:)?[A-Za-z0-9][A-Za-z0-9_.-]{0,39}$`, tax class
  `^([a-z]{2}:)?[A-Za-z0-9_]{1,20}$`, state `^([a-z]{2}:)?[A-Z0-9]{1,3}$`, church, depreciation and insurance type
  `^([a-z]{2}:)?[a-z0-9_]{1,40}$`, purchase line category like the item's but without the dot required (`unclassified`,
  `none`, `insurance`), `form_ref` `^[A-Za-z0-9][A-Za-z0-9:._/-]{0,59}$`, `attrs` a JSON object (default `{}`).
  `taxsys.Field` names each set and `taxsys.CheckShape` mirrors its shape; `ValidateValue` (shape, then
  `System.Validate`) runs before every write of the core: items (insert, a register's rewrite, the trips sync, the
  rekey of R014 items onto their policy), findings and persons, and through wrappers of the register stores (a
  line's classification and verdict, a policy's insert and update). The German system accepts exactly the lists the
  CHECKs had (`internal/tax/vocab.go`, pinned by `vocab_test.go`), so nothing changes for a German household;
  `vocab_db_test.go` has a test per formerly refused value. A trigger, `tax_items_form_ref_follows_kz`, moves a
  mirrored `form_ref` when a statement changes `kz` alone (the previous release's syncs do), so the dual write survives
  a rollback. `attrs` is the column only: German person attributes stay in their columns (`Validate` accepts the
  empty object), and no API writes it before T6/T8. The year settings stay with the settings codec; the proto string
  lists and the REST enums are T4's.
- **API.** A new `GetTaxCatalogue(year)` returns:
  - the **registers** the system uses (purchases, insurances, trips, donations, notices) with their vocabularies, so
    a register the system does not list answers `tax.not_applicable` for that jurisdiction (ADR 0004 §6);
  - categories, forms, choices, line categories, insurance types, deadline kinds, summary lines and sections;
  - JSON schemas of person attributes and year settings;
  - labels in the caller's locale. `Variant` gains `string key = 13`, `repeated EstimateLine lines = 14`, `repeated Share allocation =
  15`, `google.protobuf.Struct choice = 16`, `string explanation_key = 17`; `PersonTax` gains `lines`. The German
  fields stay, filled by the German system and marked deprecated. `DeadlineKind` and `SourceStatusName` gain string
  keys. The string validation lists in the proto (`tax.proto:317-340`) are removed in favour of `Validate`, which is
  wire-compatible.
- **REST.** The tax REST twin (`api/tax.yaml`, served by `internal/tax/http.go`) is retired before this step where the
  web already uses Connect; otherwise every enum change is made twice.
- **As built (T4, wave 2).**
  - `Catalogue(year, loc)` and `Texts()` are the optional interface `taxsys.Cataloguer`
    (`internal/platform/taxsys/catalogue.go`), asked for by `taxsys.CatalogueOf`; they join `System` itself when the
    next work package changes `system.go`. `Catalogue.Check` (every list value passes `ValidateValue`, labels resolve
    in `Texts`, a category's form is listed, line keys carry the system's namespace, schemas are JSON objects) and
    `CheckLines` (every line of a result is declared) are the catalogue tests of every system.
  - The German catalogue (`internal/tax/catalogue.go`) is exactly the vocabularies the German system validates
    (`catalogue_test.go`). Its labels are server texts (`texts_catalogue.go`, the strings the web app showed); a legal
    term is German in every locale and its entry says so (`Lang = "de"`), as does a text that falls back to another
    locale (`en` for `de`). The labels are in the caller's stored language (`users.locale`).
  - `GetTaxCatalogue` has no REST twin. The RPC fills in what the REST views have no field for: the variants' keys,
    lines and choices, the persons' lines, `kind_key` and `source_key`. A kind or source the enum does not name
    leaves the enum unset. The validation lists of `tax_class`, `state` and `category` are length bounds now, and the
    German system refuses an unknown value (`bad_request`) as REST did.
  - The web reads the catalogue for its pickers, labels, the sheet's form order, the estimate's rows, the deadline
    names and the section lists, and the string keys instead of the two enums. It waits for the catalogue, shows a
    failed one as the page's error, and fetches the tax queries again once a language switch is stored. The person
    and year settings forms still use the proto enums, and the German cards are not behind a slot yet (wave 3).
  - The REST twin is still served: the composition root's tests call it (`cmd/lifeholder`, root owner F4 in wave 2).
    Its retirement is staged: those tests move to the Connect services first, then the JSON routes go and only the
    two sheet downloads stay plain HTTP. `api/tax.yaml` stays the internal schema of the views until the views
    answer in proto.
  - A register's `tax.not_applicable` gate (`Catalogue.CheckRegister`, `taxsys.ErrNotApplicable`) is not wired into
    the registers' RPCs and jobs yet: with one system it cannot answer. The work package that registers a second
    system wires it, with the unit's error reason.
- **As built (T4, wave 3).**
  - The REST twin is retired (owner decision 1 of the roadmap). `tax.Module` mounts the filing
    sheet's two downloads (`GET /api/tax/years/{year}/sheet.csv` and `sheet.html`, `tax.SheetPaths`)
    and no JSON operation, so every other `/api/tax/*` path answers 404, the core's and each
    register's alike: a register disabled with `LIFEHOLDER_DISABLE` has no REST path left. The
    composition golden lost the 65 routes. `api/tax.yaml` stays the views' internal schema; the
    JSON adapter lives on in `internal/tax/views_json_test.go`, where the contract tests compare
    every RPC with the view it runs. The composition root's tests that called the JSON routes
    moved to the RPCs in the root request of this step.
  - `TaxCatalogue.params` (16) labels the year's parameters (`ListTaxParams`'s keys, in its order;
    the German terms the web kept as `PARAM_LABEL`), `CatalogueEntry.hint` (8) says what an option
    means (the text of `<label key>.hint`, today the commute claim's two options). The Go types are
    `taxsys.Catalogue.Params` and `taxsys.Entry.Hint`; `Check` covers the params.
  - Choices by key: `TaxYear.choices` (7) and `TaxPerson.choices` (11) carry the value of each
    year or person choice of the catalogue, `UpdateTaxYearRequest.choices` (5) and
    `UpdateTaxPersonRequest.choices` (9) set them (an option, or "" to clear a choice without a
    default). The German system keeps each choice in the column of its name, so the RPC reads and
    sets the view's field of that name and the system validates it as before; an unknown key, an
    unlisted value or a field of the request that says otherwise is `invalid_argument`. A system
    whose choices live in `attrs` or `settings` maps them when it is registered (T8, NL-0). The
    German fields and enums stay filled.
  - Web: the year and person forms are built from the catalogue's choices (with the hints),
    the person line shows the choices that are not at their default, parameter names and purchase
    subcategories are catalogue labels. The jurisdiction slot is `web/src/modules/tax/packSlot.tsx`:
    a pack's `web/src/packs/<country>/tax/pack.ts` (folder = jurisdiction in lower case) declares
    sections by page and section key, cards for a slot of a core section and short form names for
    a finding's chip; the year's catalogue picks the pack. A pack reaches the module only through
    `packApi.ts`. The German pack holds the Steuerbescheid check with its Einspruch draft and the
    Steuerklassen simulator (sections `bescheid` and `simulator` of «Год»), the small checks (bAV
    subsidy, §39a Freibetrag, ELSTER mails, Freistellungsauftrag, church tax; cards of
    `declaration.checks`) and the chips `§35a` and `ESt`. The core's address list knows only its
    own sections; a year without a pack shows them alone.
  - Not done here: `Cataloguer` joins `System` with the next change of `system.go` (T8); the
    register gate `tax.not_applicable` comes with the work package that registers a second system
    (K10's jurisdiction gate); the agent tools' enums and help from the catalogue (T8); the German
    estimate rows of the summary (Bruttoarbeitslohn to Vorsorgeaufwendungen, the Werbungskosten
    card) and the sections of the German-only registers (Arbeitszimmer, Unterhalt, medical,
    Nebenkosten) stay in the core's web until their units move into the pack (K10); the Connect
    comments of the register protos still name their retired REST paths.
- **As built (K10, wave 4).** The register gate is wired (ADR 0004 §6, as built in K10): `taxsys.Applies` and
  `RegisterGate`, the reason `tax.not_applicable`, each register's RPC handler wrapped by its unit and its scoped jobs
  skipping; the donations register is the core's `DonationService`. The household's system is its region's country's
  (`tax.SystemFor`), Germany's lists every register.
- **Agent tools and prompts.**
  - Frozen tool names keep their German flavour (`tax_bescheid`, pinned by the MCP golden), and their enums and long
    help come from the catalogue.
  - German-only tools (`arbeitszimmer_status`, `plan_arbeitszimmer`) belong to German pack modules and disappear
    with them.
  - The tax prompts are pack content registered through the system, and they describe the household's unit from
    data. Today they hard-code "two employees (Arbeitnehmer, joint assessment)" (`internal/tax/texts_prompts.go:7-9`).
- **Web.** `constants.ts`, the form order, the summary rows and the section list read the catalogue and
  `variant.lines`. The German cards (pension contributions, allowances, church tax, the assessment notice and
  objection views, the tax-class simulator) move to `web/src/packs/de/tax/` behind a slot keyed by jurisdiction.

### 7. Parameters with a state

`tax_years.params_version` and `params_state` record what the last evaluation used. At startup, years whose system now
reports a different version are queued for re-evaluation through the existing path (`service.go:848-935`). Two
engine findings make it visible: `core:PARAMS_PROVISIONAL` (info, while any value used is provisional) and
`core:PARAMS_FINAL` (reports the effect when values become final, for example "2026 box 3 rates are final: your tax
changes by −€12"). Germany uses the same mechanism when a ministry letter changes a value.

**As built (T6)** (`internal/tax/facts_params.go`). Every evaluation records the version and state (T1). The engine
adds its info findings to the system's drafts: `core:PARAMS_PROVISIONAL` (key: the version) while the set or a value
of it is not final, with the year's total; `core:PARAMS_FINAL` (key: the new version) once the set changed since such
a finding, with the effect against its total (variant `changed` while the new set is still provisional), or since the
year's last evaluation without one (variant `no_effect`, household-visible); its figures are those of its first
appearance until it is resolved; and `core:PARAMS_MISSING` (key: the coming year) on the newest supported year from its
1 December (ADR 0004 §10). The re-evaluation at start is the nightly fan-out's run at start (`PeriodicEvaluate`,
`RunOnStart`, unique per hour and rules version): a deploy that changes a parameter version within an hour of the
previous start without a new rules version is re-evaluated by the next night's run. German sets are final, one per
year, so a German household sees `core:PARAMS_MISSING` only, in December, while the next year's parameters are not
shipped.

### 8. The Netherlands through the same interfaces

A worked example for the first NL profile (all figures 2026 from public sources, shipped `verified: false` until a
second review). Two married partners, both born after 1963. Partner A is an employee with a box 1 wage of €90,000
after the 30 % ruling; partner B has no income. On 1 January 2026 they hold €150,000 in bank accounts and €100,000 in
a broker account, all in A's name, and no debts.

1. **Unit:** `nl:fiscal_partners`, two `nl:partner` members for the whole year. The NL unit policy accepts married and
   registered partners and cohabitants meeting the statutory conditions, and allows choosing partnership for the
   whole year when it existed for part of it.
2. **Facts:** `wages` (annual statement: fiscal wage, wage tax withheld, whether the wage-tax credit was applied per
   employer), `balances_at(2026-01-01)` from each partner's `tax_unit_facts`, `capital_income` (Dutch dividend tax
   withheld), donations and medical-cost items, `notices` (the provisional assessment).
3. **Box 3:** deemed return = 150,000 × 1.28 % (bank, **provisional**) + 100,000 × 6.00 % = 1,920 + 6,000 = 7,920.
   Base after the tax-free allowance = 250,000 − 2 × 59,357 = 131,286. Taxable benefit = 7,920 × 131,286 / 250,000 =
   4,159. Box 3 tax at 36 % = **€1,497**. The rate is flat, so the box 3 tax itself does not depend on the allocation.
4. **Credits decide.** B's general tax credit (AHK) is €3,115 (income below the phase-out start of €29,736). It is not
   paid out to B (born after 1963), and only its *tax share* can offset tax B owes: the credit is split into tax and
   national-insurance premium shares in proportion to the bracket 1 components (8.10 % of 35.75 %, about 22.7 %
   `[V]`), so about **€706**. With all of box 3 declared by A (the default by legal ownership) B owes nothing and the
   €706 is lost. With at least 706 / 1,497 ≈ **47 %** of the box 3 base allocated to B it is used fully. A's credits
   are absorbed by A's box 1 tax either way (AK 5,685 − 6.51 % × (90,000 − 45,592) ≈ €2,794; AHK 0 above €78,426).
5. **Variants:** `nl:declared` (by ownership), `nl:optimal` (B's share anywhere in [0.47, 1]; the pack picks 0.5 and
   explains the range; €706 less), `nl:even`. Each carries lines (`nl:box1.tax`, `nl:box3.tax`,
   `nl:credit.ahk.tax_share`, per person) and a `Choice` (`{"allocation": {"nl:box3": {"<A>": 0.5, "<B>": 0.5}}}`).
6. **The optimiser.** For fixed other shares the household total is piecewise linear in one item's share, so the best
   share of that item is 0, 1 or a breakpoint: where a partner's income crosses a bracket bound, a credit's phase-out
   start or end, the deduction-cap threshold, or where a partner's tax share of credits is exactly absorbed. Coordinate
   descent over at most four allocable items from several starts finds it in a few hundred evaluations; a test
   compares it with a 1 % brute-force grid. An `Objective` hook lets NL-2 add allowance (toeslagen) effects, because
   the allocation also changes each partner's income for those tests.
7. **Constraints are pack data with sources.** The list of allocable items (art. 2.17 Wet IB 2001) `[V]`. The research
   cites an official page saying the own-home item may be split only between co-owners who both live there; a review
   doubts that this applies to fiscal partners. The rule is therefore a parameter with `verified: false`, not code.
   Also to verify: whether box 3 income and personal deductions enter the phase-out base of the general tax credit;
   the example's saving depends on it when an allocation moves B across the phase-out start.
8. **Rules** (stored `nl:…`): `ALLOC01` (the optimal allocation saves at least €25 against the declared and even ones),
   `VA01` (an `Estimate` of the year differs from the provisional assessment by more than max(€100, 10 %): change it
   before interest starts), `LHK01` (two payers applied the wage-tax credit in the same months), `R30-01` (30 % ruling
   term, the 27 % cap for rulings started after 2023, from 2027 `[V]`, and the transitional partial non-resident
   option, item 12), plus `core:PARAMS_PROVISIONAL` and
   `core:PRIV01`. Country-neutral register rules (items without evidence, missing months, settlement vs bank) move to a
   shared `core:` set over time.
9. **Worksheet:** sections follow the screens of the online return; `Ref` is the screen path; a second list compares
   the household's figures with what the tax office pre-filled, line by line, because individuals have no filing API.
10. **Deadlines** with the NL region: filing 1 May 2027 (a Saturday; whether it rolls is `[V]`), extension to
    1 September, interest from 1 July (info), and per notice `nl:bezwaar` six weeks from the day after its date.
11. **Provisional assessment:** the NL notice parser stores it as `tax_notices{kind: prepayment}` with signed
    instalments; `Prepayments` feeds the forecast through the same interface that replaces the German quarterly
    source (`internal/forecast/sources.go:422-500`).
12. **Two caveats for the expat profile.**
    - **Partial non-resident status `[V]`.** Holders of a 30 % ruling that applied before 2023 may still be able to
      opt for partial non-resident taxation of boxes 2 and 3 for 2025 and 2026 under the transitional rule. The
      research only says "abolished (2025) [V]" (nl-research §1.8). If the option applies, partner A's box 3 base is
      zero for those years, which changes the example. The person attribute `nl:ruling` therefore records the ruling's
      start, and `R30-01` covers the option.
    - **Moving in from Germany.** In the year of arrival the household has a German year (or a German emigration
      part) and an NL M-form year for the same owner. Two jurisdictions per owner and year exist only after the
      contract release (§4). A mover's first NL year needs T10; earlier years and later years do not.
13. **Foreign withholding tax.** Dividend tax withheld abroad (common on an employer's US shares) is relieved only
    through the double-taxation reduction, not as a prepayment (nl-research §1.10). NL-1 shows it as a worksheet line
    with an info rule; computing the reduction is later work.

Every interface element above was needed by this walk: units, pack-schema person attributes, facts by date, variants
with a choice, parameter state, free-text worksheet references, `Served` = issue date (ADR 0005) and signed
instalments. Germany fills each of them without stubs.

### 9. Phase B (optional, after NL-1)

Move the German content (rules, parameters, sheet, texts, notice parser, simulator) from `internal/tax` into
`packs/de/tax` and split the registers into a generic core and German calculations. Because the pack evaluates its
own rules, the private rule context moves with them and no internal field needs exporting.

### 10. Testing a tax system

- **Case files.** A pack's tax system ships case files per supported year:
  `packs/<id>/tax/testdata/cases/<year>/<name>.yaml`. Each case has:
  - the unit (persons, roles, pack attributes), items, facts and notices;
  - the expected variants: `Total`, `Withheld`, `Refund`, and the named lines that matter;
  - the expected findings by rule id;
  - a `source`: an official or published worked example with URL and date, an official calculator run recorded
    with its date and inputs, or `own` for edge cases.

  A runner in `sdk/taxtest` evaluates every case through `Evaluate`, so the core runs the same harness for every pack.
- **Year coverage.** CI fails when a year in `Years()` has no case file, or has only `own` cases. Each supported year
  needs at least one case with an official or published source.
- **Property tests.**
  - More taxable income never lowers `Total` with everything else fixed.
  - Every variant's `Choice` round-trips through the settings codec.
  - Every line key is declared in the catalogue.
  - For NL, the allocation optimiser matches a 1 % brute-force grid (§8.6).
- **Germany.** The German tax golden (phase A) stays the refactor net. The case files add `own` cases for the edge
  cases the 77 rules encode. One worked example per year from public BMF or Länder material is a `[V]` task of the
  first year roll.
- **The Netherlands.** The §8 example is the first NL case. Further cases come from Belastingdienst examples
  (heffingskortingen tables, box 3 calculation pages), one per box, credit and allocable item, before NL-1 exits.
- **Parameter changes.** A change of a year's parameters (a new `Version`) must update or add the cases of that year
  in the same pull request. A provisional-to-final change records the effect that `core:PARAMS_FINAL` will report.

## Consequences

- A second country is a `System` implementation plus catalogue data; the engine, registers, worksheet and agent
  tools are shared.
- German results are pinned by a golden at every step, and every schema step is rollback-safe.
- The German API fields stay until clients move to lines; the API is temporarily wider than needed.
- Several tax years per owner and year arrive only after a contract release, so mixed-country years wait for it.
- Allocation advice depends on both partners sharing aggregates; without consent it is explicitly incomplete.

## Alternatives considered

- **A generalised `Input`/`Result` for every country.** A union of two laws in one struct; the German golden would be
  at risk in every change.
- **An exported `RuleContext` with the core running a rule list (or a `RuleContext.Ext any` escape hatch).** Freezes a
  German-shaped API or hides it behind a type assertion; the pack-owned `Evaluate` avoids both.
- **A `pack` column next to `rule_id`.** Two values to keep consistent and changed unique indexes; ids travel without
  their year into MCP results and logs, so the namespace belongs in the id.
- **Rewriting rule ids, renaming columns and dropping defaults in one migration.** Breaks the previous release on the
  migrated database (it writes bare ids, reads `kz` and the German notice columns, and inserts years without a
  jurisdiction). goose Down migrations do not help: an image rollback never runs them.
- **Deriving units only in code, with one year per household.** An adult child's private return and the year of a
  move between countries would be impossible.
- **Household = tax unit with a marital flag.** Fails for flat shares, adult children and part-year partnerships.
