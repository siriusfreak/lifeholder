-- Merged subscriptions (module internal/subscriptions).
--
-- The same subscription can be found twice: from the bank bookings and from the receipts in mail
-- («ANTHROPIC* CLAUDE SUB» and «Anthropic, PBC»), or from two bank series of one merchant (paid
-- through PayPal, later directly). The detection merges such pairs (and a person can merge or
-- split them by hand): the absorbed row stays as a tombstone with merged_into set, so the
-- detection keeps matching its series to it and never creates the duplicate again; lists hide
-- it, and the survivor's detail reads the absorbed rows' bank charges, signals and documents under
-- their own RLS (an owner-private mail signal stays the owner's, §9.11).
--
-- merged_manual: a person merged it (the detection did otherwise).
-- kept_apart: subscriptions a person split this one from; the detection never merges it with them
-- again.
-- merge_undo: the survivor as it was before it absorbed this one, and what it took over (copies),
-- so a split gives back exactly that.
-- +goose Up
ALTER TABLE subscriptions
    ADD COLUMN merged_into   uuid REFERENCES subscriptions (id) ON DELETE SET NULL,
    ADD COLUMN merged_at     timestamptz,
    ADD COLUMN merged_manual boolean NOT NULL DEFAULT false,
    ADD COLUMN kept_apart    uuid[] NOT NULL DEFAULT '{}' CHECK (cardinality(kept_apart) <= 100),
    ADD COLUMN merge_undo    jsonb,
    ADD CONSTRAINT subscriptions_merged_not_self CHECK (merged_into IS NULL OR merged_into <> id);
CREATE INDEX subscriptions_merged_into_idx ON subscriptions (merged_into) WHERE merged_into IS NOT NULL;

-- +goose Down
DROP INDEX subscriptions_merged_into_idx;
ALTER TABLE subscriptions
    DROP CONSTRAINT subscriptions_merged_not_self,
    DROP COLUMN merge_undo,
    DROP COLUMN kept_apart,
    DROP COLUMN merged_manual,
    DROP COLUMN merged_at,
    DROP COLUMN merged_into;
