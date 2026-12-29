# Process, deadlines, holidays and contract terms

Research notes of NL-R (2026-12-25) for NL-0 (region NL, ADR 0005 §4; contract rules; task templates) and NL-1
(deadlines, ADR 0006 §8.10). Evidence legend: [README.md](README.md). Catalogue drafts built from these notes:
`packs/nl/data/holidays/nl.yaml`, `packs/nl/data/contract_rules/consumer.yaml`, `packs/nl/data/legal/*.yaml`,
`packs/nl/data/tasks/yearly.yaml`.

## 1. Income tax return: filing, extension, interest

### Does the 1 May 2027 deadline roll? — **Closed: no.**

1 May 2027 is a Saturday. The deadline does not move, and it is not 1 May at all in practice: the return is due
**before** 1 May, so the last day is Friday 30 April 2027.

- Besluit Fiscaal Bestuursrecht (BFB) of 21 November 2023, Stcrt. 2023, 31898, § 15 (art. 9 AWR), paragraph 1:
  "Op de door de inspecteur gestelde termijn voor het doen van aangifte is de Algemene termijnenwet niet van
  toepassing." The same paragraph gives the example: due before 1 May means filed by 30 April at the latest, even
  when that is a Sunday or a holiday. <https://zoek.officielebekendmakingen.nl/stcrt-2023-31898.html>, read
  2026-12-25, `official`. The 2021 BFB (Stcrt. 2021, 44622) had the same text; parts of the BFB were amended in 2025
  (Stcrt. 2025, 7809), § 15 not checked in that amendment. `[V]`
- The Belastingdienst: "Uw aangifte moet vóór de datum die in uw aangiftebrief staat binnen zijn ... Meestal is dat
  1 mei." The date in the person's own invitation letter governs. (Belastingdienst, "Wanneer moet mijn aangifte
  inkomstenbelasting binnen zijn?", search snippet 2026-12-25, `secondary`.)
- Filing opens on 1 March (research map, `secondary`); the 2026 return will open 1 March 2027 `[V]` (not yet
  announced on the pages read).

For the pack: the filing deadline is **not** a statutory term in the sense of the Atw, so the region's `Roll` must
not be applied to it. The task "file the return" is due on 30 April (the day before the date in the letter), as a
plain date.

### Extension

Request before 1 May; granted until **1 September** of the same year; belastingrente usually still runs. Online in
Mijn Belastingdienst (only with an aangiftebrief), by phone or by form. (Belastingdienst, "Uitstel aanvragen voor de
belastingaangifte 2025", <https://www.belastingdienst.nl/wps/wcm/connect/nl/belastingaangifte/content/ik-moet-aangifte-doen-maar-ik-wil-graag-uitstel-kan-dat>,
read 2026-12-25, `official`.)

### Belastingrente (interest on tax)

- 2026: 5 % for income tax (`secondary`, research map). 2027: expected **5.5 %** (ECB main refinancing rate of
  16 September 2026, 2.65 %, plus 3 points, rounded to half points; SRA "Hogere belastingrente in 2027", November
  2026, `secondary`; not yet announced by the Belastingdienst when read). `[V]`
- For tax year Y the interest runs from 1 July of Y+1 (BDO, `secondary`). An `info` line from 1 July, as ADR 0006
  §8.10 has it. The exact start and end rules (no interest if the assessment follows a return filed before 1 May
  and does not deviate; until six weeks after the date of the assessment) were not re-read. `[V]`

### M-form (migration year) — **partly closed**

- The year of immigration or emigration is filed on the M form, online in Mijn Belastingdienst or on paper
  (Belastingdienst, "Aangifte doen over het jaar van emigratie of immigratie",
  <https://www.belastingdienst.nl/wps/wcm/connect/nl/buitenland/content/deels-niet-in-nederland-wonen-m-aangifte-doen>,
  read 2026-12-25, `official`). The Belastingdienst has **three years** to issue the final assessment (for 2025: by
  31 December 2028), plus the length of any extension (same page).
- **Due date:** the date in the aangiftebrief. For the 2025 M return the filing period was **1 May to 1 July 2026**;
  the M form opened two months later than the ordinary return (taxlive, 17 February 2026, `secondary`). For 2026
  (filed in 2027) nothing is announced yet; NL-1 uses "1 July, or the date in the letter" and marks it `[V]`.
- **What it requires** (from the pages read): the dates of arrival or departure, worldwide income for the resident
  period, Dutch income for the non-resident period; box 3 in the migration year: the official pages only say that
  "in some situations the value on the reference date is computed time-proportionally" (fisin2026, "Bezittingen en
  schulden box 3"). How the allowance and the reference date work in a migration year was **not** found on an
  official page. `[V]` — this is T10 territory anyway (ADR 0006 §8.12).
- Fiscal partners in a migration year: the part-year partner choice is excluded when one of them is not resident
  for the whole year because of emigration or immigration **and is not a qualifying non-resident taxpayer**
  (kwalificerende buitenlandse belastingplichtige, art. 7.8 Wet IB 2001) (art. 2.17 (7)); allocation still works
  when both are resident for the same period (art. 2.17 (8)). See [fiscal-partners.md](fiscal-partners.md) §1.

### Provisional assessment, objection, reassessment

- Objection (bezwaar) against an assessment: **six weeks** (art. 6:7 Awb), starting the **day after the date on the
  assessment** (dagtekening) by art. 22j AWR, which departs from art. 6:8 Awb (start after notification); when the
  assessment is delivered after its date, the term starts at the later notification (commentary and case law,
  `secondary`). For the region port: `Served(issued) = issued` (the dagtekening), `Appeal(nl:bezwaar)` = six weeks
  from the next day, rolled by the Atw (a six-week term is under twelve weeks, so the Atw applies).
- Reassessment (navordering): five years after the tax debt arose, twelve years for undertaxed foreign assets or
  income (art. 16 (3) and (4) AWR; research map, `official`, not re-read).
- The provisional assessment: monthly instalments within the year; research map §1.9, not re-read.

## 2. Algemene termijnenwet (Atw) and the holidays

Text read through the mirror maxius.nl (version in force since 10 October 2010; the official text is
<https://wetten.overheid.nl/BWBR0002448/>), `secondary` for the transcription:

- **Art. 1 (1):** a term set by law that ends on a Saturday, Sunday or general holiday runs until the end of the next
  day that is none of these. **Art. 1 (2):** not for terms counted backwards from a time or event.
- **Art. 2:** a term of at least three days is extended where needed so that it contains at least two days that are
  not a Saturday, Sunday or general holiday.
- **Art. 3 (1):** general holidays are New Year's Day, Easter Monday, Whit Monday, both Christmas days, Ascension
  Day, the day on which the King's birthday is celebrated ("de dag waarop de verjaardag van de Koning wordt
  gevierd", not a fixed date) and **5 May**. **Art. 3 (2):** Good Friday counts as one ("wordt de Goede Vrijdag met
  de in het vorige lid genoemde dagen gelijkgesteld"). **Art. 3 (3):** the government may equate further days by
  decree, published in the Staatscourant.
- **Art. 4:** the Atw does not apply to terms expressed in hours, in more than 90 days, more than twelve weeks,
  more than three months, or in one or more years; to terms on the publication or entry into force of laws; to
  deprivation of liberty.
- **Art. 5:** terms set in an order in council (AMvB) follow articles 1-4 unless the order says otherwise.
- Rijksoverheid adds that the Atw does not apply to taxes payable on declaration (afdrachtbelastingen)
  (<https://www.rijksoverheid.nl/vraag-en-antwoord/bescherming-van-consumenten/zijn-feestdagen-van-invloed-op-een-termijn-waarbinnen-ik-moet-reageren-of-betalen>,
  read 2026-12-25, `official`); the provision itself is in the tax laws, not the Atw. `[V]` the article.

**Gelijkstelling days 2026-2028.** Besluit van 1 juli 2025, nr. 2025001422 (Ministry of Justice and Security),
Stcrt. 2025, 24713 of 21 July 2025, on art. 3 (3) Atw: **2 January 2026, 15 May 2026, 7 May 2027, 28 April 2028 and
26 May 2028** count as general holidays for the Atw (<https://zoek.officielebekendmakingen.nl/stcrt-2025-24713.html>,
read 2026-12-25, `official`). Each is a bridge day (a Friday after a holiday, or the Friday after King's Day 2028).
Effect by art. 1 Atw: a statutory term ending on Friday 15 May 2026 runs to Monday 18 May 2026 (a Staatscourant
publication of 2026 states the same, seen only as a search snippet).

**Days off.** No Dutch law makes any of these days a day off; the collective agreement or the employment contract
decides (Rijksoverheid, "Officiële feestdagen",
<https://www.rijksoverheid.nl/vraag-en-antwoord/arbeidsovereenkomst-en-cao/officiele-feestdagen>, read 2026-12-25,
`official`; it lists the 2026 and 2027 dates, which the catalogue reproduces). Which days are "commonly off" is
therefore a convention of the pack, `verified: false` on purpose. The flag `work` means "a day off" (ADR 0005 §1,
`Holiday.Work`; ADR 0005 §4): New Year, Easter Monday, King's Day, Ascension, Whit Monday and both Christmas days are
`work: true` (commonly off); Good Friday and 5 May are `work: false` (commonly worked), except 5 May in lustrum years
(2025, 2030, ...), when many agreements give it off and the catalogue sets `work: true` (background knowledge `[V]`).
The equated days of the decree above are `work: false`, `deadline: true`.

**King's Day:** 27 April, or 26 April when the 27th is a Sunday (2014 and 2025 were such years). The rule is set by
royal decree (news sources date it to 1980), not by a law; the decree itself was not read on an official page
(`secondary` `[V]`).

**Deadline days 2025-2028** (expanded from `packs/nl/data/holidays/nl.yaml`; 2026 and 2027 equal the Rijksoverheid
list plus the decreed days):

| Year | Atw holidays and equated days (weekdays only matter) |
|---|---|
| 2025 | Wed 1 Jan, Fri 18 Apr (Good Friday), Mon 21 Apr, Sat 26 Apr (King's Day, 27th a Sunday), Mon 5 May, Thu 29 May, Mon 9 Jun, Thu 25 Dec, Fri 26 Dec |
| 2026 | Thu 1 Jan, **Fri 2 Jan**, Fri 3 Apr, Mon 6 Apr, Mon 27 Apr, Tue 5 May, Thu 14 May, **Fri 15 May**, Mon 25 May, Fri 25 Dec, Sat 26 Dec |
| 2027 | Fri 1 Jan, Fri 26 Mar, Mon 29 Mar, Tue 27 Apr, Wed 5 May, Thu 6 May, **Fri 7 May**, Mon 17 May, Sat 25 Dec, Sun 26 Dec |
| 2028 | Sat 1 Jan, Fri 14 Apr, Mon 17 Apr, Thu 27 Apr, **Fri 28 Apr**, Fri 5 May, Thu 25 May, **Fri 26 May**, Mon 5 Jun, Mon 25 Dec, Tue 26 Dec |

**Deadline vectors for NL-0** (computed by NL-R from the rules above, source kind `own`; NL-0 should add official
examples where it finds them, such as the house-purchase cooling-off examples the Rijksoverheid page mentions):

| Case | Start | Rule | Ends | Rolled to |
|---|---|---|---|---|
| Objection, decision dated Thu 2 Apr 2026 | Fri 3 Apr 2026 | six weeks (Awb 6:7, AWR 22j) | Thu 14 May (Ascension) | **Mon 18 May 2026** (15 May equated, then a weekend) |
| Objection, decision dated Wed 24 Mar 2027 | Thu 25 Mar 2027 | six weeks | Wed 5 May (5 May) | **Mon 10 May 2027** (6 May Ascension, 7 May equated, weekend) |
| Objection, decision dated Thu 16 Mar 2028 | Fri 17 Mar 2028 | six weeks | Thu 27 Apr (King's Day) | **Mon 1 May 2028** (28 Apr equated, weekend) |
| Objection, decision dated Thu 12 Nov 2026 | Fri 13 Nov 2026 | six weeks | Thu 24 Dec 2026 | Thu 24 Dec 2026 (no roll; Christmas Eve is no holiday) |
| A three-day statutory term | Sat 25 Apr 2026 | three days, art. 2 Atw | Mon 27 Apr (King's Day) | **Wed 29 Apr 2026** (needs two working days: 28 and 29 Apr) |
| Filing the 2026 return | — | "before 1 May", Atw not applicable | Fri 30 Apr 2027 | no roll |
| Huurcommissie request, mid-rent increase on 1 Jul 2026 | 1 Jul 2026 | four months, art. 7:248 (4) BW | end of 1 Nov 2026 (a Sunday) | no roll (over three months, art. 4 Atw) |

**Month arithmetic:** a month term ends on the same day number of the end month; the Huurcommissie applies it as
"the day with the same number as the start date, four months later" (Huurcommissie beleidsboek, January 2026, §5.1.4,
`official`). The rule for a missing day (31 → 30) was not found on an official page. `[V]`

## 3. Rent: notice and procedure terms (for NL-2)

Huurcommissie, "Beleidsboek huurverhoging en inkomensafhankelijke huurverlaging", January 2026
(<https://www.huurcommissie.nl/site/binaries/site-content/collections/documents/2026/01/01/beleidsboek-huurverhoging-en-huurverlaging/beleidsboek-huurverhoging-en-huurverlaging-januari-2026.pdf>,
read 2026-12-25, `official`):

- **Social rent: the landlord's written proposal must be made at least two months before the proposed effective
  date (art. 7:252 (1) BW).** It must state the current base rent, the change (percentage or amount), the new rent,
  the effective date and how to object (art. 7:252 (2) BW). A proposal sent too late is not void: the Huurcommissie
  moves the effective date to the first of the month two months after the proposal (beleidsboek, its policy). The
  statutory consequence is art. 7:252 (4) BW: an increase agreed on a proposal that misses the two months (or the
  items b, d or e of lid 2) leaves the old rent due, unless the tenant was not disadvantaged by the omission (law text
  read through maxius.nl, `secondary`).
- Social rent, objection: the tenant objects in writing before the effective date; the landlord must then bring the
  case to the Huurcommissie within six weeks after the effective date. A tenant who neither objects nor pays, after a
  registered reminder sent by the landlord within three months, has four months after the effective date.
- **Mid-rent and free sector:** an increase only by an indexation clause in the contract (huurverhogingsbeding),
  **once per twelve months**, at most the statutory maximum (art. 10 (3) and (4) Uitvoeringswet huurprijzen
  woonruimte); the tenant may ask the Huurcommissie within **four months** after the effective date (art. 7:248 (4)
  BW). The Huurcommissie notes that the Atw does not apply to this four-month term (more than three months).
- The 2026 and 2027 maximum increases and segment bounds are in the research map §5.1 with official sources (not
  re-read in NL-R).

## 4. Telecom subscriptions: article numbers — **Closed**

- **Art. 7.2ab Telecommunicatiewet** (implementing art. 105 of the European Electronic Communications Code):
  lid 1: after the initial term a contract may continue tacitly only as one that can be cancelled free of charge
  every month; lid 2: the provider informs the end user about the end of the initial term, the free cancellation and
  its cheapest tariffs, on a durable medium, **at least one month before the initial term ends**; lid 3: at least
  once a year information about the cheapest tariffs. Source: ACM, "Beleidsregel informatieverplichtingen einde
  contract en voordeligste tarieven", consultation version of 16 September 2026, ACM/INT/999322
  (<https://www.acm.nl/system/files/documents/acm-beleidsregel-informatieverplichtingen-einde-contract-en-voordeligste-tarieven.pdf>,
  read 2026-12-25, `official`). The draft rule would require the message between three months and one month before
  the end of the initial term (`proposal`).
- **Art. 7.2a Telecommunicatiewet**: one month's notice for consumer contracts of indefinite duration and for
  tacitly extended ones (in force since 1 July 2009; ACM and parliamentary papers, `secondary`). The ACM business page
  still cites 7.2 and 7.2a; whether 7.2a was renumbered or narrowed when 7.2ab was added is not checked. `[V]`
- The maximum initial term of 24 months (art. 105 (1) EECC) and its Dutch article were not checked. `[V]`
- The research map's "7.2ab [V numbering]" is therefore confirmed as the end-of-term information duty.

## 5. Consumer contracts in general (Wet van Dam)

Not re-read in NL-R; the research map §9.1 cites art. 6:236 sub j BW (official) for "after the first term only
indefinite continuation with at most one month's notice", and sub p, q, s for newspapers and magazines. The
catalogue draft carries these with `checked: 2026-12-24` (the research map's date) and `verified: false`. The
statutory maximum of a first term was not found (none, per the research map). `[V]`

## 6. Statutory interest (for NL-2 dunning)

Rijksoverheid, "Hoogte wettelijke rente" (<https://www.rijksoverheid.nl/vraag-en-antwoord/schulden/hoogte-wettelijke-rente>,
read 2026-12-25, `official`):

| From | Non-commercial (art. 6:119 BW) | Commercial (art. 6:119a BW) |
|---|---|---|
| 2026-01-01 | 4 % | — |
| 2026-07-01 | — | 10.4 % |
| 2027-01-01 | **5 %** | **10.9 %** |

The article numbers come from the research map (the page does not cite them). The maximum credit charge rises from
12 % to 13 % on 1 January 2027 (same page). The WIK collection-cost scale is in the research map §9.2 (official,
not re-read) and in `packs/nl/data/legal/dunning.yaml`.
