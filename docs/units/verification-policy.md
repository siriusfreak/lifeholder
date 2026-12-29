# Verification policy for legal values

lifeholder computes deadlines, taxes, notice periods and allowances from values that come from law: holidays,
statutory terms, tax parameters, fee caps, contribution rates. A wrong value gives a household a wrong date or a
wrong amount, so every such value carries where it comes from and whether someone checked it (ADR 0004 §3, §10;
ADR 0006 §10). This page is the rule for every pack and every core table of legal values.

## Two independent flags

| Flag | Says | Values |
|---|---|---|
| `status` | the **law's** state | `proposal` (a draft bill), `provisional` (announced, not final, such as NL box 3 rates before year Y+2), `final` (empty means final) |
| `source.verified` | **our** checking against the source | `false` (shipped, flagged) or `true` (checked and signed) |

A final law can be unverified; a provisional value can be verified against its provisional source. Neither implies
the other.

## What a source is

Every catalogue entry of a legal table has a `source`, its own or the file's (the kinds that require one say so in
the [catalogue reference](reference/catalogues.md)); typed Go tax parameters carry `Label`, `URL` and `Verified`
(`internal/tax/params.go`, the parameter set's `ParamsVersion` standing in for `checked`):

```yaml
source: {label: "§ 2 Abs. 1 Rundfunkbeitragsstaatsvertrag", url: "https://www.rundfunkbeitrag.de/", verified: false, checked: 2026-11-21}
```

- `label`: the citation as a reader finds it (statute and paragraph, official table, decree).
- `url`: an absolute `https` link to the official source; the web renders it as it is, so nothing else is accepted.
- `checked`: the day (`YYYY-MM-DD`) someone last compared the value with the source.
- `verified`: see below.

## When a value may be `verified: true`

All three are required, and the loader refuses a `verified: true` source without the first two:

1. a **source URL** to an official or authoritative publication;
2. a **`checked` day**;
3. a **reviewer other than the author** who compared the value with that source, named in the pull request
   ("verified: <field or key> against <source>, <reviewer>"). The repository records the review, not the file.

Without all three, a value ships `verified: false`. That is allowed and normal: values are added unverified and
verified later.

## Unverified values are shown, never hidden

An unverified value is used, and the interface says so wherever it decides something a household sees: the
finding, deadline or figure carries a "to verify" mark (ADR README, `[V]`; owner decision 4 for NL). ADR 0004 §10
also gives the Settings → Units card each pack's count of unverified values in use (not built yet). Never mark a
value verified to remove the flag.

## Changing a value

- Bump the file's `version` (a day) on every edit; findings and decisions that used a value record the version.
- A value that changes by law gets a new dated entry (`valid_from`, `valid_to`) instead of an edit of the old one,
  so earlier years keep computing with the old value.
- An edit of a verified value resets it to `verified: false` unless the same pull request has a new review.
- Tax parameters change only with the tax cases of the affected years (ADR 0006 §10); the German tax golden changes
  only when the pull request says why.

## No real data

Values come from law and official publications, never from a household's documents. Tests and fixtures are
synthetic: a number taken from a real document is replaced, not rounded (ADR 0004 §9).
