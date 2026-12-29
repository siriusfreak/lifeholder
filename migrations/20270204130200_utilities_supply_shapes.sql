-- The utilities register's German law moves behind utilities.Law (ADR 0004 §5, roadmap K9): a
-- contract's supply type and a meter's meter-point id become shapes (ADR 0002 §3). 'basic_supply'
-- (Grundversorgung) and 'substitute_supply' (Ersatzversorgung) stay as the German law's legacy
-- keys, never rewritten; another country's law writes namespaced types. The German law still
-- writes an 11-digit MaLo; another country's id (an 18-digit EAN) or one without a law fits the
-- shape of letters and digits (the register normalises it to lower case without spaces).
-- Expand only: every value the previous release writes still passes, nothing is rewritten.
-- +goose Up
ALTER TABLE utility_contracts
    DROP CONSTRAINT utility_contracts_supply_type_check,
    ADD CONSTRAINT utility_contracts_supply_type_check CHECK (supply_type ~ '^([a-z]{2}:)?[a-z][a-z0-9_]{0,39}$');
ALTER TABLE utility_meters
    DROP CONSTRAINT utility_meters_malo_id_check,
    ADD CONSTRAINT utility_meters_malo_id_check CHECK (malo_id ~ '^[0-9a-z]{1,40}$');

-- +goose Down
-- Restores the closed list and the MaLo shape; fails while another law's value is stored.
ALTER TABLE utility_meters
    DROP CONSTRAINT utility_meters_malo_id_check,
    ADD CONSTRAINT utility_meters_malo_id_check CHECK (malo_id ~ '^[0-9]{11}$');
ALTER TABLE utility_contracts
    DROP CONSTRAINT utility_contracts_supply_type_check,
    ADD CONSTRAINT utility_contracts_supply_type_check CHECK (supply_type IN ('normal', 'basic_supply', 'substitute_supply'));
