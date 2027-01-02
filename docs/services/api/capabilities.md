# Engine capabilities

The UI talks to engines of many builds: a creator's engine is updated when they pull a new image, not when the UI ships. Before the UI shows a feature that needs engine support, it has to know whether the connected engine has it.

Releases are semver tags (`v0.x.y`), and `getEngineInfo().version` reports the running one, but a version alone is a poor gate: a build from source or a branch reports `dev`, and a UI that compares versions has to know which release shipped every feature it uses. Probing a method and parsing `'x' is not a function.` from the RPC error only works for whole methods, not for new options on an existing one, and it costs a failed call. Hard-coded feature flags in the UI go stale the moment an engine is updated.

Instead the engine lists what it supports.

## The method

```ts
getEngineCapabilities(): Promise<{ schema: 1; capabilities: string[] }>
```

- `capabilities` is a sorted, unique list of capability ids.
- `schema` versions the response shape, not the engine. It changes only if the response stops being a flat list of ids.
- An id's presence means the engine supports that feature. There is no negative form: a missing id means unsupported.

The public `GET /health` body carries the same list as `capabilities.enabled` (see [deployment.md](../../operations/deployment.md)), for checking an engine's features from outside without a registered client. The UI gates on `getEngineCapabilities`, not on `/health`.

The ids are defined in one place, `ENGINE_CAPABILITIES` in `shared/clients/typescript/api/capabilities.ts` (exported from `@woofx3/api`). The engine route returns exactly those values, less the ids in `UNADVERTISED_ENGINE_CAPABILITIES`, so the list cannot drift from the build that serves it. An id is declared but not advertised when clients need to name it while this build does not support it: a shared contract that lands before the engine implements it, or an older protocol the engine no longer serves.

A few ids describe how the engine is run rather than what its build can do. They are listed in `HOSTING_ENGINE_CAPABILITIES` with the hostings that advertise each, and an engine advertises one only when its deployment declares one of those hostings with `WOOFX3_HOSTING` (`managed`, `self` or `local`; the same value `getEngineInfo().hosting` reports). With `WOOFX3_HOSTING` unset the engine advertises none of them, and `getEngineInfo()` has no `hosting` field. Any other value stops the api at startup.

## Rules

1. **A PR that adds a UI-visible engine feature adds its capability id in the same PR.** That covers a new RPC method, a new option or behavior on an existing method that the UI must know about before using, and a new engine-native workflow action or trigger the UI offers in a picker. Add the entry to `ENGINE_CAPABILITIES` with a comment naming the feature and its methods, and add a row to the table below with Since `unreleased`.
2. **Ids are `<area>.<feature>`**, lower camelCase within each part (`clients.pairing`). Once shipped, an id never changes meaning and is never reused. A behavior change clients must tell apart gets a new id.
3. **Ids are not removed while any supported UI still gates on them.** Removing an id tells the UI the feature is gone.
4. **The UI ignores ids it does not know.** A newer engine may list features an older UI has never heard of.
5. **Capabilities describe the engine, not platforms.** An id names a generic engine feature: an RPC on the engine API, an option on one, an engine-native workflow action or trigger, or a host extension module code calls (`ctx.obs`), which a platform module needs the engine to provide before it can install. Platform features (Twitch actions, stream info, ads, OBS scene lists read through a module) live in platform modules and are discovered through the module and action catalog (`getModules`, the action catalog from `getActions`, and manifest field option sources resolved by `dispatchFieldOptionsRequest`), which already reflects exactly what is installed. They get no capability id: the engine build does not decide whether a creator has the Twitch module installed, and an id for it would advertise something the engine cannot promise. The engine's own Twitch methods (`twitch*`, served by the built-in Twitch adapter rather than a module) are engine API methods, and get ids like any other.
6. **Capabilities describe the build, not a plan.** An engine reports and serves every capability its build has, whoever hosts it and whatever plan its owner is on. The hosting ids above are the one exception to "whoever hosts it", and they gate no feature of the build: they tell a client how to reach and manage the engine. The engine does not enforce plans: a self-hosted engine of the same build would have the feature anyway, so a gate inside the engine would bind only the managed engines we host, and only against their own owners. Plans are enforced where the engine is not: in the dashboard (woofx3-ui `docs/developers/patterns/entitlements.md`), in cloud services, and in the resources a managed engine is provisioned with.

## Capability ids

Since is the first release whose engine advertised the id, and `unreleased` until one does. Nobody writes it by hand: a new row leaves it `unreleased`, and the release job runs `.github/scripts/capability-since.mts` with the tag it is cutting, which records that tag for every id the release ships, in the same commit as the release's `CHANGELOG.md` entry. The script reads the release tags in git, so running it locally (`node .github/scripts/capability-since.mts`) fills any value a release has already settled. A recorded value never changes.

| Id | Since | Feature |
|---|---|---|
| `analytics.freeTrials` | v0.101.0 | Free trials: `getAnalyticsSettings` and `setAnalyticsSettings`, whose `countFreeTrials` says whether the start of a free trial counts as a sub, and `isFreeTrial` on the sub events. An engine without the id counts every trial. See [Analytics](../db/analytics.md#free-trials) |
| `callbacks.eventsTarget` | v0.68.0 | Events targets: `registerClient`'s `eventsUrl` and `eventsToken`, and `setEventsTarget`. A client with a target gets its events in batches there instead of on its callback URL. See [Events targets](./engine-callbacks.md#events-targets) |
| `catalog.categories` | unreleased | How entries are offered: `category`, `resourceKind`, `internal`, `lookup`, `alsoOutsideApp`, `icon` and `label` on triggers and actions, the bundled triggers for events several platforms send, and conditions on `${trigger.platform}` and, in a wait, `${event.platform}`. See [Categories](../../contracts/categories.md) |
| `clients.apiKeys` | v0.105.0 | API keys: `createApiKey`, `listApiKeys` and `revokeApiKey`, and clients limited to their scopes, whose calls outside them are refused with the `ScopeRefused` marker. See [API keys](./api-keys.md) |
| `clients.deviceLogin` | v0.106.0 | Device login: a program outside a browser starts a pairing of kind `device` with the scopes it asks for, and claims an API key once a client approves it; approvers see each pairing's `kind` and `scopes`. Advertised whatever the hosting. See [Device login](./pairing.md#device-login) |
| `clients.pairing` | v0.50.1 | Browser pairing for a local or self-hosted engine: the gateway's `startPairing`, `claimPairing` and `cancelPairing`, `ping().pairing`, an approver's `lookupPairing`, `decidePairing` and `listPendingPairings`, the `client.pairing.started` event, and paired clients bound to the origin they paired from. Advertised only when `WOOFX3_HOSTING` is `local` or `self` (see `HOSTING_ENGINE_CAPABILITIES` above). See [Browser pairing](./pairing.md) |
| `databases.records` | v0.67.0 | Databases: the `database` resource kind, `listDatabaseRecords`, `getDatabaseRecord`, `createDatabaseRecord`, `updateDatabaseRecord`, `deleteDatabaseRecord`, `listPublicDatabaseRecords`, the `database.record.changed` event, and the `database.insert`, `database.update` and `database.get` workflow actions |
| `engine.localMode` | v0.35.0 | This engine runs on the streamer's own machine under the desktop app: its deployment sets `WOOFX3_HOSTING=local`, and `getEngineInfo().hosting` is `local`. Advertised only by such an engine (see `HOSTING_ENGINE_CAPABILITIES` above) |
| `events.envelope` | v0.86.0 | Stamped events: every event the engine publishes carries the `origin`, `occurredat` and `dataschema` envelope extensions, and `simulated` and `platformeventid` where they apply. See [CloudEvents](../../contracts/cloudevents/index.md#envelope-extensions) |
| `events.maxEventAge` | v0.85.0 | Event freshness: a workflow trigger's `maxEventAge`. An event older than the freshness window when it arrives starts no run and raises no alert, and a trigger may replace the window with its own duration or `never`. An engine without the id keeps the field in the definition and ignores it. See [Event freshness](../workflow/execution.md#event-freshness) |
| `events.canonicalNames` | v0.87.0 | Canonical event names: every event the engine publishes, and every trigger and stored event name, uses the one grammar (`follow.received`, `subscription.started`), and command subjects use their new names. An engine without the id publishes names from before the grammar |
| `marketplace.licenseKeys` | v0.70.0 | Licensed marketplace installs: `installMarketplaceListing` takes a `licenseKey`, or claims the listing itself (anonymously for a free listing with no `buyerToken`), downloads with the key and the engine's install id, keeps the key on the installed module, and answers `payment_required` with the purchase `intent`; `getInstalledModuleLicense` reads the kept key back. See [Marketplace installs](./marketplace-install.md) |
| `marketplace.bundleLicenseKeys` | v0.72.0 | Licensed bundle installs: `installMarketplaceBundle` claims the overlay or alert listing (anonymously for a free listing with no `buyerToken`) and downloads its bundle from `GET /catalog/{id}/bundle` with the license key and the engine's install id. See [Installing a bundle](./marketplace-install.md#installing-a-bundle) |
| `moderation.config` | v0.66.0 | Chat moderation: `getModerationConfig`, `setModerationConfig` and `listModerationActions`, and a connectors host that runs the config on chat. See [Chat moderation](../connectors/chat/moderation.md) |
| `modules.commandConflicts` | v0.104.0 | `commandDecisions` on module installs and `commandConflicts` on `module.install_failed`: a module command whose name is taken stops the install for the streamer to decide. See [Command names already taken](../barkloader/installing-modules.md#command-names-already-taken) |
| `platforms.access` | v0.93.0 | `getPlatformAccess`: each platform's state and actions with the scopes the caller's link was granted, and the `chat.shoutout` gateway action. A client resolves which user actions to offer from it. See [Platform gateway](../../contracts/platform-gateway.md#offering-actions-getplatformaccess) |
| `scenes.previewView` | v0.68.3 | Scene preview version switching: the scene overlay framed by the editor follows the `view` named in its layout messages, switching between the published scene and the draft in place, so its widgets are not reloaded |
| `workflows.groups` | v0.65.0 | Workflow groups (alert groups): `listWorkflowGroups`, `createWorkflowGroup`, `updateWorkflowGroup`, `deleteWorkflowGroup`, `setWorkflowGroupEnabled`, `addWorkflowGroupMembers` and `removeWorkflowGroupMembers`, the `workflow_group.{created,updated,deleted}` events, and `groupIds` on workflows. See [Workflow groups](../workflow/api.md#workflow-groups) |
| `workflows.simulatedRun` | unreleased | Simulated runs: the `simulated` option of `triggerWorkflowByName`, which runs a workflow from sample data with its event marked as a simulation. Declared but not advertised yet. See [Simulated runs](../workflow/execution.md#simulated-runs) |

A test in `api/tests/engine-capabilities.test.ts` fails if an id in `ENGINE_CAPABILITIES` has no row here, or its row has no Since value (a release tag or `unreleased`).

## The fleet record

Which release each managed engine runs, and which capability ids it advertises, is kept by the maintenance service (it owns fleet state) in one row per engine, updated in place. Nothing polls `GET /health`: the engine reports.

- **Report.** An engine ships one `engine.capabilities.reported` event with `{ version, schema, enabled }` (the same values `GET /health` advertises) to its events target when it starts and when a client sets its events target, which usually happens after startup. It goes to events targets only, never to a dashboard's callback URL or event stream, and uses the events token the engine already has. The maintenance service files it and does not pass it on to the dashboard.
- **Lossy by design.** The shipper drops the oldest envelope when a target's buffer is full, so a report can be lost; the next start or target change sends another. A report that is old is unknown, not unsupported: a stopped or hibernated engine keeps its last report and its report time, and the maintenance report separates "stale" from "lacks the id".
- **Who is tracked.** Managed engines that have an events target. Self-hosted and local-mode engines are not, so a zero count of engines lacking an id is no proof for them: they upgrade on their own schedule.
- **Untrusted.** The id list is whatever the engine says. The maintenance service checks its schema version and size and stores ids it does not know, but never decides anything about security from them.
- **What reads it.** `engineSupports(engineId, capabilityId)` in the maintenance service answers false for an engine that never reported, and a report lists the engines that lack an id, the count per version and the engines not heard from for a number of days.

An id's check can be retired once the maintenance report shows no managed engine lacking it, no stale engine whose last report predates its Since release, and every self-hosted release that is still supported is at or after Since. `events.envelope` gates enabling the `proxy` event transport, so that is the first reader of this record; it is temporary until the report shows the fleet at or past the release that advertises it.

## Retiring a check

A capability check is temporary: a client gates on an id only until every engine it supports has it. Since says when that is. Once every engine in use runs a release at or after an id's Since, clients drop the check and its fallback for an older engine. Only after no supported client still checks the id (rule 3) does it leave `ENGINE_CAPABILITIES` and this table: a client that still checked it would otherwise take the engine for one that lacks the feature.

## Retired ids

These ids were declared and are no longer: every engine has the feature, and no client gates on it. Under rule 2 none is ever reused.

`alerts.compositionLayout`, `alerts.history`, `alerts.overview`, `alerts.queueControls`, `alerts.queueState`, `analytics.aggregates`, `analytics.gauges`, `analytics.sessionEvents`, `analytics.sessions`, `assets.sizedUploads`, `compositions.alerts`, `compositions.preview`, `config.bundles`, `engine.eventStream`, `events.log`, `marketplace.catalog`, `modules.files`, `modules.localEndpointCalls`, `modules.localEndpoints`, `modules.marketplaceInstall`, `modules.oauth`, `modules.resourceInstall`, `modules.resourceKinds`, `modules.storageUsage`, `obs.control`, `obs.status`, `platform.gateway`, `scenes.behaviors`, `scenes.editorSessions`, `scenes.editorSync`, `scenes.repair`, `scenes.snapshots`, `twitch.ads`, `twitch.chat`, `twitch.clips`, `twitch.dashboardTokens`, `twitch.deviceLogin`, `twitch.linkRead`, `twitch.moderation`, `twitch.pins`, `twitch.streamInfo`, `ui.settings`, `userPages.formSubmissions`, `widgets.themes`, `workflow.catalog`, `workflow.conditionListReferences`, `workflow.delayWait`, `workflow.dryRun`, `workflow.expressionFunctions`, `workflow.health`, `workflow.realCancel`, `workflow.runDetail`, `workflow.runSnapshots`, `workflow.testRunOptions`, `workflow.viewerFacts`, `workflow.widgetVisibility`.
