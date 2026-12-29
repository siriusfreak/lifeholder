// Package export is «Экспорт архива» (ARCHITECTURE.md §9.61): a full export of a member's data in open
// formats, readable without the app — for a Steuerberater hand-off, a move to another tool, and the
// surviving partner when the app is gone. It is not the backup: back up the database itself
// (pg_dump) and the blob store.
//
//   - Scope: what the member sees — their own rows and, when ticked, the household's shared rows of the
//     spouse; never the spouse's private rows (RLS plus an explicit owner filter on every row).
//   - Contents: one CSV (semicolon, UTF-8 BOM, for spreadsheets) and one JSON file (exact values, stable
//     English keys) per table, read through consumer-owned Source ports (server/wire_export.go);
//     the documents as files in a tree documents/<year>/<type>/; generated summaries (tax filling sheet,
//     emergency binder); manifest.json (schema_version, every file's SHA-256, row counts, columns);
//     schema/export-v1.schema.json (JSON Schema of the manifest and the table files); README in ru, en, de.
//   - Mail (§9.11): only the mailbox owner's own mail, and only when ticked and confirmed for this run.
//     A document made from a mail attachment follows the same rule.
//   - Presets: full, or tax_advisor for one tax year (that year's tax items, sheet, tax documents, tagged
//     bookings and payslips) with a German README naming the deadlines of § 149 AO.
//   - The archive is built by the job export.build into the blob store in parts of at most 32 MiB and
//     downloaded through the app until it expires after 7 days (hourly export.periodic fan-out); a ready
//     archive gives the member a private to-do, closed by the first download or the expiry.
package export
