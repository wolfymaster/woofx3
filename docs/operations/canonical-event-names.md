# Event names in stored data

Every event name follows one grammar (see [Event names](../contracts/cloudevents/index.md#event-names)). The engine publishes, subscribes to and stores those names only. An engine that is upgraded from a database that still holds the names used before the grammar is rewritten by a migration, once, as part of the upgrade.

## Supported upgrade path

An engine at v0.78.0 upgrades straight to the latest release, skipping every release in between. Everything that upgrade needs happens in the database migrations, so no other release has to run first. `events.canonicalNames` (see [Engine capabilities](../services/engine-capabilities.md)) says the engine publishes and stores the grammar's names; a client that depends on them gates on it.

## The stored-name migration

The migration `0083_canonical_event_names` carries its own table of the earlier names and the names that replace them. It does not read the event rules, so later changes to the rules cannot change what it does to an old database. Inside the migration's transaction it rewrites:

| Store | What is rewritten |
|---|---|
| `triggers.event` | The event of a trigger, including family patterns (`command.*.invoked`). |
| `workflow_definitions` | `trigger.event` and the `event` of each wait step, in the typed JSON; text that merely contains an old name (a reply template) is untouched. |
| `commands.actions` | The wait events of a command's actions. |
| `settings` | The event log selection (`eventLog.selection`), shown and hidden names; duplicates collapse. |
| `session_timeline_events.event_type` | One set-based update per old name. |
| `worker_events` | Outbox rows that are still `pending` or `failed`: `event_type` and `nats_subject`. Published rows are history. |

It does not rewrite, on purpose:

- `user_events` and `workflow_executions.trigger_event`: raw input, pruned after 7 days.
- `modules.manifest`: the module's own input; a module declares canonical names.
- `fact_definitions.definition`: it holds trigger ids, not event names.
- `widgets.alert_types`, `module_resource_instances` and `viewer_session_totals`.

A name the table does not know (a third-party event, a name a module published through `publish_event`) is left alone. A wildcard over a retired prefix that expands to several names, and a stored value that does not parse as the expected JSON, are counted in the migration's log line and left alone. The migration is idempotent: a second run changes no row.

The migration is not reversible by a down migration. A database that has run it holds the grammar's names only.

## The earlier journal

Releases before this one kept a journal of every rewrite in the table `event_name_migrations`. Migration `0084_drop_event_name_journal` drops it where it exists; a database that never created it passes.

## Guarding the publishers

`api/tests/bus-name-guard.test.ts` fails when a source file publishes or requests a literal subject that the event rules neither list nor reserve a namespace for, so a misspelled or ungoverned name cannot reach the bus unnoticed.
