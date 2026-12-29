# packs/nl/drafts: NL-R's draft catalogues

**Drafts of NL-R (2026-12-25), kept as the research record. Nothing here is compiled or loaded.** NL-0 (2026-12-27)
turned them into the pack: the loaded catalogues are [packs/nl/data/](../data/), the Go law is
[packs/nl/region](../region/) and [packs/nl/regimes](../regimes/), and [docs/packs/nl.md](../../../docs/packs/nl.md)
says what became of each file. What no kind reads yet stays here: the NL-2 rent and dunning tables (bunq's layout was not
researched). Research notes and sources:
[docs/research/nl/](../../../docs/research/nl/README.md).

| File | Became | Work package |
|---|---|---|
| [holidays/nl.yaml](holidays/nl.yaml) | `data/holidays/NL.yaml` (kind `holidays`) | NL-0 |
| [contract_rules/consumer.yaml](contract_rules/consumer.yaml) | Go: `regimes/contracts` (`contractlaw.Law`) | NL-0 |
| [finance/csv_profiles.yaml](finance/csv_profiles.yaml) | Rabobank, ING, ABN AMRO TAB: `data/finance/bank_csv.yaml` (the sign column, `YYYYMMDD`, positions, `details`: wave 6); the `/TRTP/` MT940 dialect: `data/finance/mt940.yaml` | NL-0 |
| [retention/nl.yaml](retention/nl.yaml) | `data/retention/rules.yaml` (kind `retention.rules`) | NL-0 |
| [tasks/yearly.yaml](tasks/yearly.yaml) | `data/tasks/templates.yaml`, region NL's `nl:bezwaar`; the tax dates are NL-1's | NL-0, NL-1 |
| [legal/dunning.yaml](legal/dunning.yaml) | — (NL `dunning.Law`) | NL-2 |
| [legal/rent.yaml](legal/rent.yaml) | — (NL `rent.Law`) | NL-2 |

## Original header

Tax parameters are not here: ADR 0004 §3 keeps them as typed Go in `packs/nl/tax`. Their source tables are
[docs/research/nl/params/](../../../docs/research/nl/params/), and the draft tax cases
[docs/research/nl/cases/](../../../docs/research/nl/cases/) (ADR 0006 §10).

## Conventions (ADR 0004 §3 and §9)

- Header: `catalog`, `schema`, `version` (bump on any edit). Entries have a unique `key`; dated rules have
  `valid_from` (and `valid_to` when they end).
- `status`: the law's state, `proposal | provisional | final`.
- `source`: `label`, `url`, `verified`, `checked` as in ADR 0004 §3, plus `evidence`
  (`official | secondary | derived | conflict | background`, see the research README) for the reviewer. A second
  source goes into `also:`. NL-0 decided that they do not: the loaded catalogues use `catalog.Source` (label, url,
  verified, checked), and the evidence of each value stays here and in the research notes.
- **Every value is `verified: false`.** `verified: true` needs a URL, a `checked` date and a reviewer other than the
  author (ADR 0004 §10). Owner decision 4: the UI marks unverified values "to verify".
- `checked: 2026-12-24` means the value comes from the research map of that day and was not re-read in NL-R;
  `2026-12-25` means NL-R read it at the URL that day.
- `note` carries `[V]` for what must be checked before `verified: true`.
- Holidays: `work: true` is a day off for work purposes (ADR 0005 §1 `Holiday.Work`), `deadline: true` a general
  holiday of the Algemene termijnenwet.
- No real data: profiles and rules describe formats and law, never a household's documents or statements.
