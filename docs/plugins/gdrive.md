# Plugin `gdrive`: Google Drive

The Drive v3 client as the storage API of drive's folder watcher (the scanner's "Scan to Google Drive" folder):
`plugins/gdrive` (manifest [`lifeholder.unit.yaml`](../../plugins/gdrive/lifeholder.unit.yaml)), linked by
`cmd/lifeholder/units.gen.go`. It reads with the tokens of the account linked through [google](google.md)
(capability `drive`, `drive.readonly`).

| | |
|---|---|
| Kind, version | plugin, 1.0.0 (MIT) |
| Requires | `drive`, `google` |
| Provides | `drive.FolderLink` (contribution, `sdk/ports/drive`) |
| Activation | always (with `google`; `dependency` without it) |
| Configuration | none of its own; `DRIVE_POLL_INTERVAL` and `DRIVE_DEFAULT_FOLDER` stay drive's |
| Egress | `www.googleapis.com`, `*.googleusercontent.com` (where Google may hand a download over) |
| Tables, ledger, tools, jobs | none: the watches, imported files, sync jobs and documents are drive's |

The client finds a folder by name, follows the changes feed (an expired page token is `drive.ErrInvalidPageToken`, and
drive re-lists the folder), lists a folder and downloads a file up to a limit; it never moves, renames or deletes
anything. A 401 or `invalid_grant` is `ErrNeedsReauth`, a 403 `ErrNotConnected`, a 429 a rate limit. Without the
plugin (`LIFEHOLDER_DISABLE=gdrive`) a watch shows "not connected".

Tests: `go test ./plugins/gdrive/...`.
