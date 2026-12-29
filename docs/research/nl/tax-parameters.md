# Income tax parameters 2025-2027: summary and resolved conflicts

Research notes of NL-R (2026-12-25). The full tables with a source per value are
[params/tax-2025.yaml](params/tax-2025.yaml), [params/tax-2026.yaml](params/tax-2026.yaml) and
[params/tax-2027.yaml](params/tax-2027.yaml); NL-1 transcribes them into typed Go (ADR 0004 §3). Evidence legend:
[README.md](README.md). Every value is `verified: false` until a second reviewer signs it (ADR 0004 §10; owner
decision 4: values ship marked "to verify").

The main source family is the Belastingdienst's **Fiscale informatie** pages (`/wps/wcm/connect/fisin/fisin<year>/...`),
one set per year, which state the tables of each year in full; the consumer pages of belastingdienst.nl and the
provisional-assessment page confirm them. All 2027 figures are law: the Belastingplan 2027 is adopted (Stb. 2026,
484, per ondernemersplein.overheid.nl).

## 1. Box 1

| | 2025 | 2026 | 2027 |
|---|---|---|---|
| Bracket 1 (below AOW age) | 35.82 % to 38,441 | 35.75 % to 38,883 | 35.84 % to 39,337 |
| Bracket 2 | 37.48 % to 76,817 | 37.56 % to 78,426 | 38.02 % to 80,819 |
| Bracket 3 | 49.50 % | 49.50 % | 49.50 % |
| Bracket 1 tax part / premiums | 8.17 / 27.65 | 8.10 / 27.65 | 8.19 / 27.65 |
| Bracket 1 at AOW age (born ≥ 1946) | 17.92 % | 17.85 % (derived, see note) | 17.94 % |
| Bracket 1 bound, born before 1946 | 40,502 | 41,123 | 41,763 |
| Deduction rate cap (aftrekbeperking) | 37.48 % | 37.56 % | 38.02 % |

- **Closed: the 2025 bracket bounds** (38,441 and 76,817; a secondary 76,814 is wrong).
- The premiums are AOW 17.90 %, Anw 0.10 %, Wlz 9.65 % in all three years; credits split into a tax share and
  premium shares in the same ratio (8.10 / 35.75 in 2026), which is what ADR 0006 §8.4 needs for the partner without
  income.
- `[V]` The fisin2026 table "born on or after 1 January 1946, AOW age reached" prints 35.75 % for bracket 1 (read
  twice); 2025 and 2027 print the AOW rate. The table carries 17.85 % = 8.10 + 0.10 + 9.65.
- `[V]` The 2027 table of rates for people reaching AOW age during the year has two values off the 1.49-point steps
  (June, August).

## 2. Credits

| | 2025 | 2026 | 2027 |
|---|---|---|---|
| AHK max / phase-out start / rate / nil at | 3,068 / 28,406 / 6.337 % / 76,817 | 3,115 / 29,736 / 6.398 % / 78,426 | 3,164 / 30,910 / 6.340 % / 80,819 |
| AHK phase-out income | verzamelinkomen | verzamelinkomen | verzamelinkomen |
| AK max / phase-out start / nil at | 5,599 / 43,071 / 129,078 | **5,685** / 45,592 / 132,920 | 5,791 / 47,784 / 136,740 |
| IACK min income / rate / max | 6,145 / 11.45 % / 2,986 | 6,239 / 11.45 % / 3,032 | 6,336 / 11.45 % / **2,927** |
| Ouderenkorting max / from / nil at | 2,035 / 45,308 / 58,875 | 2,067 / 46,002 / 59,782 | 2,100 / 46,718 / 60,718 |
| Alleenstaande-ouderenkorting | 531 | 540 | 549 |
| Jonggehandicaptenkorting | 909 | 923 | 938 |

- **Closed: AK 2026 maximum 5,685** (the 5,712 of a secondary source is not the law); the four-band table is
  continuous to the euro.
- **Closed: IACK 2027 maximum 2,927** (two official pages; 2,918 was wrong). The start of the maximum is 31,899 on
  the provisional-assessment page and 31,891 on the fisin page; 31,899 is consistent with the maximum. `[V]` the cell.
- `[V]` AK 2027, third band: the fisin page reads a base of 5,500, the provisional-assessment page 5,400; only 5,400
  makes the bands continuous.
- **The AHK phase-out runs on the verzamelinkomen since 2025** (boxes 1-3 after personal deductions): see
  [fiscal-partners.md](fiscal-partners.md) §3. AK and IACK use the arbeidsinkomen.
- AOW-age variants of AHK, AK and IACK are in the tables.
- Payout of unused credits to a non-earning partner born before 1963: unchanged in 2026-2027; the partial payout to
  partners born in 1963 or later is intended for 2028 (fiscal-partners.md §4).
- The full piecewise AK table is what NL-1 needs ("the pack should carry the whole piecewise table", research map
  §1.2); lifeholder's German `Tariff` struct does not fit it.

## 3. Box 2

| | 2025 | 2026 | 2027 (to 2030) |
|---|---|---|---|
| Low rate / bound | 24.5 % / 67,804 `[V]` | 24.5 % / 68,843 | **23.5 % / 68,843** |
| High rate | 31 % `[V]` | 31 % | **29 %** |

- **Closed: box 2 2027.** 23.5 % up to 68,843 and 29 % above for 2027 through 2030, bound fixed for that period,
  law adopted (ondernemersplein.overheid.nl and the fisin2027 page agree). The September 2026 proposals (low rate
  kept at 24.5 %, high rate 29.2 %, bound 69,607) are superseded and must not be used.
- `[V]` 2025: the fisin2025 page reads 67,000 / 33 % (the 2024 figures); the Belastingdienst's list of 2025
  changes and the KVK give 67,804 / 31 %, which the table uses.

## 4. Box 3

| | 2025 | 2026 | 2027 |
|---|---|---|---|
| Bank balances | 1.37 % **final** | 1.28 % provisional | 1.27 % provisional |
| Other assets | 5.88 % | 6.00 % | **6.38 %** |
| Debts | 2.70 % **final** | 2.70 % provisional | 2.85 % provisional |
| Allowance per person / partners | 57,684 / 115,368 | 59,357 / 118,714 | **60,280 / 120,560** |
| Debt threshold per person | 3,800 | 3,800 | 3,900 |
| Rate | 36 % | 36 % | 36 % |

- **Closed: the final 2025 bank and debt rates**: 1.37 % (was provisional 1.44 %) and 2.70 % (was provisional
  2.61 %), set by the regulation of 12 February 2026, Stcrt. 2026, 3708, retroactive to 1 January 2025.
- **Still provisional, on purpose: 2026 bank 1.28 % and debts 2.70 %.** The Belastingdienst says so in words
  ("nog voorlopig"); the final rates follow early in 2027 by the same kind of regulation. NL-1 ships them with
  `status: provisional` and `core:PARAMS_PROVISIONAL`; the 2026 cases must be updated in the same change that sets
  the final rates (ADR 0006 §10).
- **Closed: 2027 allowance 60,280 and other-assets rate 6.38 %** (three official pages each; 60,098 and 6.37 %
  were the bill's estimate and a secondary source).
- Rounding: the share is rounded to two decimals of a percent (stated on the 2027 page); the examples round the
  benefit and the tax down and are not consistent about the debt return. `[V]` the statutory rule; cases carry a
  tolerance of one or two euros.
- Green-investment exemption 2026: 26,715 per person (from an example). 2027: `[V]`, the example does not add up.
- The fiscal-partner allocation of box 3 switches between the joint savings base, the joint rendementsgrondslag
  and the green exemption depending on thresholds (fiscal-partners.md §1).

## 5. Own home

| | 2025 | 2026 | 2027 |
|---|---|---|---|
| Eigenwoningforfait 75,000 up to the villa bound | 0.35 % `[V]` | 0.35 % to 1,350,000 | 0.35 % to 1,370,000 |
| Above the villa bound | `[V]` | 4,725 + 2.35 % | 4,795 + 2.35 % |
| Hillen share | 76.667 % (derived) | 71.867 % | 67.067 % |

Lower WOZ bands (0 / 0.10 / 0.20 / 0.25 %) are in the tables.

## 6. Deductions (2026)

- **Specific medical costs:** threshold on the drempelinkomen 166 up to 9,680; 1.65 % up to 51,411; above that
  848 + 5.75 % of the excess (partners: 332 up to 19,360 on the joint income); uplift 40 % (113 % at AOW age) when
  the drempelinkomen is at most 41,123; car 0.25 per km. Closes the research map's secondary thresholds.
- **Gifts:** above 1 % of drempelinkomen (at least 60), at most 10 %; partners joint and freely divided; periodic
  gifts without threshold (cap 1.5 million); cultural ANBI uplift 25 % up to 1,250.
- **Public-transport travel deduction (reisaftrek OV): closed**, full tables 2025-2027 in the parameter files (one
  suspicious cell per year in 2026 and 2027, `[V]`). Maximum 2,609 / 2,649 / 2,691; above 90 km 0.29 / 0.29 / 0.30
  per km per travel day.

## 7. The expat ruling (30 % / 27 %) and partial non-resident status

| | 2025 | 2026 | 2027 |
|---|---|---|---|
| Maximum tax-free allowance | 30 % | 30 % (at most 78,600) | **27 %**; 30 % for rulings used before 2024 |
| Salary norm | 46,660 | 48,013 | 53,887; 49,262 for rulings used before 2025 |
| Salary norm, master's degree under 30 | 35,468 | 36,497 | 40,961; 37,446 transitional |
| Maximum term | 5 years, reduced by earlier stays | same | same |

- **Closed: partial non-resident status.** "Maakte u voor 2024 gebruik van de expatregeling, dan kunt u door
  overgangsrecht nog tot en met uw aangifte 2026 gebruikmaken van de partiële buitenlandse belastingplicht"
  (Belastingdienst). So: available for 2025 and 2026 to people who used the ruling **before 2024** (in 2023 or
  earlier), gone for everyone from 2027. The roadmap's NL-R item says "from before 2023"; the official condition is
  "before 2024" (secondary sources word it "at the latest over the last pay period of 2023").
- The rule `R30-01` therefore needs the ruling's first use (before 2024 or not) as a person attribute, as ADR 0006
  §8.12 already plans, plus the 2027 switch to 27 % and the grandfathered 30 %.

## 8. Other values found on the way

- Belastingrente (interest on tax): 5 % for 2026; 5.5 % expected for 2027 (`secondary`).
- Statutory interest (wettelijke rente): 4 % in 2026, **5 % from 1 January 2027**; commercial 10.4 % from 1 July
  2026, **10.9 % from 1 January 2027** (Rijksoverheid). For NL-2 dunning; see process-and-deadlines.md §6.

## 9. Not researched here

Lijfrente annual room, the elderly and single-parent credits beyond their amounts, the WWR 2029 regime, own-home
interest rules, alimony, the 2028 health-care cost changes, the deductible of the health insurance (eigen risico
2027): the research map's values stand with its confidence marks.
