-- lifeholder database bootstrap. Run ONCE by the bootstrap superuser against the lifeholder
-- database (docker-entrypoint-initdb.d does this on an empty data dir; in k8s the same file is
-- mounted into the pgvector StatefulSet). See ARCHITECTURE.md §9.1.
--
-- Passwords are not in this file: psql reads them from the environment with \getenv, so the same
-- script serves local dev (Makefile/compose pass throwaway values) and the cluster (Secret env):
--   LIFEHOLDER_OWNER_PASSWORD  LIFEHOLDER_APP_PASSWORD  LIFEHOLDER_SYSTEM_PASSWORD
--   LIFEHOLDER_BACKUP_PASSWORD
-- Re-running is safe: roles are created only if missing, passwords are (re)set, grants repeat.

\set ON_ERROR_STOP on

\getenv owner_pw LIFEHOLDER_OWNER_PASSWORD
\getenv app_pw LIFEHOLDER_APP_PASSWORD
\getenv system_pw LIFEHOLDER_SYSTEM_PASSWORD
\getenv backup_pw LIFEHOLDER_BACKUP_PASSWORD

\if :{?owner_pw}
\else
  \warn 'LIFEHOLDER_OWNER_PASSWORD is not set'
  \quit 1
\endif
\if :{?app_pw}
\else
  \warn 'LIFEHOLDER_APP_PASSWORD is not set'
  \quit 1
\endif
\if :{?system_pw}
\else
  \warn 'LIFEHOLDER_SYSTEM_PASSWORD is not set'
  \quit 1
\endif
\if :{?backup_pw}
\else
  \warn 'LIFEHOLDER_BACKUP_PASSWORD is not set'
  \quit 1
\endif

-- Extensions need superuser; the owner role cannot create them later.
CREATE EXTENSION IF NOT EXISTS vector;
CREATE EXTENSION IF NOT EXISTS pg_trgm;

-- Roles. Only system and backup bypass RLS; the app role must not (startup checks this).
-- owner: owns the schema, runs River + goose migrations (MIGRATE_DATABASE_URL).
-- app: request + job traffic under RLS (DATABASE_URL).
-- system: tiny pool for AsSystem fan-out enumeration (SYSTEM_DATABASE_URL).
-- backup: pg_dump, read-only.
SELECT format('CREATE ROLE %I', r)
  FROM unnest(ARRAY['lifeholder_owner','lifeholder_app','lifeholder_system','lifeholder_backup']) AS r
 WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = r)
\gexec

ALTER ROLE lifeholder_owner  LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS PASSWORD :'owner_pw';
ALTER ROLE lifeholder_app    LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS PASSWORD :'app_pw';
ALTER ROLE lifeholder_system LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE BYPASSRLS   PASSWORD :'system_pw';
ALTER ROLE lifeholder_backup LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE BYPASSRLS   PASSWORD :'backup_pw';
-- Belt and braces for the read-only role: every transaction it opens is read-only by default.
ALTER ROLE lifeholder_backup SET default_transaction_read_only = on;

-- The owner role owns the database, and therefore (pg_database_owner, PG15+) the public schema,
-- so its migrations can create tables there. Nobody else may create objects in it.
SELECT format('ALTER DATABASE %I OWNER TO lifeholder_owner', current_database())
\gexec
REVOKE ALL ON DATABASE :"DBNAME" FROM PUBLIC;
GRANT CONNECT, TEMPORARY ON DATABASE :"DBNAME" TO lifeholder_owner, lifeholder_app, lifeholder_system;
GRANT CONNECT ON DATABASE :"DBNAME" TO lifeholder_backup;

REVOKE CREATE ON SCHEMA public FROM PUBLIC;
GRANT USAGE ON SCHEMA public TO lifeholder_app, lifeholder_system, lifeholder_backup;

-- Default privileges: whatever the owner creates later (River and goose migrations) is usable by
-- app for DML and readable by backup, without per-migration GRANT boilerplate.
-- pg_default_acl is per database, so databases cloned from this one (test templates) inherit it.
-- The BYPASSRLS system role gets NO default table privileges: it may only enumerate
-- (id, owner_id, household_id) of user-data tables (lh_enable_rls grants exactly those columns) and
-- write the few platform tables that need it (users/households seeding, River fan-out), each granted
-- explicitly. db.Migrate also revokes app/system writes on the migration bookkeeping tables.
ALTER DEFAULT PRIVILEGES FOR ROLE lifeholder_owner IN SCHEMA public
  REVOKE ALL ON TABLES FROM lifeholder_system;
ALTER DEFAULT PRIVILEGES FOR ROLE lifeholder_owner IN SCHEMA public
  GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO lifeholder_app;
ALTER DEFAULT PRIVILEGES FOR ROLE lifeholder_owner IN SCHEMA public
  GRANT SELECT ON TABLES TO lifeholder_backup;
ALTER DEFAULT PRIVILEGES FOR ROLE lifeholder_owner IN SCHEMA public
  GRANT USAGE, SELECT ON SEQUENCES TO lifeholder_app, lifeholder_system;
ALTER DEFAULT PRIVILEGES FOR ROLE lifeholder_owner IN SCHEMA public
  GRANT SELECT ON SEQUENCES TO lifeholder_backup;
ALTER DEFAULT PRIVILEGES FOR ROLE lifeholder_owner IN SCHEMA public
  GRANT EXECUTE ON FUNCTIONS TO lifeholder_app, lifeholder_system;
ALTER DEFAULT PRIVILEGES FOR ROLE lifeholder_owner IN SCHEMA public
  GRANT USAGE ON TYPES TO lifeholder_app, lifeholder_system, lifeholder_backup;
