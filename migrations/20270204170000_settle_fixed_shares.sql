-- N-way settle-up (ADR 0008 §5, roadmap H7): the fixed split of a household of three or more adults.
--
-- settle_settings.fixed_shares holds each member's share in per cent ({"<user id>": "33.34", ...}, summing to
-- 100) while the split is fixed and the household has more than two members. A household of two keeps
-- fixed_user_id and fixed_pct as before and leaves the column NULL; shares that do not name exactly the
-- household's members (one joined or left) fall back to the equal split, as a fixed member who left does.
--
-- Expand only (ADR 0011): a nullable column without a default, nothing rewritten; the previous release
-- does not read it (and answers a household of any other size than two with settle_needs_two_adults).
-- +goose Up
ALTER TABLE settle_settings ADD COLUMN fixed_shares jsonb;
ALTER TABLE settle_settings ADD CONSTRAINT settle_settings_fixed_shares_object
    CHECK (fixed_shares IS NULL OR jsonb_typeof(fixed_shares) = 'object');

-- +goose Down
ALTER TABLE settle_settings DROP CONSTRAINT IF EXISTS settle_settings_fixed_shares_object;
ALTER TABLE settle_settings DROP COLUMN IF EXISTS fixed_shares;
