# Allowlists of expected `verify` differences

A work package that changes what the application computes over existing data (a schema change, a
startup backfill, a rewrite of stored values) says here what a rehearsal may find different between
snapshot A (the old build, before the migration) and snapshot B (the new build, after it), and
nothing else may differ ([rehearsal.md](../rehearsal.md), ADR 0011 §3). One file per work package,
`<wp>.yaml` in lower case (`k2.yaml`, `t1.yaml`), written together with the change and reviewed with
it. A release rehearsal passes the files of all its work packages; their rules add up, in the order
the files are given.

The same files apply to the rollback comparison (A against C, the old build's snapshot of the
migrated copy): the old build does not see new fields, so a rule that allows a field to appear
simply explains nothing there.

The parser is `lifeholder verify --diff` (`internal/platform/verify`, type `Allowlist`); this page
follows it, and its doc comment is the reference when the two disagree.

## Format

```yaml
# docs/operations/allowlists/k2.yaml: K2, household settings (ADR 0004 §4)
allow:
  - path: /households/*/members/*/identity/household/country
    kind: added
    to: '^DE$'
    reason: K2 fills every existing household with DE at the first start (ADR 0004 §4)
  - path: /households/*/members/*/identity/household/timezone
    kind: added
    reason: the configured zone, HOUSEHOLD_TZ or Europe/Berlin
  - path: /households/*/members/*/tax/*/findings/*/rule_id
    kind: changed
    replace: {regexp: '^', with: 'de:'}
    reason: rule ids carry their pack prefix (ADR 0002)
  - path: /ledgers/goose_db_version/**
    reason: K2's migration
```

The paths in the example are illustrative: the layout of the snapshot is `lifeholder verify`'s.
The file has one key, `allow`, a list of rules; the work package goes in a comment.

| Field | Meaning |
|---|---|
| `path` | required: a path pattern (below) that must match the difference's whole path |
| `kind` | `added` (absent in A), `removed` (absent in B), `changed` (in both, another value) or `any` (the default) |
| `from` | optional: a regular expression A's value must match (not with `added`) |
| `to` | optional: a regular expression B's value must match (not with `removed`) |
| `replace` | optional, with `kind: changed`: `{regexp: ..., with: ...}`, B's value is exactly A's string with `regexp` replaced by `with` (Go's `ReplaceAllString`, `$1` for groups) |
| `reason` | required: why the difference is right, with the ADR or work package |

Every other key is an error, so a typo cannot widen a rule unnoticed. `from` and `to` are unanchored
(write `^` and `$`); a string value is matched as itself, any other value as compact JSON.

**Paths** are JSON Pointers (RFC 6901) into the snapshot, `~1` for a `/` and `~0` for a `~`
inside a key. In a pattern a segment is a `path.Match` pattern (`*` matches one whole segment), and
`**` matches any number of segments, including none: `/a/**` is everything under `/a`.
Differences are reported per leaf: a key present on one side only is the appearance (or the
disappearance) of each of its scalars, so `to:` can check a single value; an empty object or array,
or a value whose type changed, is one difference of its own.

**Arrays** compare element by element by index. `verify` keys its collections by id, so a new
element does not shift the others; an array in the snapshot is an ordered list where the order
itself is a result.

The first rule that matches a difference explains it. The diff reports every difference no rule
explains (exit status 1) and lists each rule with the number of differences it explained, so a
reviewer sees that the intended change did happen. A rule that explained nothing is listed, not
failed (`--strict` fails it; the rehearsal does not pass `--strict`, because a release's rules are
not all visible in the rollback comparison).
