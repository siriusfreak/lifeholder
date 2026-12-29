# Fiscal partners, allocation and the general tax credit

Research notes of NL-R (2026-12-25) for NL-1 (ADR 0006 §8) and owner question 13 of the roadmap. Evidence
legend and conventions: [README.md](README.md). Nothing here is `verified: true`; every value needs the second review
of ADR 0004 §10.

## 1. What fiscal partners may allocate (art. 2.17 Wet IB 2001)

**Closed.** Two sources agree:

- the law, art. 2.17, version in force from 21 February 2026, read through the mirror
  <https://maxius.nl/wet-inkomstenbelasting-2001/artikel2.17> (wetten.overheid.nl refused automated reads; the
  official text is <https://wetten.overheid.nl/BWBR0011353/>) — evidence `secondary` for the transcription,
  `official` once a reviewer reads it on wetten.overheid.nl;
- the Belastingdienst, Fiscale informatie 2026, "Fiscaal partnerschap"
  (<https://www.belastingdienst.nl/wps/wcm/connect/fisin/fisin2026/fiscaal_partnerschap>, read 2026-12-25) —
  `official`.

What the law says, by paragraph:

| Lid | Rule | Consequence for the pack |
|---|---|---|
| 1 | Income items count for the person who enjoys them or bears them; box 3 base items for the owner. | Wages, pensions, profit, received alimony are never allocable. |
| 2 | The **common income items**, the **joint box 3 savings-and-investments base** and the **withheld Dutch dividend tax** are allocated in the ratio the partners choose each year in the return; the green-investment credit follows that ratio (with a zero joint base: to the partner with the higher verzamelinkomen, equal: the older one). | Allocation vector of ADR 0006 §8 = these items. |
| 3 | **Without a chosen ratio every allocable item counts half for each partner.** | The statutory default is 50/50, not legal ownership. See §5. |
| 4 | The partners may change the ratio together until the assessments are final (onherroepelijk). | `ALLOC01` may also apply to filed years whose assessment is not final. |
| 5 | When the partner is the same for the **whole year**, the common income items are: (a) taxable income from the own home, (b) box 2 income before personal deductions, (c) the personal deductions (persoonsgebonden aftrek). | No condition on ownership or on living in the home. |
| 6 | A negative personal deduction follows the partner it was attributed to. | Edge case; not in the MVP. |
| 7 | A partner for part of the year counts as partner for the whole year if both choose so (in the return or a provisional-refund request) — **not** when one of them is not resident for the whole year because of emigration or immigration **and is not a qualifying non-resident taxpayer** ("en geen kwalificerende buitenlandse belastingplichtige is als bedoeld in artikel 7.8"). | The migration year of an expat household cannot use the part-year choice, unless the partner who was abroad qualifies under art. 7.8 for the non-resident part (rare for a newcomer; `[V]` the art. 7.8 test before NL-1 relies on it). |
| 8 | Paragraphs 2-4 also apply when both partners are resident only for the same period that starts and ends at the same time; for box 3 they then count as partners for the whole year. | A couple that moves in together on the same date can still allocate. |
| 9 | When a changed ratio would lower a final assessment, the inspector decides within six weeks. | — |

The Belastingdienst list (fisin2026) names the same items in practical terms: the balance of own-home income and
deductions; the deduction for no or a small own-home debt (Hillen); box 2 income; the joint box 3 base (above twice
the allowance, 118,714 in 2026), otherwise the joint rendementsgrondslag (between 76,958 and 118,714) or the
green-investment exemption (up to 76,958); paid partner alimony and other maintenance obligations; specific medical
costs; costs of temporary home care of seriously disabled children or siblings aged 21 or more; gifts; the
carry-forward of earlier personal deductions; withheld dividend tax. It also lists study costs "als uw
prestatiebeurs niet werd omgezet in een gift". That is not a leftover: the general study-costs deduction is gone,
but a transitional deduction remains in 2026 for people whose prestatiebeurs for the study years 2010/2011 to
2014/2015 became a definitive loan in that year (Fiscale informatie 2026, "Aftrek studiekosten",
<https://www.belastingdienst.nl/wps/wcm/connect/fisin/fisin2026/aftrek_studiekosten>, read 2026-12-25 in review,
`official`). It is a personal deduction and therefore allocable; the MVP may leave it out. `[V]` the 2025 and 2027
pages.

The thresholds between the three box 3 variants (76,958 and 118,714) are the page's figures for 2026; 76,958 is also
the 2026 asset limit of the rent allowance with a partner. NL-1 should read the 2025 and 2027 pages for the matching
bounds before implementing the switch. `[V]`

**Data for NL-1:** the list above becomes the allocable-item list of the NL catalogue (`nl:alloc.own_home`,
`nl:alloc.hillen`, `nl:alloc.box2`, `nl:alloc.box3`, `nl:alloc.pga` with its sub-items, `nl:alloc.dividend_tax`),
each with the law reference `art. 2.17 lid 2/5 Wet IB 2001`.

## 2. The own-home allocation condition (ADR 0006 §8.7, owner question 13a)

**Closed: there is no ownership or residence condition on allocating own-home items between fiscal partners.**

The research map (nl-research §1.3) said "own-home split requires co-ownership and both living in it" and cited an
official page. The fisin2026 page shows where that sentence comes from: "U bent samen eigenaar van een eigen woning,
waarin u beiden woont" is one of the **conditions under which unmarried cohabitants become fiscal partners**, not a
condition of the allocation. The allocation section of the same page and art. 2.17 (2), (5) set no such condition;
the only conditions are being fiscal partners for the whole year (or the part-year choice of lid 7) and the item
being an own home of the partners in the sense of the own-home rules.

What this changes:

- ADR 0006 §8.7 can drop the "own home only between co-owners who both live there" parameter. If NL-1 keeps it for
  safety, its value is `false` (no condition), with this note as the source.
- Non-partner co-owners are not fiscal partners and do not allocate at all; each declares their own share.

## 3. The phase-out base of the general tax credit (owner question 13b)

**Closed: since 2025 the general tax credit (AHK) phases out over the verzamelinkomen** — the sum of the taxable
income of boxes 1, 2 and 3, i.e. after the personal deductions.

- Belastingdienst, Fiscale informatie 2025, 2026 and 2027, "Heffingskortingen": the tables are in "verzamelinkomen"
  (read 2026-12-25, `official`).
- Secondary confirmation that this is a 2025 change and that only the AHK (and the elderly credit) use the
  verzamelinkomen, the other credits box 1 alone: AFAS help, taxlive "Belastingdruk in box 3 neemt toe door afbouw
  heffingskortingen" (`secondary`); one source puts the marginal effect at about 64 euros less credit per 1,000 euros
  of extra box 3 income in 2026 (6.398 %).

Consequences for NL-1:

- Each partner's AHK depends on **their** verzamelinkomen, so the allocation of box 3, box 2 and the personal
  deductions moves AHK between partners. The breakpoints of ADR 0006 §8.6 therefore include the AHK phase-out start
  and end measured on the verzamelinkomen, not on box 1 income.
- The arbeidskorting and the IACK use the arbeidsinkomen (work income) and are unaffected by the allocation.
- The aftrekbeperking (deductions at most at the bracket-2 rate) applies to box 1 deductions in the top bracket,
  so allocating personal deductions also moves income between brackets. The order in which personal deductions are
  set off against the boxes (background knowledge: box 1, then box 3, then box 2) was not re-read. `[V]`

## 4. Payout of the general tax credit to a non-earning partner

- **2026 and 2027: unchanged.** The lower-earning fiscal partner born before 1963 gets unused credits paid out, up to
  the full AHK (3,115 in 2026, 3,164 in 2027) and never more than the other partner's tax and premiums. Born in 1963
  or later: no payout. (Belastingdienst, "Heffingskortingen laten uitbetalen", read 2026-12-25, `official`.)
- **From 2028, intended:** a partial payout to a lower-earning partner born on or after 1 January 1963 comes back,
  limited and temporary, by an amendment to the Belastingplan 2025, in force on a date set by royal decree (intended
  1 January 2028). Reported conditions: the partner cannot use at least 55 % of the AHK, is at least 21, and the
  joint verzamelinkomen is below about 48,500 (estimate for 2028); the higher earner owes enough tax. (Rendement,
  "Oplossing voor eenverdieners in de maak", 17 September 2024; parliamentary papers 36 602; `secondary`.) `[V]`
  whether the royal decree has been made, and the final amounts, before 2028 parameters are written.
- For the expat profile of ADR 0006 §8 the payout plays no role in 2025-2027 (partner B is born after 1963), and
  the 2028 rule would not apply either because the joint income is far above the limit.

## 5. The worked example of ADR 0006 §8 with official 2026 values

The figures of ADR 0006 §8.3-8.4 hold with the official 2026 parameters (params/tax-2026.yaml). With the
Belastingdienst's rounding (share truncated to two decimals of a percent, benefit and tax rounded down to whole
euros) two numbers move by one euro:

| Step | ADR 0006 §8 | Official rounding |
|---|---|---|
| Deemed return 150,000 × 1.28 % + 100,000 × 6.00 % | 7,920 | 7,920 |
| Joint savings base 250,000 − 2 × 59,357 | 131,286 | 131,286 |
| Benefit, all with A (share 52.51 %) | 4,159 | 4,158 |
| Box 3 tax at 36 % | 1,497 | 1,496 |
| B's AHK (verzamelinkomen well below 29,736) | 3,115 | 3,115 |
| Tax share of B's AHK: 8.10 / 35.75 × 3,115 | about 706 | 705.78 |
| Minimum share of the box 3 base for B | about 47 % | 47.2 % |
| 50/50: benefit each (share 26.25 %), tax each | — | 2,079; 748 |
| A's arbeidskorting 5,685 − 6.51 % × (90,000 − 45,592) | 2,794 | 2,794 |

Three corrections to the reasoning of §8:

1. **The default is 50/50, not legal ownership** (art. 2.17 (3)). Without a choice in the return the law splits
   every allocable item half and half — which in this example already uses B's credit fully. The variant called
   `nl:declared` should be "as filed (or as pre-filled)", and the optimiser's baseline for `ALLOC01` should be the
   filed choice, falling back to 50/50 when none is recorded. The pre-filled return of Mijn Belastingdienst proposes
   an allocation; how it does so is not documented on the pages read. `[V]`
2. B's AHK is not affected by the allocation in this example (B's verzamelinkomen stays near 2,079), but A's would
   be if A were below 78,426: §3 above.
3. If A used the expat ruling before 2024 and opts for partial non-resident status in 2025 or 2026, A's box 3
   assets are taxed as a non-resident's (Dutch real estate only), so the example's box 3 tax changes. The
   Kennisgroep standpoint of 17 October 2025 on allocating common items to a partially non-resident partner is not
   applied up to tax year 2026 (taxlive, 24 November 2025, `secondary`); what it would mean for the optimiser is
   open. `[V]` From 2027 the option is gone for everyone (Belastingdienst expat-ruling page).

The example therefore stays a valid first case (cases/2026/adr-0006-expat-partners.yaml), with `source: own`
because it is our own construction over official parameters.

## 6. Who are fiscal partners (for the unit policy)

Belastingdienst, Fiscale informatie 2026, "Fiscaal partnerschap" (`official`):

- married, or registered partners (the research map adds that it ends when a divorce or separation request is
  filed; the exact end rule was not re-read `[V]`);
- unmarried adults registered at the same address in the BRP who meet **at least one** of: a notarial cohabitation
  agreement; a child together; one has recognised the other's child; registered as pension partners with a pension
  fund (being listed with the employer is not enough); **joint owners of an own home in which both live**; a minor
  child of one of them registered at the same address (exceptions apply); fiscal partners in the previous year;
- a person living with their own child or parent qualifies only if both were 27 or older on 31 December of the
  previous year;
- several fiscal partners in one year are possible in sequence; with one of them the partners may choose to count
  as partners for the whole year (not in a migration year unless the partner abroad qualifies under art. 7.8,
  art. 2.17 (7)).

## 7. Sources read

| Source | URL | Read | Evidence |
|---|---|---|---|
| Wet IB 2001 art. 2.17 (mirror) | <https://maxius.nl/wet-inkomstenbelasting-2001/artikel2.17> | 2026-12-25 | secondary (law text) |
| Fiscale informatie 2026, Fiscaal partnerschap | <https://www.belastingdienst.nl/wps/wcm/connect/fisin/fisin2026/fiscaal_partnerschap> | 2026-12-25 | official |
| Fiscale informatie 2025/2026/2027, Heffingskortingen | <https://www.belastingdienst.nl/wps/wcm/connect/fisin/fisin2026/heffingskortingen> (and fisin2025, fisin2027) | 2026-12-25 | official |
| Heffingskortingen laten uitbetalen | <https://www.belastingdienst.nl/wps/wcm/connect/nl/aftrek-en-kortingen/content/heffingskortingen-laten-uitbetalen> | 2026-12-25 | official |
| Rendement, Oplossing voor eenverdieners in de maak | <https://www.rendement.nl/inkomstenbelasting/nieuws/oplossing-voor-eenverdieners-in-de-maak.html> | 2026-12-25 | secondary |
| taxlive, Belastingdienst komt terug op standpunt toerekening inkomensbestanddelen partieel buitenlandse belastingplichtigen | <https://www.taxlive.nl/nl/documenten/vn-vandaag/belastingdienst-komt-terug-op-standpunt-toerekening-inkomensbestanddelen-partieel-buitenlandse-belastingplichtigen/> | 2026-12-25 | secondary |
| Expat ruling and partial non-resident status | <https://www.belastingdienst.nl/wps/wcm/connect/nl/buitenland/content/ik-kom-in-nederland-werken-30-procent-regeling-aanvragen> | 2026-12-25 | official |
