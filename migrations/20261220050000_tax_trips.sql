-- Reisekosten, Bewerbungskosten, Umzugskosten (roadmap T10/G13, T08, T09; ARCHITECTURE.md §9.38).
--
-- Every row here is the owner's own and private (CHECK visibility = 'private'): trips come from the
-- owner's calendar, receipts and bookings, applications from the owner's mail (§9.11), moves from
-- the owner's payslips. Nothing in these tables is ever shown to the spouse; only the amounts reach
-- the return, as tax_items the owner creates by accepting (origin rule:R100 / R103 / R104), private
-- unless the owner shares them (tax_work_claims.share).
--
-- tax_trips: one business trip (Auswärtstätigkeit) or job-interview trip of the owner in a tax year.
-- source 'calendar' rows are made by the trips refresh from the calendar's trip runs (source_key
-- 'calendar:<first day>'), 'manual' ones by hand. rate_key is the BMF country / city key of the
-- Auslandspauschalen ('' = Germany). car_km: km driven with the own car (0.30 €/km). breakfasts,
-- lunches, dinners: meals the employer provided (Kürzung §9 Abs. 4a S. 8 EStG). hotel_breakfast: a
-- hotel bill with breakfast in one price (Rz. 118 BMF 25.11.2020). reimbursed_*: tax-free employer
-- reimbursements (§3 Nr. 16 EStG), reimbursement_known once the owner entered them.
--
-- tax_trip_costs: costs and reimbursement credits linked to a trip or to a claim (a move's removal
-- invoice): a mail extraction, a document or a booking of the owner (source ids without FK, §9.7),
-- or typed by hand. One row per source per trip; an excluded row stays so the refresh does not offer
-- it again.
--
-- tax_work_claims: the owner's decision per year and kind: 'trips' (all trips of the year),
-- 'application' (Bewerbungskosten) and 'move' (Umzugskosten, one per moving day). status suggested
-- / accepted / dismissed, share = the amount goes into the household return.
--
-- tax_applications: application mails (mail-derived classification, §9.11: private only, no
-- subject or company stored): the email id, the day, the portal domain, the kind.
-- +goose Up
CREATE TABLE tax_trips (
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id            uuid NOT NULL REFERENCES users (id),
    household_id        uuid NOT NULL REFERENCES households (id),
    visibility          text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    year                int NOT NULL CHECK (year BETWEEN 2020 AND 2100),
    kind                text NOT NULL DEFAULT 'business' CHECK (kind IN ('business', 'interview')),
    source              text NOT NULL CHECK (source IN ('calendar', 'manual')),
    source_key          text CHECK (source_key ~ '^calendar:[0-9]{4}-[0-9]{2}-[0-9]{2}$'),
    start_on            date NOT NULL,
    end_on              date NOT NULL,
    title               text NOT NULL DEFAULT '' CHECK (length(title) <= 200),
    destination         text NOT NULL DEFAULT '' CHECK (length(destination) <= 200),
    rate_key            text NOT NULL DEFAULT '' CHECK (length(rate_key) <= 120),
    car_km              numeric(8, 1) NOT NULL DEFAULT 0 CHECK (car_km >= 0 AND car_km <= 100000),
    breakfasts          int NOT NULL DEFAULT 0 CHECK (breakfasts BETWEEN 0 AND 400),
    lunches             int NOT NULL DEFAULT 0 CHECK (lunches BETWEEN 0 AND 400),
    dinners             int NOT NULL DEFAULT 0 CHECK (dinners BETWEEN 0 AND 400),
    hotel_breakfast     boolean NOT NULL DEFAULT false,
    reimbursed_travel   numeric(12, 2) NOT NULL DEFAULT 0 CHECK (reimbursed_travel >= 0),
    reimbursed_meals    numeric(12, 2) NOT NULL DEFAULT 0 CHECK (reimbursed_meals >= 0),
    reimbursement_known boolean NOT NULL DEFAULT false,
    status              text NOT NULL DEFAULT 'suggested' CHECK (status IN ('suggested', 'accepted', 'excluded')),
    note                text NOT NULL DEFAULT '' CHECK (length(note) <= 1000),
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    CHECK (end_on >= start_on AND end_on - start_on <= 366),
    CHECK ((source = 'calendar') = (source_key IS NOT NULL))
);
CREATE UNIQUE INDEX tax_trips_source_idx ON tax_trips (owner_id, source_key) WHERE source_key IS NOT NULL;
CREATE INDEX tax_trips_year_idx ON tax_trips (owner_id, year, start_on);
SELECT lh_enable_rls('tax_trips');
CREATE TRIGGER tax_trips_touch BEFORE UPDATE ON tax_trips FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

CREATE TABLE tax_work_claims (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    year         int NOT NULL CHECK (year BETWEEN 2020 AND 2100),
    kind         text NOT NULL CHECK (kind IN ('trips', 'application', 'move')),
    -- '' for trips and application; the moving day (YYYY-MM-DD) for a move.
    key          text NOT NULL DEFAULT '' CHECK (key ~ '^([0-9]{4}-[0-9]{2}-[0-9]{2})?$'),
    status       text NOT NULL DEFAULT 'suggested' CHECK (status IN ('suggested', 'accepted', 'dismissed')),
    share        boolean NOT NULL DEFAULT false,
    -- application: counted applications (NULL = the detected count) and € per application; move:
    -- persons moving along (the Pauschale), the new employer's name is never stored.
    count        int CHECK (count BETWEEN 0 AND 1000),
    rate         numeric(8, 2) CHECK (rate >= 0 AND rate <= 1000),
    persons      int CHECK (persons BETWEEN 1 AND 20),
    move_on      date,
    -- Costs typed by hand on top (application folders, photos, removal costs without a receipt).
    extra        numeric(12, 2) NOT NULL DEFAULT 0 CHECK (extra >= 0),
    note         text NOT NULL DEFAULT '' CHECK (length(note) <= 1000),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    CHECK ((kind = 'move') = (key <> '')),
    UNIQUE (owner_id, year, kind, key)
);
SELECT lh_enable_rls('tax_work_claims');
CREATE TRIGGER tax_work_claims_touch BEFORE UPDATE ON tax_work_claims FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

CREATE TABLE tax_trip_costs (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    trip_id      uuid REFERENCES tax_trips (id) ON DELETE CASCADE,
    claim_id     uuid REFERENCES tax_work_claims (id) ON DELETE CASCADE,
    kind         text NOT NULL CHECK (kind IN ('transport', 'lodging', 'other', 'reimbursement', 'removal')),
    source_kind  text NOT NULL CHECK (source_kind IN ('mail_extraction', 'document', 'transaction', 'manual')),
    source_id    uuid,
    label        text NOT NULL DEFAULT '' CHECK (length(label) <= 200),
    on_day       date NOT NULL,
    amount       numeric(12, 2) NOT NULL CHECK (amount >= 0),
    breakfast    boolean NOT NULL DEFAULT false,
    status       text NOT NULL DEFAULT 'suggested' CHECK (status IN ('suggested', 'linked', 'excluded')),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    CHECK ((trip_id IS NULL) <> (claim_id IS NULL)),
    CHECK ((source_kind = 'manual') = (source_id IS NULL))
);
CREATE UNIQUE INDEX tax_trip_costs_trip_source_idx ON tax_trip_costs (trip_id, source_kind, source_id)
    WHERE trip_id IS NOT NULL AND source_id IS NOT NULL;
CREATE UNIQUE INDEX tax_trip_costs_claim_source_idx ON tax_trip_costs (claim_id, source_kind, source_id)
    WHERE claim_id IS NOT NULL AND source_id IS NOT NULL;
CREATE INDEX tax_trip_costs_owner_idx ON tax_trip_costs (owner_id, source_kind, source_id);
SELECT lh_enable_rls('tax_trip_costs');
CREATE TRIGGER tax_trip_costs_touch BEFORE UPDATE ON tax_trip_costs FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

CREATE TABLE tax_applications (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    year         int NOT NULL CHECK (year BETWEEN 2020 AND 2100),
    email_id     uuid NOT NULL,
    received_on  date NOT NULL,
    kind         text NOT NULL CHECK (kind IN ('sent', 'interview')),
    portal       text NOT NULL DEFAULT '' CHECK (length(portal) <= 120),
    excluded     boolean NOT NULL DEFAULT false,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, email_id)
);
CREATE INDEX tax_applications_year_idx ON tax_applications (owner_id, year);
SELECT lh_enable_rls('tax_applications');
CREATE TRIGGER tax_applications_touch BEFORE UPDATE ON tax_applications FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT, INSERT, UPDATE, DELETE ON tax_trips, tax_work_claims, tax_trip_costs, tax_applications TO lifeholder_app;
GRANT SELECT ON tax_trips, tax_work_claims, tax_trip_costs, tax_applications TO lifeholder_backup;

-- +goose Down
DROP TABLE tax_applications;
DROP TABLE tax_trip_costs;
DROP TABLE tax_work_claims;
DROP TABLE tax_trips;
