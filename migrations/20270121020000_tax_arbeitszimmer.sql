-- Häusliches Arbeitszimmer (§4 Abs. 5 Satz 1 Nr. 6b EStG as of the JStG 2022; ARCHITECTURE.md §9.74).
--
-- tax_arbeitszimmer: one person's setup of a tax year, STRICTLY PRIVATE (CHECK visibility =
-- 'private'): the spouse never sees the rooms, the answers or the cost decisions. Each spouse has
-- their own row (the conditions and the Jahrespauschale are per person, BMF 15.08.2023 Rn. 19–20).
--
--   periods    — up to four stretches of months, each with the room's and the flat's m² and an
--                optional rent-module tenancy id (a move within the year is two periods):
--                [{"from_month","to_month","room_m2","flat_m2","lease_id"?,"label"?}]
--   exclusive_use, not_passage, same_work, mittelpunkt — the questionnaire (NULL / '' = unanswered)
--   shared_pct — the person's part of household-account bookings, in percent
--   costs      — costs typed by hand: [{"id","kind","description","amount","paid_on"?,"room"}]
--   overrides  — the person's include/exclude decisions on found lines: [{"key","include"}], keys
--                'transaction:<uuid>' | 'statement:<uuid>' | 'insurance:<uuid>' (no FK, §9.7)
--
-- The cost lines themselves are not stored: they are read in the person's scope on every view
-- (bookings, tenancies, statements, the insurance register). The comparison's outcome reaches the
-- return only through the person's own calculation (their Anlage N), never as a household row.
-- +goose Up
CREATE TABLE tax_arbeitszimmer (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id      uuid NOT NULL REFERENCES users (id),
    household_id  uuid NOT NULL REFERENCES households (id),
    visibility    text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    year          int NOT NULL CHECK (year BETWEEN 2023 AND 2100),
    periods       jsonb NOT NULL DEFAULT '[]'
        CHECK (jsonb_typeof(periods) = 'array' AND jsonb_array_length(periods) <= 4),
    exclusive_use boolean,
    not_passage   boolean,
    same_work     boolean,
    mittelpunkt   text NOT NULL DEFAULT '' CHECK (mittelpunkt IN ('', 'yes', 'no')),
    shared_pct    int NOT NULL DEFAULT 50 CHECK (shared_pct BETWEEN 0 AND 100),
    costs         jsonb NOT NULL DEFAULT '[]'
        CHECK (jsonb_typeof(costs) = 'array' AND jsonb_array_length(costs) <= 100),
    overrides     jsonb NOT NULL DEFAULT '[]'
        CHECK (jsonb_typeof(overrides) = 'array' AND jsonb_array_length(overrides) <= 500),
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, year)
);
SELECT lh_enable_rls('tax_arbeitszimmer');
CREATE TRIGGER tax_arbeitszimmer_touch BEFORE UPDATE ON tax_arbeitszimmer FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- +goose Down
DROP TABLE tax_arbeitszimmer;
