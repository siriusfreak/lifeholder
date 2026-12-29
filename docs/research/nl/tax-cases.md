# Belastingdienst worked examples as tax cases

Research notes of NL-R (2026-12-25) for the case suite of ADR 0006 §10 ("at least one official or published
example per supported year"; NL-1: "the §8 example plus one Belastingdienst example per box, credit and allocable
item"). The drafts are in [cases/](cases/); each names its source, has `verified: false` and a tolerance in euros
where the Belastingdienst's own rounding is inconsistent.

## 1. What is there

| Year | Case | Source | What it covers |
|---|---|---|---|
| 2025 | [box3-savings-single](cases/2025/box3-savings-single.yaml) | Box 3 2025 page | bank only, no partner, final 2025 rate |
| 2026 | [box3-savings-single](cases/2026/box3-savings-single.yaml) | Box 3 2026 page, example 1 | bank only, no partner |
| 2026 | [box3-savings-partners](cases/2026/box3-savings-partners.yaml) | example 2 | bank only, fiscal partners, 50/50 |
| 2026 | [box3-mixed-single](cases/2026/box3-mixed-single.yaml) | example 3 | bank, investments, second home, mortgage debt, threshold |
| 2026 | [box3-mixed-partners](cases/2026/box3-mixed-partners.yaml) | example 4 | the same for fiscal partners, joint threshold |
| 2026 | [box3-second-home-single](cases/2026/box3-second-home-single.yaml) | Fiscale informatie 2026, Belastingberekening | large balances, rounding differences |
| 2026 | [adr-0006-expat-partners](cases/2026/adr-0006-expat-partners.yaml) | own (ADR 0006 §8 over official parameters) | box 1 bracket sum, AK, AHK tax share, verzamelinkomen, allocation variants |
| 2027 | [box3-savings-single](cases/2027/box3-savings-single.yaml) | Box 3 2027 page, example 1 | bank only |
| 2027 | [box3-savings-partners](cases/2027/box3-savings-partners.yaml) | example 2 | fiscal partners |
| 2027 | [box3-mixed-single](cases/2027/box3-mixed-single.yaml) | example 3 | mixed assets and debt |
| 2027 | [box3-mixed-partners](cases/2027/box3-mixed-partners.yaml) | example 4 | mixed, fiscal partners |
| 2027 | [box3-second-home-single](cases/2027/box3-second-home-single.yaml) | Fiscale informatie 2027, Belastingberekening | corrected typo in the savings base |

Sources: <https://www.belastingdienst.nl/wps/wcm/connect/nl/box-3/content/berekening-box-3-inkomen-2025> (and
`-2026`, `-2027`), <https://www.belastingdienst.nl/wps/wcm/connect/fisin/fisin2026/belastingberekening> (and
`fisin2027`), all read 2026-12-25.

So every supported year 2025-2027 has at least one official case, and box 3 is covered with and without a partner
in 2026 and 2027.

## 2. Findings about the examples

- **Rounding.** The share (aandeel) is truncated to two decimals of a percent in every box 3 example; the benefit and
  the tax are rounded down, except one 2027 tax (4,912.92 printed 4,913); the debt return is rounded up on the box 3
  pages and down on the fisin2026 page. NL-1 must find the statutory rounding (Wet IB 2001 art. 5.2-5.3 and the
  Uitvoeringsregeling IB 2001) before tightening the tolerances to zero. `[V]`
- **Typos on official pages.** fisin2027 prints the 2026 savings base (454,443) in its 2027 example; the 2027
  "green investments" example does not add up (exemption read as 400, bank rate printed 1.278 %). The case files
  correct the first and skip the second; a reviewer should report them to the Belastingdienst or re-read them.
- **Allocation.** The partner examples always split 50/50, which is the statutory default without a choice
  (art. 2.17 (3)). No official example shows an unequal split; the §8 case is the only one that does.

## 3. What is missing, on purpose `[V]`

No Belastingdienst page read here has a worked example with complete numbers for:

- **credits** (AHK, AK, IACK): the pages publish tables, not examples. The one credit example found (fisin2026,
  "Heffingskortingen": an arbeidskorting of 184 split into tax and premium shares for someone liable for premiums
  4 months of 8 — tax share 42, premium share 142, a third of it 48, total 90) is a part-year case; it belongs to the
  T10 / migration-year work and is not transcribed;
- **box 1 as a whole**: the consumer page multiplies 30,000 by the bracket-1 rate and stops;
- **allocable items** other than box 3 (own home, gifts, medical costs): the medical-costs page has examples only of
  what is deductible (a hearing aid: 4,000 − 900 − 400 − 300 = 2,400 deductible; diets), not of the threshold
  computation; the gifts page has examples of the cultural uplift (500 → 625; 6,000 → 7,250).

For these NL-1 has two options that ADR 0006 §10 allows:

1. **Table cases** from the official credit tables, with the band edges as inputs (for 2026: AK at 11,965, 25,845,
   45,592 and 132,920 gives 996, 5,300, 5,685 and 0; AHK at 29,736 and 78,426 gives 3,115 and 0), source kind
   `official` with the table's URL. They prove the transcription, not the engine's composition.
2. **Calculator runs** of a public Belastingdienst calculation aid, recorded with date and inputs (source kind
   `calculator`), with synthetic inputs only. Which public calculation aids exist for 2026 and 2027 was not checked
   `[V]`; the provisional-assessment form needs DigiD and a real person, so it is not usable for cases.
   Recommended for one box 1 + credits + box 3 + allocation case per year before NL-1 exits.

The small examples above (hearing aid, cultural gifts, the 184 split) can still become unit tests of single rules.
