## What and why

<!-- What does this change, and what problem does it solve? Link the issue: "Closes #123". -->

## How it was tested

<!-- Commands you ran and what you checked by hand. -->

- [ ] `make test-db` (or `go test -race` with `LIFEHOLDER_TEST_DATABASE_URL` for the packages touched)
- [ ] `make web-test` (if `web/` changed)
- [ ] `make lint`
- [ ] `make gen-check` (if `api/` or `proto/` changed: generated code is committed)

## Checklist

- [ ] No personal data: fixtures, tests, screenshots and comments use invented values only
      (Muster names, example IBANs, `example.com` addresses).
- [ ] New migrations go above the last line of `migrations/versions.txt`; no merged migration was edited.
- [ ] New user-data tables have `owner_id`, `household_id`, `visibility` and row-level security.
- [ ] Cross-module access goes through `internal/<module>/port` only.
- [ ] New UI text has its English message (other locales: added, or noted in the description).
- [ ] New environment variables are in `docs/configuration.md` and `configs/env/platform.env.example`.
- [ ] Legal or tax rules cite their source.
- [ ] New dependencies are pinned, MIT-compatible, and justified in their own commit.

By submitting this pull request, I confirm that my contribution is licensed under the MIT License of
this project and that I have the right to submit it.
