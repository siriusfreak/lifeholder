-- Tasks by member id (ADR 0008 §4): a rotating household chore goes round tasks.rotation_members, the
-- household members in turn order; NULL is every adult of the household in member order (users.created_at,
-- id), which for two members is the alternation of the releases before. Expand only (ADR 0011): the stored
-- value rotation = 'alternate' and its CHECK stay as they are (read as round robin), no row is rewritten
-- (every existing chore keeps NULL), and the previous release, which never reads the column, keeps
-- alternating between two members. The ids are checked against the household when written (an array has no
-- foreign key); an id that is no member of the household when the turn passes is skipped.
-- +goose Up
ALTER TABLE tasks ADD COLUMN rotation_members uuid[]
    CONSTRAINT tasks_rotation_members_check CHECK (
        array_ndims(rotation_members) = 1
        AND cardinality(rotation_members) BETWEEN 1 AND 20
        AND array_position(rotation_members, NULL) IS NULL);

-- +goose Down
ALTER TABLE tasks DROP COLUMN rotation_members;
