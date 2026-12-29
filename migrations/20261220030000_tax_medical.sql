-- Medical costs as außergewöhnliche Belastungen (roadmap #11, T15/T16, ARCHITECTURE.md §9.36).
--
-- tax_medical_care: a person's confirmed Pflege-Pauschbetrag claim (§33b Abs. 6 EStG) for a year:
-- whom they care for, the highest Pflegegrad of the year (or Merkzeichen H), how many carers share
-- the lump sum, and the confirmations the law asks for (at home, unpaid). Health data, so always
-- private to the carer (CHECK visibility = 'private'); the amount reaches the joint return only as a
-- tax_items row the owner shares (agb.pflege). document_id: the Pflegegrad-Bescheid (foundation FK).
--
-- tax_items gains the categories agb.krankheit (Krankheitskosten, negative adjustments for
-- reimbursements) and agb.pflege; tax_findings gains the form 'AgB' (Anlage Außergewöhnliche
-- Belastungen). Other tracks extend the same two CHECK lists in parallel, so the lists are rebuilt
-- from the current constraint (every quoted value kept) plus ours instead of being retyped.
-- +goose Up
CREATE TABLE tax_medical_care (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    year         int  NOT NULL CHECK (year BETWEEN 2020 AND 2100),
    cared_name   text NOT NULL CHECK (length(cared_name) BETWEEN 1 AND 120),
    pflegegrad   smallint NOT NULL CHECK (pflegegrad BETWEEN 1 AND 5),
    helpless     boolean NOT NULL DEFAULT false,
    carers       smallint NOT NULL DEFAULT 1 CHECK (carers BETWEEN 1 AND 10),
    -- The person confirmed: care in their or the cared person's home in the EU/EEA, and no pay.
    at_home      boolean NOT NULL CHECK (at_home),
    unpaid       boolean NOT NULL CHECK (unpaid),
    document_id  uuid REFERENCES documents (id) ON DELETE SET NULL,
    -- The owner moved the Pauschbetrag into the joint return (its item is household then).
    shared       boolean NOT NULL DEFAULT false,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX tax_medical_care_owner_year_idx ON tax_medical_care (owner_id, year);
SELECT lh_enable_rls('tax_medical_care');
CREATE TRIGGER tax_medical_care_touch BEFORE UPDATE ON tax_medical_care FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- +goose StatementBegin
DO $$
DECLARE
    def  text;
    vals text[];
BEGIN
    -- pg_get_constraintdef prints the list as ARRAY['a'::text, ...] (as first created) or as
    -- '{a,b}'::text[] (once rebuilt from an array literal): both are read.
    SELECT pg_get_constraintdef(oid) INTO def FROM pg_constraint
     WHERE conrelid = 'tax_items'::regclass AND conname = 'tax_items_category_check';
    vals := CASE WHEN def ~ '''\{' THEN substring(def FROM '''(\{[^'']*\})''')::text[]
        ELSE ARRAY(SELECT DISTINCT m[1] FROM regexp_matches(def, '''([^'']+)''', 'g') AS m) END;
    vals := ARRAY(SELECT DISTINCT unnest(vals || ARRAY['agb.krankheit', 'agb.pflege']) ORDER BY 1);
    ALTER TABLE tax_items DROP CONSTRAINT tax_items_category_check;
    EXECUTE format('ALTER TABLE tax_items ADD CONSTRAINT tax_items_category_check CHECK (category = ANY (%L::text[]))', vals);

    SELECT pg_get_constraintdef(oid) INTO def FROM pg_constraint
     WHERE conrelid = 'tax_findings'::regclass AND conname = 'tax_findings_form_check';
    vals := CASE WHEN def ~ '''\{' THEN substring(def FROM '''(\{[^'']*\})''')::text[]
        ELSE ARRAY(SELECT DISTINCT m[1] FROM regexp_matches(def, '''([^'']+)''', 'g') AS m) END;
    vals := ARRAY(SELECT DISTINCT unnest(vals || ARRAY['AgB']) ORDER BY 1);
    ALTER TABLE tax_findings DROP CONSTRAINT tax_findings_form_check;
    EXECUTE format('ALTER TABLE tax_findings ADD CONSTRAINT tax_findings_form_check CHECK (form = ANY (%L::text[]))', vals);
END $$;
-- +goose StatementEnd

-- +goose Down
-- Rows written since (agb items, AgB findings) cannot be seen by the migration role under FORCE RLS;
-- the narrowed checks are NOT VALID so the rollback does not fail on them.
-- +goose StatementBegin
DO $$
DECLARE
    def  text;
    vals text[];
BEGIN
    -- pg_get_constraintdef prints the list as ARRAY['a'::text, ...] (as first created) or as
    -- '{a,b}'::text[] (once rebuilt from an array literal): both are read.
    SELECT pg_get_constraintdef(oid) INTO def FROM pg_constraint
     WHERE conrelid = 'tax_items'::regclass AND conname = 'tax_items_category_check';
    vals := CASE WHEN def ~ '''\{' THEN substring(def FROM '''(\{[^'']*\})''')::text[]
        ELSE ARRAY(SELECT DISTINCT m[1] FROM regexp_matches(def, '''([^'']+)''', 'g') AS m) END;
    vals := ARRAY(SELECT v FROM unnest(vals) AS v WHERE v NOT IN ('agb.krankheit', 'agb.pflege') ORDER BY 1);
    ALTER TABLE tax_items DROP CONSTRAINT tax_items_category_check;
    EXECUTE format('ALTER TABLE tax_items ADD CONSTRAINT tax_items_category_check CHECK (category = ANY (%L::text[])) NOT VALID', vals);

    SELECT pg_get_constraintdef(oid) INTO def FROM pg_constraint
     WHERE conrelid = 'tax_findings'::regclass AND conname = 'tax_findings_form_check';
    vals := CASE WHEN def ~ '''\{' THEN substring(def FROM '''(\{[^'']*\})''')::text[]
        ELSE ARRAY(SELECT DISTINCT m[1] FROM regexp_matches(def, '''([^'']+)''', 'g') AS m) END;
    vals := ARRAY(SELECT v FROM unnest(vals) AS v WHERE v NOT IN ('AgB') ORDER BY 1);
    ALTER TABLE tax_findings DROP CONSTRAINT tax_findings_form_check;
    EXECUTE format('ALTER TABLE tax_findings ADD CONSTRAINT tax_findings_form_check CHECK (form = ANY (%L::text[])) NOT VALID', vals);
END $$;
-- +goose StatementEnd
DROP TABLE tax_medical_care;
