// Package share is «Поделиться» (ARCHITECTURE.md §9.45): share bundles with expiry for an external
// party — the landlord for a flat application (Schufa, payslips, ID), the Steuerberater (a tax year's
// documents and filling sheet), an insurer.
//
//   - A bundle holds documents the creator sees (read at download time in the creator's scope, so one
//     deleted or made private again is no longer delivered) and, optionally, generated summaries (the
//     Notfallordner, a tax year's sheet) snapshotted as HTML when the bundle is made.
//   - The link /share/<token> lives outside /api and outside the session: a 256-bit random token stored
//     as SHA-256 only, shown once; an expiry (default 14 days, at most 90); an optional PIN (PBKDF2,
//     ten wrong ones lock the link); revocable at any time.
//   - Every view and download is logged with the time and the client address cut to /24 (/48 for IPv6);
//     counters per bundle and item. PDFs and JPEG/PNG scans are stamped «Nur für <Empfänger>, <Datum>»
//     (pdfcpu, in the documents module's parse worker via Deps.Stamper: never in this process); summaries
//     get a band.
//   - Mail-derived documents (§9.11) only by their mailbox owner and only with an explicit confirmation
//     per document; the spouse's mail-derived documents are never offered.
//   - Bundles, items and the log are private to the creator. An hourly job revokes expired links, drops
//     the snapshots, gives the creator a to-do and removes bundles a year after they ended.
package share
