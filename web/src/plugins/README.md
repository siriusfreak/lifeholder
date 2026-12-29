# web/src/plugins: copies of the plugins' web folders

Every `plugins/<id>/web` folder is copied here as `web/src/plugins/<id>` by `make web-plugins` (also part of
`make gen`) and by the Dockerfile (ADR 0001 §10, ADR 0010 §1). **Edit `plugins/<id>/web`, never these copies:** the next
copy overwrites them, and `make gen-check` fails while the two differ. The copies are committed so that `npm` alone
(CI's web job, an editor, `npx vitest`) sees them.

A plugin's `index.ts` default-exports a `PluginManifest` (`definePlugin`, `web/src/app/module.ts`: its Settings cards)
or, for a plugin with pages, a `ModuleManifest`. Its `requires` names the plugin's own unit id, so its cards show only
while the server enables the plugin. Its files import the shell as from here (`../../app/module.ts`,
`../../ui/kit/...`) and a core module only through that module's `pluginApi.ts` (the boundary lint,
`web/src/app/moduleBoundaries.ts`).
