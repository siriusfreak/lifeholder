-- +goose Up
-- A lot inherited over an internal transfer keeps how its cost is known in the sending account;
-- a share plan's vest (EquatePlus, §9.75) is now its own source «vest» (the value taxed as wage).
ALTER TABLE broker_transfer_lots DROP CONSTRAINT broker_transfer_lots_origin_source_check;
ALTER TABLE broker_transfer_lots ADD CONSTRAINT broker_transfer_lots_origin_source_check
    CHECK (origin_source IN ('trade', 'user', 'broker', 'vest', 'unknown'));

-- +goose Down
UPDATE broker_transfer_lots SET origin_source = 'broker' WHERE origin_source = 'vest';
ALTER TABLE broker_transfer_lots DROP CONSTRAINT broker_transfer_lots_origin_source_check;
ALTER TABLE broker_transfer_lots ADD CONSTRAINT broker_transfer_lots_origin_source_check
    CHECK (origin_source IN ('trade', 'user', 'broker', 'unknown'));
