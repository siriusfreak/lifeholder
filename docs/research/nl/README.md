# Netherlands: research verification (NL-R)

Work package NL-R of the R2/R3 plan ([roadmap](../../roadmap.md) §2 and §11): close the open legal and data items
before any Dutch value is marked verified, and leave sourced notes and draft catalogues for NL-0 (proof pack),
NL-1 (tax) and NL-2 (household administration). Status of 2026-12-25. The first supported NL profile: an employee,
possibly with a fiscal partner (ADR 0004).

Nothing here is compiled or read by code. The catalogue drafts live in [packs/nl/data/](../../../packs/nl/data/)
(not compiled until NL-0); the tax parameters, which ADR 0004 §3 keeps as typed Go, are source tables here in
[params/](params/); draft tax cases are in [cases/](cases/).

## Files

| File | Content |
|---|---|
| [tax-parameters.md](tax-parameters.md) | Box 1-3, credits, own home, deductions, expat ruling 2025-2027: summary and resolved conflicts |
| [params/tax-2025.yaml](params/tax-2025.yaml), [2026](params/tax-2026.yaml), [2027](params/tax-2027.yaml) | Every parameter with source, state and check date, for NL-1's Go tables |
| [fiscal-partners.md](fiscal-partners.md) | Art. 2.17 Wet IB 2001, the own-home question, the AHK phase-out base, credit payout, the ADR 0006 §8 example recomputed |
| [process-and-deadlines.md](process-and-deadlines.md) | Filing date, extension, M-form, interest, objection; Algemene termijnenwet and gelijkstelling days; rent and telecom article numbers; statutory interest |
| [banking-formats.md](banking-formats.md) | Bank CSV/TAB/MT940/CAMT layouts; annual statements and 1 January values |
| [tax-cases.md](tax-cases.md), [cases/](cases/) | Belastingdienst worked examples as draft case files (ADR 0006 §10) |

## Method and rules

- Sources in this order: wetten.overheid.nl and the Staatscourant/Staatsblad (zoek.officielebekendmakingen.nl),
  belastingdienst.nl (above all the yearly **Fiscale informatie** pages, `/fisin<year>/`), rijksoverheid.nl,
  ondernemersplein.overheid.nl, government agencies (ACM, Huurcommissie); then vendors' own documentation; then
  secondary sources. wetten.overheid.nl refused automated reads on 2026-12-25, so law texts were read through the
  mirror maxius.nl and are marked `secondary` until a reviewer reads them at the official URL.
- Starting point: the research map of 2026-12-24 (an internal working file, not in the repository), its §16 open
  items and the NL-R list of the roadmap. Values the map had and NL-R did not re-read keep the map's check date
  (2026-12-24) and its confidence.
- No query contained personal data, and nothing here is about a real household: every case uses synthetic persons.
- **Every value is `verified: false`.** ADR 0004 §10 needs a reviewer other than the author for `verified: true`;
  NL-R is the author. Owner decision 4 (2026-12-25): unverified NL values ship and the UI marks them "to verify".

### Evidence levels

The `evidence` field next to each source (an NL-R addition to ADR 0004 §3's `Source{Label, URL, Verified,
Checked}`) says how strong the reading is; it maps onto the research map's legend.

| `evidence` | Map legend | Meaning |
|---|---|---|
| `official` | [O] | Read on an official page or official publication on the `checked` date. Candidate for `verified: true` after the second review. |
| `secondary` | [S] | A secondary source, a vendor's documentation, an official page seen only as a search snippet, or a law text through a mirror. |
| `derived` | — | Computed from official values or read from an official worked example rather than a rule statement. |
| `conflict` | [V] | Official sources disagree with each other or with arithmetic; the note says which value was chosen and why. |
| `background` | [V] | Background knowledge of the author, not found in a source. Must be checked. |

`[V]` in the notes marks what a reviewer must check before `verified: true`. `status` is independent of all this:
it is the law's state (`proposal`, `provisional`, `final`).

## The NL-R items (roadmap §2), closed or open on purpose

| # | Item | Result | Where |
|---|---|---|---|
| 1 | 2025 bracket bounds | **Closed**: 38,441 and 76,817 (born before 1946 at AOW age: 40,502) | tax-parameters.md §1 |
| 2 | 2027 IACK maximum | **Closed**: 2,927; the start of the maximum 31,899 vs 31,891 `[V]` | §2 |
| 3 | 2026 AK maximum | **Closed**: 5,685 (table continuous) | §2 |
| 4 | 2027 box 3 allowance and other-assets rate | **Closed**: 60,280 (partners 120,560) and 6.38 % | §4 |
| 5 | Final 2025 and 2026 bank and debt rates | 2025 **closed**: 1.37 % and 2.70 % final (Stcrt. 2026, 3708). 2026 **open on purpose**: still provisional (1.28 %, 2.70 %), final early 2027 | §4 |
| 6 | Box 2 2027 | **Closed**: 23.5 % to 68,843, 29 % above, 2027-2030, adopted | §3 |
| 7 | Does the 1 May 2027 filing deadline roll? | **Closed: no.** The Atw does not apply to the filing term (BFB 2023 § 15.1); due before 1 May, so Friday 30 April 2027 | process-and-deadlines.md §1 |
| 8 | Exact list of allocable items (art. 2.17 Wet IB 2001) | **Closed** (law text via mirror `[V]` official re-read; Belastingdienst list) | fiscal-partners.md §1 |
| 9 | Own-home allocation condition for fiscal partners | **Closed: no condition.** The "co-own and both live there" sentence is a criterion for cohabitants to be fiscal partners | fiscal-partners.md §2 |
| 10 | Do box 3 income and personal deductions enter the AHK phase-out base? | **Closed: yes**, the phase-out runs on the verzamelinkomen since 2025 | fiscal-partners.md §3 |
| 11 | AHK payout phase-down | **Closed for 2025-2027** (unchanged: born before 1963 only); 2028 partial payout for born 1963+ by royal decree **open on purpose** `[V]` | fiscal-partners.md §4 |
| 12 | Rent-notice article number | **Closed**: art. 7:252 (1) BW, two months before (social rent); mid/free sector art. 7:248 (4) BW and art. 10 Uhw | process-and-deadlines.md §3 |
| 13 | Telecom article number | **Closed**: art. 7.2ab Telecommunicatiewet (continuation, information one month before the end, yearly tariff advice); art. 7.2a one month's notice `[V]` | process-and-deadlines.md §4 |
| 14 | Bank CSV and MT940 layouts | **Partly closed**: ING structured MT940 from ING's own spec; ABN AMRO TAB and `/TRTP/` from an open parser; Rabobank MT940 ended 15 November 2026; CSV columns `[V]` **open on purpose** until synthetic files are checked | banking-formats.md |
| 15 | 30 % ruling holders and partial non-resident status 2025-2026 | **Closed**: yes, through the 2026 return, for rulings used **before 2024** (the roadmap says "before 2023") | tax-parameters.md §7 |
| 16 | M-form due date and requirements | **Partly closed**: the date in the letter (2025: 1 May - 1 July 2026), three-year assessment term, no part-year partner choice in a migration year; box 3 in a migration year **open** `[V]` | process-and-deadlines.md §1 |
| 17 | Annual statements stating the 1 January value | **Partly closed**: Rabobank and ABN AMRO; ING and brokers **open** `[V]` | banking-formats.md §4 |
| 18 | Reisaftrek OV distance table | **Closed**: full tables 2025-2027 (one suspicious cell per year in 2026 and 2027 `[V]`) | params/*.yaml |
| 19 | Belastingdienst worked examples as tax cases | **Done for box 3** (11 official cases 2025-2027) plus the ADR 0006 §8 case; credits and other allocable items have no complete official examples **open** | tax-cases.md |

Open items of the research map's §16 not on the NL-R list and not researched here: eigen risico 2027, WWR 2029
parameters, rent increase frequency details and 2027 social rent (beyond the notice rule), energy complaint terms,
Enable Banking coverage of bunq, Knab and Revolut.

## Second read (review of 2026-12-25)

A reviewer other than the author re-read these at the URLs named in the files on 2026-12-25 and found them as
written. This is a list of candidates for the maintainer's sign-off, not a sign-off: every value stays
`verified: false` until the second review is recorded in the pull request (ADR 0004 §10).

- Gelijkstelling decree Stcrt. 2025, 24713: the five days 2026-2028 (official).
- BFB, Stcrt. 2023, 31898, § 15 (1): the Atw does not apply to the filing term; "voor 1 mei" means 30 April even
  on a Sunday or holiday (official).
- Box 3 pages 2025, 2026, 2027: rates and their state, allowances, debt thresholds, the 36 % rate, the rounding
  sentence of 2027, and every figure of the transcribed examples (official). The 2025 page still says
  "voorlopige" in its step 1 while printing the final rates; the 2027 example 5 uses 1.278 % and a 400 exemption.
- Stcrt. 2026, 3708 via the 2025 page and SRA: 2025 bank 1.37 % (was 1.44 %), debts 2.70 % (was 2.61 %).
- Fiscale informatie 2027, Heffingskortingen: AHK on the verzamelinkomen, the AK table (the third band prints
  5,500; 5,400 kept for continuity), IACK maximum 2,927 reached at 31,891 as printed, ouderenkorting.
- Fiscale informatie 2027, Belastingberekening: box 1 brackets and AOW variants, box 2 23.5 % / 29 % at 68,843,
  and the savings-base typo of its box 3 example.
- Fiscale informatie 2026, Fiscaal partnerschap: the cohabitant criteria (joint own home both live in), own-home
  items divisible without a condition, the 76,958 and 118,714 thresholds.
- Expat ruling page and Ondernemersplein: partial non-resident status through the 2026 return for rulings used
  before 2024; 2027: 27 %, 30 % kept for rulings used before 2024, norms 49,262 / 53,887 and 37,446 / 40,961.
- Heffingskortingen laten uitbetalen: payout only for partners born before 1963; maxima 3,115 (2026), 3,164 (2027).
- Rijksoverheid, wettelijke rente: 4 % / 5 % from 2027; commercial 10.4 % / 10.9 % from 2027; credit cap 12 % → 13 %.
- Rijksoverheid, officiële feestdagen: the 2026 and 2027 dates.
- Law texts through maxius.nl only (wetten.overheid.nl refused automated reads again): Atw art. 3 and 4, Wet IB
  art. 2.17 (version of 21 February 2026), BW art. 7:252. They stay `secondary` until read at the official URL.

Corrections made in that review: the work flags of the holidays were described inverted in
process-and-deadlines.md §2 (the catalogue was right: `work: true` is a day off, ADR 0005 §1); art. 3 (1) Atw
names the day the King's birthday is celebrated, not "de koningsdag", and the 26 April rule is a royal decree, not a
"Wet viering Koningsdag"; art. 2.17 (7) keeps the part-year choice for a partner who is a qualifying non-resident
taxpayer (art. 7.8); study costs are a remaining transitional deduction in 2026, not a leftover; the late rent
proposal's statutory consequence is art. 7:252 (4) BW, the moved effective date is Huurcommissie policy.

## Corrections to the R2/R3 design that follow from this research

These touch files NL-R does not own; they are listed for the integrator and the owners of ADR 0005, ADR 0006 and the
roadmap.

1. **ADR 0006 §8.7**: drop the own-home allocation constraint ("only between co-owners who both live there"); no
   such condition exists for fiscal partners (fiscal-partners.md §2). Answers half of owner question 13.
2. **ADR 0006 §8.7**: the AHK phase-out base is the verzamelinkomen (boxes 1-3 after personal deductions), so box 3
   and personal-deduction allocations move AHK between partners; the optimiser's breakpoints are measured on the
   verzamelinkomen. Answers the other half of owner question 13.
3. **ADR 0006 §8.5**: without a chosen ratio the law splits allocable items 50/50 (art. 2.17 (3)); `nl:declared`
   is "as filed", and the default when nothing is filed is `nl:even`, not legal ownership.
4. **ADR 0006 §8.10** and roadmap NL-R: the filing deadline does not roll; "before 1 May" means 30 April (BFB § 15.1).
5. **ADR 0006 §8.12** and roadmap NL-R item: the partial non-resident option is for rulings used **before 2024**
   (not 2023), for the 2025 and 2026 returns.
6. **ADR 0005 §4**: Good Friday is equated by art. 3 (2) Atw; the Atw does not apply to the filing term of a tax
   return or to terms over three months (e.g. the four-month Huurcommissie term), nor to terms counted backwards.
   The tax objection term starts the day after the date on the assessment (art. 22j AWR), not after notification.
7. **ADR 0006 §8.3-8.4**: with the official rounding the example's box 3 benefit is 4,158 and the tax 1,496 (not
   4,159 and 1,497); the conclusions stand.
