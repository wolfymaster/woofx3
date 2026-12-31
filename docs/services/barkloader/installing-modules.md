# Installing modules

What Barkloader accepts in an uploaded module archive and how it processes, upgrades and cleans up after an install. The archive layout is the [module manifest contract](../../contracts/module-manifest/index.md).

## Supported file types (upload)

| Extension | `ModuleFileKind` | Notes |
|-----------|------------------|--------|
| `.js` | Program (QuickJS) | Sandbox function source. |
| `.lua` | Program (Lua) | Sandbox function source. |
| `.json` | Manifest | Prefer `manifest.json` at ZIP root. |
| `.yaml`, `.yml` | Manifest | |
| *other* | Asset | Stored as-is (HTML, CSS, images, fonts, etc.); used for widgets and any referenced path. |

ZIP members are read as **raw bytes** (not UTF-8–only), so binary assets are supported.

## Upload processing pipeline

When a ZIP is uploaded to `POST /functions`:

```
Multipart upload → temp dir
    → extract ZIP
    → classify each file by extension (program / manifest / asset)
    → ModuleService.load_manifest()
         → pick manifest file
         → parse ModuleManifest
    → ModuleService.install(archive_key, db_proxy_url?)
         → run_install():
              → upload each function path to modules/{id}/functions/…
              → upload widget entry + assets
              → upload overlay entries
              → if databaseProxyUrl (.woofx3.json): Twirp CreateModule + RegisterTrigger per trigger
              → action/command/workflow stubs (log only)
    → archive original ZIP to archives/{id}/{version}.zip
    → temp dir cleanup (SafeTempDir)
```

The HTTP **200** response is returned when the upload is accepted; install runs in a **background task**. If install fails, the error is logged (check server logs).

### Upgrades and failed installs

A module is identified by its manifest `id`. Installing an archive whose `id` is
already installed upgrades that module in place; its `name` is display only and
may change between versions. A `name` another installed module already uses is
refused (`AlreadyExists` from the db proxy), so an upload cannot take over
another module's row, and with it that module's functions, settings, secrets and
storage. A `name` equal to another installed module's `id` is refused the same
way, because the db proxy resolves a module name against both. A row written
before module ids were recorded (empty `module_id`) is adopted by the first
install whose `name` matches it.

An upgrade never removes anything the installed version registered until every
install step has succeeded:

1. Before any database write, the installer reads the installed version (its
   manifest, module key, version, functions and provenance): the row holding
   the manifest `id`, or else a row with no module id that the install will
   adopt by `name`. If it cannot be read, or its provenance is not one an
   install writes, the install fails without writing anything.
2. The steps run in order. `CreateModule` rewrites the module row and its
   functions in one database transaction, so it lands whole or not at all.
3. On success, resources the installed version declared and the new manifest
   does not are archived (background tasks are deleted), and commands the new
   manifest dropped are deleted. A dropped workflow is deleted, or becomes the
   streamer's when they edited it.
4. On failure after `CreateModule`:
   - an **upgrade** is restored: the commands the install created and the
     resources only the new manifest declares are removed, then the module row
     and its functions are rewritten to the installed version. Resources both
     versions declare keep the definitions the failed install registered.
     If the restore itself fails, the install error says so.
   - a **fresh install** is removed: its triggers, actions, widgets, background
     tasks, workflows, the commands it created and its module row. The row is
     deleted only when its name resolves to the row this install created;
     otherwise it is left in place and the rollback logs why.

   A failure at or before `CreateModule` has written nothing and compensates
   nothing.

Uploading with `force=true` only allows overwriting a version whose archive
already exists; the install itself follows the same steps.

A bundled module whose upgrade fails at boot therefore stays installed at its
previous version.

### Command names already taken

An install compares the manifest's commands with the engine's before it writes anything. A command is new to the engine when no command carries this module and the command's manifest `id`, and no command has had its steps added. When another command has the name of a new one, the upload's `command_decisions` field settles it:

| `command_decisions` | What happens |
|---|---|
| Absent (bundled modules, rollbacks, a client that cannot ask) | The module's command is left out and the rest installs |
| A list without an answer for the command, such as `[]` | The install fails with `command_conflicts` on `module.install_failed`. Nothing was written, so the client asks and sends the same upload again |
| `overwrite` | The module's steps replace the command's. The command becomes the module's, so uninstalling the module deletes it. Its name, access, cooldown and enabled flag stay |
| `append` | The module's steps run after the command's. The command becomes the streamer's, so uninstalling the module asks what to do with it |
| `rename` | The module's command is registered as `rename_to`, which is checked the same way |

An answer names the command it is about, so it does not apply when another command has the name by then. Overwrites and appends are applied last, in one transaction, so a failed install never touches the streamer's command.

Later upgrades do not ask again: a renamed or overwritten command is found by its manifest `id`, and `commands.additions` records the steps an append added. Once the streamer removes those steps, the next install asks again.

### SafeTempDir

Temp directories are wrapped in `SafeTempDir`, which cleans up on drop with safety guards:

- Path must be within the allowed parent directory
- Path must not be a dangerous system path (`/`, `/home`, `/usr`, `/var`, `/etc`, `C:\Windows`, etc.)
- Maximum 10,000 files per directory (prevents runaway cleanup)
- Iteration limits to prevent infinite loops
