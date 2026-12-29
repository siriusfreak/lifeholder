// Package emergency is the emergency binder («Папка на случай ЧП», Notfallordner; ARCHITECTURE.md
// §9.39):
//
//   - Opt-in per item. A member marks register rows they see (their own, or household ones) — bank
//     accounts, brokers, insurances, contracts and subscriptions with their Kündigung data, the rent
//     contract and the Kaution, employers, the Krankenkasse, the pension insurer, documents — or enters
//     contacts and other entries by hand. Each marked item is a snapshot of an allowlist of non-secret
//     fields (model.go): never a password, PIN, token, sealed value, register note, mail text or
//     mail-sourced document; hand-typed text that looks like a credential is refused (secret.go).
//     Unmarked rows never enter the module's tables.
//   - Visibility. A marked item is private while its owner's dead-man switch is armed and has not fired;
//     otherwise (switch off — the default — or fired) it is household, so the spouse's binder shows it.
//     RLS (§9.1) is what keeps an item away from the spouse.
//   - Dead-man switch (optional, 7–365 days). The web app reports the member's presence when they open or
//     use it; after N days without, the owner's run makes the marked items household, records a release the
//     spouse sees and gives the spouse a to-do (tasks port, so notify pushes it). A few days earlier the
//     owner gets a warning to-do. The owner's next visit locks the items again.
//   - The binder: printable, self-contained HTML in ru/en/de (binder.go), with the first steps of an
//     emergency in Germany and their legal sources; print it to PDF from the browser.
//   - Yearly review: a to-do a year after the last review (or the first marked item).
package emergency
