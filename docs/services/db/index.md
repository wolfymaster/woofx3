# Database proxy

db-proxy (`db/`) is the only service that opens a database. Every other service reads and
writes through its RPC interface, so there is one place that owns the schema, the
permissions and the rules about stored data. It is a Go service that serves Twirp RPC over
HTTP, and it runs two stores:

- **The system database**, SQLite or Postgres chosen by the scheme of `WOOFX3_DATABASE_URL`.
  Commands, workflows, users, modules, settings, scenes, stream sessions, viewer facts and
  the rest of the engine's data live here, with the permissions that gate commands.
- **Module storage**, a SQLite key-value store that module code reaches as `ctx.storage`.
  `WOOFX3_STORAGE_PATH` is the file; `WOOFX3_STORAGE_REPLICA_URL`, when set, streams it to
  S3-compatible storage with Litestream and restores it when the file is missing.
  See [Module storage](../../operations/deployment.md#module-storage).

The `migrate` step in `build/config/services.json` runs `migrate -cmd up` once before
db-proxy starts. A failed migration stops the engine.

## How callers reach it

- **RPC.** One protobuf file per domain in `db/proto/v1`, each a Twirp service. Clients are
  generated for Go, TypeScript and Rust: see [Clients](../../libraries/clients.md#db-proxy).
  After a proto change, `bun run generate` in `db/` regenerates them.
- **Authentication.** Every call carries the engine's service token as a bearer header, and
  the Host must be allowed. See [The db proxy](../../operations/deployment.md#the-db-proxy)
  for the token, the host list and the request limits.
- **Port.** `WOOFX3_DATABASE_PROXY_PORT`, assigned by the orchestrator, on
  `WOOFX3_DATABASE_PROXY_HOST` (loopback unless set otherwise).
- **Events.** db-proxy's workers publish stored changes to the bus from an outbox, with
  acknowledgement and retry. The outbox messages are in
  [Message contracts](../../contracts/cloudevents/message-contracts.md).

## Features

| Page | What it covers |
| --- | --- |
| [Stream sessions](./stream-sessions.md) | The logical span a broadcast belongs to, stamped on every event |
| [Analytics](./analytics.md) | Turning stream events into per-session and lifetime totals |
| [Viewer facts](./viewer-facts.md) | Per-viewer values defined as data, with their aggregates and segments |

## APIs and contracts

| Surface | Where it is defined | Page |
| --- | --- | --- |
| Twirp RPC | `db/proto/v1/*.proto` | [Clients](../../libraries/clients.md#db-proxy) |
| Outbox events | `shared/contracts/outbox/openapi.yaml` | [Message contracts](../../contracts/cloudevents/message-contracts.md) |
| Event classification (metrics, retention, sessions) | `shared/common/contracts/event-rules.json` | [Event rules](../../contracts/event-rules.md) |
| Conditions it validates on save | `shared/common/golang/conditions` | [Common utilities](../../libraries/common-utilities.md) |

The api pages whose RPCs read and write db-proxy data are the place to look for what a
client can do with it: [Chat commands](../api/chat-commands.md),
[Config bundles](../api/config-bundles.md), [Module settings](../api/module-settings.md),
[Local UI settings](../api/local-ui-settings.md) and [User page forms](../api/user-page-forms.md).
