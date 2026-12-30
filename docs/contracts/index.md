# Contracts

A contract is a shape two components agree on: an event, a request and reply, a
manifest, a rule table. This section holds the contracts that more than one
engine service depends on. A service's own pages link here for the contracts it
implements or consumes, and describe only what is particular to the service.

[The contract standard](./standard.md) says how every contract is written, generated and
checked. The pages below are the contracts themselves.

## Engine contracts

| Contract | Owner | Who uses it | Source | Page |
| --- | --- | --- | --- | --- |
| CloudEvents envelope and subjects | `woofx3` | every service that touches the bus | `shared/contracts/common/cloudevents.yaml` and the message documents below | [CloudEvents](./cloudevents/index.md) |
| Message contracts (scene, barkloader, heartbeat, session, stream, stream status, module storage, outbox, workflow) | `woofx3` | api, barkloader, connectors, db, sceneManager, workflow | `shared/contracts/<name>/openapi.yaml` | [Message contracts](./cloudevents/message-contracts.md) |
| Streaming platform events | `woofx3` | connectors publish; api, workflow, db and sceneManager consume | `shared/contracts/stream/openapi.yaml` | [Streaming platform events](./cloudevents/platform-events.md) |
| Command and action execution | `woofx3` | workflow and api request; connectors and barkloader act | `shared/contracts/` and the CloudEvents subjects | [Command and action execution](./cloudevents/command-execution.md) |
| Twitch API commands | `woofx3` | api, workflow and barkloader request; connectors act | the CloudEvents subjects | [Twitch API commands](./cloudevents/twitch-api-commands.md) |
| Engine control and engine-internal subjects | `woofx3` | api and the services it controls | the CloudEvents subjects | [Engine control subjects](./cloudevents/engine-control.md), [Engine-internal subjects](./cloudevents/engine-subjects.md) |
| Module manifest | `woofx3` | barkloader parses and installs; api stores; the UI authors | `barkloader/lib_module` and the manifest schema | [Module manifest](./module-manifest/index.md) |
| Platform gateway | `woofx3` | connectors serve it; api, workflow and the chat dispatcher call it | `shared/common/contracts/platform-gateway.json` | [Platform gateway](./platform-gateway.md) |
| Companion gateway | `woofx3` | connectors serve it; barkloader's sandbox reaches it | `shared/common/contracts/companion-gateway.json` | [Companion gateway](../services/connectors/companion/gateway.md) |
| Companion module requests | `woofx3` | module code requests; connectors answer | the companion gateway contract | [Companion module requests](./companion-module-requests.md) |
| Event rules | `woofx3` | api, barkloader, connectors, db, sceneManager and workflow classify events with it | `shared/common/contracts/event-rules.json` | [Event rules](./event-rules.md) |
| Categories and topics | `woofx3` | manifests name a topic; barkloader checks it; the UI places entries with it | `shared/common/contracts/categories.json` | [Categories and topics](./categories.md) |
| Engine integrity | `woofx3` | every place module code can ask the engine to act | a rule, not a schema | [Engine integrity](./engine-integrity.md) |

## Contracts owned elsewhere

These are owned by other repositories and are listed so the whole map is in one place.
Each owner documents its own.

| Contract | Owner | Source | Documented in |
| --- | --- | --- | --- |
| Maintenance API | `woofx3-maintenance` | route definitions, `openapi/maintenance.json` | the repository's `CLAUDE.md` |
| Operators' billing API | `woofx3-maintenance` | route definitions, `openapi/billing.json` | the repository's `CLAUDE.md` |
| Ops API | `woofx3-ui` | `convex/lib/ops/contract.ts`, `openapi/ops.json` | the UI's `docs/developers/patterns/ops-api.md` |
| Marketplace API | `woofx3-marketplace-api` | `openapi/marketplace.yaml`, embedded and checked against every request | the repository's `CLAUDE.md` |

## Generated or hand-written

Most engine contracts have one source file and generated code in each consuming
language: types, validators and clients are never written by hand. The
engine-integrity page and the module manifest's prose are the exceptions that
describe rules rather than shapes. The standard explains the mechanisms, the CI
check and the run-time check: see [The contract standard](./standard.md).

## Libraries that carry contracts

The code that implements a contract in each language lives in a shared
library. See [Libraries](../libraries/index.md): the
[CloudEvents library](../libraries/cloudevents.md), the
[module SDK](../libraries/module-sdk.md) and the
[contract runtimes](../libraries/contract-runtimes.md).
