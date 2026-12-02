# Canonical event names rollout

The engine moves to the one event-name grammar (see [Event names](../services/cloudevents.md#event-names)) in two releases, so that a failed upgrade can always be rolled back one release.

| Release | What it does |
|---|---|
| R1, read both | Every consumer accepts either spelling of a name. Publishers and stored data are unchanged. |
| R2, flip | Publishers emit the canonical names, a migration rewrites the names the database stores, and the engine advertises the capability `events.canonicalNames`. |

The bus carries exactly one spelling of an event at any time: nothing publishes both an old and a new name, so nothing fires twice. Which spelling a release publishes is one generated constant (`busNames` in the rules file), not runtime configuration. The [renamed events](../services/renamed-events.md) page lists the old and new names.

## What the capability means

`events.canonicalNames` (see [Engine capabilities](../services/engine-capabilities.md)) says the engine publishes canonical names and stores canonical names. A client that cares which spelling a subscription sees gates on it. R2 is not offered to managed engines until the fleet is gated on it (woofx3-maintenance #246), because an engine that skips R1 has no consumer that reads both spellings.

## The stored-name migration

R2 ships the migration `0083_canonical_event_names`. It rewrites, inside the migration's transaction:

| Store | What is rewritten |
|---|---|
| `triggers.event` | The event of a trigger, including family patterns (`command.*.invoked`). |
| `workflow_definitions` | `trigger.event` and the `event` of each wait step, in the typed JSON; text that merely contains an old name (a reply template) is untouched. |
| `commands.actions` | The wait events of a command's actions. |
| `settings` | The event log selection (`eventLog.selection`), shown and hidden names; duplicates collapse. |
| `session_timeline_events.event_type` | One set-based update per old name. |
| `worker_events` | Outbox rows that are still `pending` or `failed`: `event_type` and `nats_subject`. Published rows are history. |

It does not rewrite, on purpose:

- `user_events` and `workflow_executions.trigger_event`: raw input, pruned after 7 days, and replay canonicalises the type.
- `modules.manifest`: the module's own input; every derivation from it canonicalises.
- `fact_definitions.definition`: it holds trigger ids, not event names.
- `widgets.alert_types`, `module_resource_instances` and `viewer_session_totals`.

A name the rules do not know (a third-party event, a name a module published through `publish_event`) is counted and left alone. A wildcard over a retired prefix, which expands to several names, is journaled as `unmappable` and left alone, and a stored value that does not parse as the expected JSON is journaled as `unparseable` and left alone. Both keep their old spelling and work only because the engine still accepts both spellings. Removing that alias (the removal of the rename map, #694 and #695) breaks them, so check the journal for such rows before it ships.

The migration is idempotent: a second run changes no row and leaves the journal as it was.

## The journal

Every rewrite is recorded in the table `event_name_migrations`:

| Column | Meaning |
|---|---|
| `store`, `row_key`, `field_path` | Which value, unique together. |
| `old_value`, `new_value` | The value before and after. |
| `status` | `rewritten`, `unmappable` or `unparseable`. |
| `row_count` | How many rows the entry stands for. A timeline entry is one `(old, new)` pair with a count, not one entry per row. |
| `migrated_at` | When the migration recorded it. |

Only the migrator reads the table. The table is dropped by a later migration once the rollback window has closed.

## Planning and restoring

The migrator has two commands beside `up` and `down`:

```bash
migrate -cmd event-names-plan      # counts per store and outcome; changes nothing
migrate -cmd event-names-restore   # puts the journaled old values back
```

`event-names-plan` runs the rewrite in a transaction it rolls back, so the counts are what the migration would do to the database as it is now; the plan and the migration that follows return equal counts. `event-names-restore` is idempotent. It restores each journaled value whose store still holds the new one. Timeline rows are restored by `(old, new)` pair, because the journal records only the pair and a count: a row the engine wrote with the canonical name after the migration is restored too.

## Rolling back

Rolling back from R2 to R1 needs no down migration and no restore: R1 reads both spellings, so it runs on the rewritten data, and the extra journal table is ignored. `0083` has an empty rollback for that reason.

Rolling back past R1, to the release before it, is the case that needs `event-names-restore`, because that release reads only the old spellings.

## Saving names after the flip

A retired spelling is refused when a workflow is saved, rather than stored: once the rename map is gone it would be an unknown name that never matches. The save refuses a trigger event or a wait event that is a retired name or pattern, and the error names the spelling to use, for example `trigger.event: "channel.follow" is a retired event name; use "follow.received"`. The same check covers a workflow in an imported bundle and the steps of a chat command. A name the rules do not know is accepted as written.

The workflow service holds every definition it registers with its trigger event and event waits in the canonical spelling, so a row saved before the flip, or one the migration left alone, keeps matching until the map is removed. Fact sources take their event from the trigger row, which a module install writes (see the manifest work), so they are not checked at a save of their own.

Order for the removal of the rename map (#695): the save-time refusal ships first (it is in R2), the stored-name migration runs, and the journal is checked for `unmappable` and `unparseable` rows. Only then is the map deleted.

## Known risks

- **Skipping R1.** An engine that upgrades straight from the release before R1 to R2 rewrites its data and then has no release that reads both spellings to roll back to. Nothing refuses the skip yet; the guard comes with the removal of the rename map (#695). Managed engines are protected by fleet gating, a self-hosted engine is not.
- **Skipped rows.** The `unmappable` and `unparseable` rows described above depend on the alias until #694 and #695 land.

## Guarding the publish sites

`api/tests/bus-name-guard.test.ts` fails when a source file calls a publish function and neither picks the spelling through a bus-name function (`busName`, `BusName`, `bus_name`, `busSubject`, `busSubjectFor`) nor sits behind a route the test lists with the reason it needs none. A new publisher therefore cannot skip the choice of spelling unnoticed.

## Documentation check

`api/tests/docs-event-names.test.ts` fails when `docs/` or `README.md` names an event by its old spelling outside [Renamed events](../services/renamed-events.md). That page is generated from the rules file by `.github/scripts/renamed-events.mts`, and the same test fails when the committed page is out of date.
