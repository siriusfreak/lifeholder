# German UI: review sample (I4c)

All German of the interface was machine-translated from the English reference by the implementing agent (ADR 0009 §6:
"machine translation plus review"). Nobody who speaks German has reviewed it yet. This page is the sample a reviewer
starts with. It covers the web, the server texts (tax hints, to-dos) and the German pack's data. A reviewer who finds
the sample sound then reads one page of the app per area in German (the screenshot review, not done yet).

## How to check

- **Register.** "Sie" everywhere. Imperatives are "Prüfen Sie …". Labels and buttons are infinitives or nouns
  ("Speichern", "Jetzt prüfen").
- **Terms.** German legal and tax terms stay as the law names them (Anlage N, Werbungskosten, Einspruch, §35a).
  The English reference often explains them; the German text should not explain them twice.
- **Placeholders** (`{name}`, `%s`) are checked by tests: `web/src/i18n/i18n.test.ts`,
  `internal/archtest/i18n_overlays_test.go`, `internal/tax/texts_catalogue_i18n_test.go`. The reviewer checks grammar
  around them (case after "von", "am {date}", gender of the inserted word).
- **Fragments.** Some texts are joined in code. A leading space or a trailing ", " is part of the text.
  Examples: `reply_task.found` in the rent regime, `phrase.r137_others.*` in tax.

Corrections go into the same files as pull requests (owner decision 19):

- the web: `web/src/**/<file>.de.ts`;
- the server: `<unit>/locales/de.yaml`, the tax texts in `internal/tax/locales/de.yaml`;
- the pack: the `de:` fields of `packs/de/data/**`.

## Sample

| Where | English | German |
|---|---|---|
| web, shell errors | Could not load: {reason} | Konnte nicht geladen werden: {reason} |
| web, chat | Ask about this page or hand over a task: the agent prepares a plan, you approve it. | Fragen Sie zu dieser Seite oder übergeben Sie eine Aufgabe: Der Agent bereitet einen Plan vor, Sie genehmigen ihn. |
| web, agents | The strictest wins: the class ceiling, your policy (for a shared record also your spouse’s), the token’s rights and mode. … | Das Strengste gilt: die Obergrenze der Klasse, Ihre Richtlinie (bei einem geteilten Eintrag auch die Ihres Ehepartners), die Rechte und der Modus des Tokens. … |
| web, dunning | Court Mahnbescheid: Widerspruch within two weeks of service (the date on the yellow envelope), by {deadline}. … | Gerichtlicher Mahnbescheid: Widerspruch innerhalb von zwei Wochen nach Zustellung (das Datum auf dem gelben Umschlag), bis {deadline}. … |
| web, dunning | A fee of {charged} on the first Mahnung: the reminder that puts you in default is free … | Eine Gebühr von {charged} auf die erste Mahnung: Die Mahnung, die Sie in Verzug setzt, ist kostenlos … |
| web, emergency | If the switch fires, every other adult of your household sees your marked items. Confirm whom the binder opens to: | Löst der Schalter aus, sieht jeder andere Erwachsene Ihres Haushalts Ihre markierten Einträge. Bestätigen Sie, für wen sich der Ordner öffnet: |
| web, fees | {label}: {paid} for foreign currency (Auslandseinsatzentgelt and markup on the ECB rate) — pay abroad with a card without fees. | {label}: {paid} für Fremdwährung (Auslandseinsatzentgelt und Aufschlag auf den EZB-Kurs): Zahlen Sie im Ausland mit einer Karte ohne Gebühren. |
| web, health | Sonderkündigungsrecht: after a rise you may switch until {until} (no 12-month minimum); the membership ends on {ends}. … | Sonderkündigungsrecht: Nach einer Erhöhung können Sie bis {until} wechseln (ohne die Mindestmitgliedschaft von 12 Monaten); die Mitgliedschaft endet am {ends}. … |
| web, inventory | With Unterversicherung the insurer pays about {pct} % of a claim (§75 VVG). | Bei Unterversicherung zahlt der Versicherer etwa {pct} % eines Schadens (§75 VVG). |
| web, invest | Fund units of {isin} bought before 2018 were sold: their result follows §56 InvStG … | Fondsanteile von {isin}, vor 2018 gekauft, wurden verkauft: Ihr Ergebnis folgt §56 InvStG … |
| web, invest | {label}: the {pot} loss of {loss} could offset gains at other brokers … | {label}: Der Verlust im Verlustverrechnungstopf „{pot}“ von {loss} könnte Gewinne bei anderen Brokern ausgleichen … |
| web, pension | No agreement: periods do not count in Germany. Leaving for good, German contributions can be refunded on application (§210 …) | Kein Abkommen: Zeiten zählen in Deutschland nicht. Wer endgültig auswandert, kann die deutschen Beiträge auf Antrag erstattet bekommen (§210 …) |
| web, permits | The permit lapses after {n} months abroad ({basis}); for Einbürgerung 6 months count (§ 12b StAG). | Der Titel erlischt nach {n} Monaten im Ausland ({basis}); für die Einbürgerung zählen 6 Monate (§ 12b StAG). |
| web, rent | Less than a year after the last increase — the request is void (§558 Abs. 1 Satz 2). | Weniger als ein Jahr nach der letzten Erhöhung: Das Verlangen ist unwirksam (§558 Abs. 1 Satz 2). |
| web, rent | You may deduct {pct} % of the Heizkosten: {amount} (§12 Abs. 1 HeizkostenV). | Sie dürfen {pct} % der Heizkosten kürzen: {amount} (§12 Abs. 1 HeizkostenV). |
| web, settle | Each member’s balance (plus: the others owe them) and the fewest transfers that settle everyone. … | Der Saldo jedes Mitglieds (plus: Die anderen schulden ihm etwas) und die wenigsten Überweisungen, die alle ausgleichen. … |
| web, tax | Below the Pauschbetrag single expenses do not lower the tax. A Jobticket taxed at the flat 25 % reduces nothing. | Unter dem Pauschbetrag senken einzelne Ausgaben die Steuer nicht. Ein pauschal mit 25 % versteuertes Jobticket mindert nichts. |
| web, tax | If you personally care at home, without pay, for a person with Pflegegrad 2–5: 600 / 1,100 / 1,800 € a year … | Wenn Sie eine Person mit Pflegegrad 2–5 persönlich zu Hause und unentgeltlich pflegen: 600 / 1.100 / 1.800 € im Jahr … |
| web, tax (Arbeitszimmer) | Since 2023 it no longer matters whether the employer offers you a workplace: only the Mittelpunkt decides. … | Seit 2023 kommt es nicht mehr darauf an, ob der Arbeitgeber Ihnen einen Arbeitsplatz bietet: Es entscheidet nur der Mittelpunkt. … |
| web, utilities | A Preisgarantie usually excludes Netzentgelte, levies and taxes. | Eine Preisgarantie schließt meist Netzentgelte, Umlagen und Steuern aus. |
| web, pack (Bescheid) | Einspruch period: Bekanntgabe (date + 4 days, §122 Abs. 2 Nr. 1 AO) + 1 month (§355 AO). | Einspruchsfrist: Bekanntgabe (Datum + 4 Tage, §122 Abs. 2 Nr. 1 AO) + 1 Monat (§355 AO). |
| tax hint R001 | Filing required — due {deadline} | Erklärung Pflicht: fällig am {deadline} |
| tax hint R010 | … only trips by your own car may go above it. … | … Nur Fahrten mit dem eigenen Auto dürfen darüber liegen. … |
| tax hint R036 | The {cap_eur} Höchstbetrag is already used up by basic health and care insurance ({basis_eur}) … | Der Höchstbetrag von {cap_eur} ist bereits durch die Basis-Kranken- und Pflegeversicherung ({basis_eur}) ausgeschöpft … |
| tax hint R082 | Nebenkostenabrechnung {period} came after the deadline — the {amount_eur} Nachzahlung is not owed | Nebenkostenabrechnung {period} kam nach der Frist: Die Nachzahlung von {amount_eur} ist nicht geschuldet |
| tax hint R086 | The recipient abroad is below the Regelaltersgrenze and is expected to earn a living (BMF Rn. 10) … | Der Empfänger im Ausland ist unter der Regelaltersgrenze und muss seinen Lebensunterhalt selbst verdienen (BMF Rn. 10) … |
| tax hint R096 | The Bekanntgabe counts as {date} (§122 Abs. 2 Nr. 1 AO: notice date + 4 days since 2025 …) | Die Bekanntgabe gilt als am {date} erfolgt (§122 Abs. 2 Nr. 1 AO: Datum des Bescheids + 4 Tage seit 2025 …) |
| tax hint R133 | The tax on the {employer} shares{stc_security} of {month} … looks paid by selling part of the shares at vest | Die Steuer auf die Aktien von {employer}{stc_security} aus {month} … sieht so aus, als sei sie durch den Verkauf eines Teils der Aktien beim Vesting bezahlt worden |
| tax hint R136 | Germany has no wash-sale rule, but the sale must be real … | Deutschland kennt keine Wash-Sale-Regel, aber der Verkauf muss echt sein … |
| tax to-do | File an Einspruch against the Steuerbescheid %d by %s | Einspruch gegen den Steuerbescheid %d bis %s einlegen |
| utilities to-do | Preisgarantie of %s ends %s: compare tariffs | Preisgarantie von %s endet am %s: Tarife vergleichen |
| rent regime to-do | Rent went up from %s (%s): what was it? | Miete ab %s gestiegen (%s): Was war das? |
| rent regime letter | Every tenant named in the contract signs. Send it so that receipt can be proven … | Alle im Vertrag genannten Mieter unterschreiben. Senden Sie es so, dass der Zugang nachweisbar ist … |
| pack glossary | Freistellungsauftrag: an exemption order given to a German bank … | Ein Auftrag an eine deutsche Bank: Bis zum Sparer-Pauschbetrag werden Kapitalerträge ohne Abzug von Kapitalertragsteuer ausgezahlt. |
| pack task template | Renew the ELSTER certificate (valid until {date}) | ELSTER-Zertifikat verlängern (gültig bis {date}) |
| pack case step | Object to the Versicherungsverlauf if it is wrong | Dem Versicherungsverlauf widersprechen, wenn er falsch ist |

## What the review does not cover yet

- **Screenshots of the German UI.** No one has run the browser e2e in German. The pages to look at first:
  - taxes (the hints are the longest texts);
  - dunning and rent (letters and their explanations);
  - settings.
- **Fixed language.** Texts that stay in one language whatever the member's locale:
  - the composition root's three literals (emergency binder titles, the filing-sheet title);
  - the export archive's texts;
  - tax params stored per language (`missing_en`, `changes_en`), which German members read in English.
  - every server text that is still a per-locale branch in Go (the to-dos and hints of about twenty modules and of
    the German pack's regimes contracts, inventory and permits; ADR 0009, as built in I4c, lists them): English in
    German.
