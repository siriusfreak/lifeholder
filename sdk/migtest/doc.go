// Package migtest checks migration ledgers and their SQL without a database (ADR 0003 §3, §6;
// ADR 0011 §2). The core's archtest runs the rules that hold for the core; a pack or a plugin
// runs all of them on its own source with CheckSource:
//
//   - CheckLedger: the versions.txt rule (a new version above every merged one, "V after P" lines,
//     "V moved <source>" for a file that went to another ledger);
//   - CheckReferences: tables created, referenced and changed against the Owns lists, foreign keys
//     only at anchor tables, a plugin's table prefix, the core never naming a unit's table;
//   - CheckAdoptable: only self-contained files are adopted from the core ledger;
//   - CheckStatements: NO FORCE ROW LEVEL SECURITY paired with FORCE, and no SECURITY DEFINER,
//     BYPASSRLS, CREATE ROLE, ALTER DEFAULT PRIVILEGES, DISABLE ROW LEVEL SECURITY, CREATE
//     SCHEMA or redefinition of the core's lh_* helpers in a unit's SQL;
//   - CheckSystemColumns: the "-- +lh system-columns:" header against the file's grants to the
//     BYPASSRLS system role.
//
// Every check also exists as a function returning the problems as text, for tools (lhgen) and
// for tests of the checks themselves. The scan is textual and errs on the side of reporting:
// comments and string literals are ignored, function and DO bodies are read as SQL, dynamic SQL
// built with format() is not seen. The database-side checks (RLS, grants) stay in
// dbtest.SchemaRLSCheck.
//
// Stability: experimental
package migtest
