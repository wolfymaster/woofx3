# Libraries

Code that more than one service uses lives under `shared/`, once per language, so
logging, configuration, process lifecycle and the bus and RPC clients are never
written twice in one language. A service imports a library; it does not copy it.

- `shared/common/<language>/` holds the libraries every service builds on.
- `shared/clients/<language>/` holds the clients that reach another service.
- `shared/contracts/` and `shared/common/contracts/` hold the contract sources the
  generated code in these libraries comes from. See [Contracts](../contracts/index.md).

## Common libraries

| Library | Language | Path | What it provides | Page |
| --- | --- | --- | --- | --- |
| Runtime | Go, TypeScript, Rust | `shared/common/golang/runtime`, `shared/common/typescript/runtime`, `shared/common/rust/runtime` | Service lifecycle, dependency start order, health monitoring, graceful shutdown | [Runtime](./runtime.md) |
| Logging | Go, TypeScript, Rust | `shared/common/golang/logging`, `shared/common/typescript/logging`, `shared/common/rust/logging` | The service logger, file transport, redaction and OpenTelemetry export | [Logging](./logging.md) |
| Configuration | Go | `shared/common/golang/config` | Finding and merging `.woofx3.json`, `.env` and the environment | [Configuration](./configuration.md) |
| CloudEvents | Go, TypeScript, Rust | `shared/common/golang/cloudevents`, `shared/common/typescript/cloudevents`, `shared/common/rust/cloudevents` | The envelope, subjects and typed events | [CloudEvents library](./cloudevents.md) |
| Event rules | Go, TypeScript, Rust | `shared/common/golang/eventrules`, `shared/common/contracts/eventrules`, `shared/common/rust/eventrules` | The runtime for [event rules](../contracts/event-rules.md) | [Contract runtimes](./contract-runtimes.md) |
| Messages | Go | `shared/common/golang/messages` | Generated types and validators for the message contracts | [Contract runtimes](./contract-runtimes.md) |
| Platform gateway | Go | `shared/common/golang/platformgateway` | The Go side of the [platform gateway](../contracts/platform-gateway.md) contract | [Contract runtimes](./contract-runtimes.md) |
| Conditions | Go | `shared/common/golang/conditions` | The operators a condition may use, shared by workflow and db | [Common utilities](./common-utilities.md) |
| HTTP guards | TypeScript | `shared/common/typescript/http` | Host and Origin checks and constant-time secret comparison | [Common utilities](./common-utilities.md) |
| Integrations | TypeScript | `shared/common/typescript/integrations` | Integration ids and the enabled-setting key | [Common utilities](./common-utilities.md) |
| Command templates | TypeScript | `shared/common/typescript/templates` | Parsing a command's argument pattern | [Common utilities](./common-utilities.md) |
| Maximum event age | TypeScript | `shared/common/typescript/max-event-age.ts` | Parsing a trigger's `maxEventAge` | [Common utilities](./common-utilities.md) |

## Clients

| Client | Language | Path | Reaches | Page |
| --- | --- | --- | --- | --- |
| NATS | Go, TypeScript | `shared/clients/golang/nats`, `shared/clients/typescript/nats` | The message bus | [Clients](./clients.md#message-bus) |
| db-proxy | Go, TypeScript, Rust | `shared/clients/golang/db`, `shared/clients/typescript/db`, `shared/clients/rust/db`, `shared/clients/rust/twirp` | db-proxy, generated from its protobuf definitions | [Clients](./clients.md#db-proxy) |
| Barkloader | Go, TypeScript | `shared/clients/golang/barkloader`, `shared/clients/typescript/barkloader` | Barkloader's function API | [Clients](./clients.md#barkloader) |
| Engine API | TypeScript | `shared/clients/typescript/api` | The api's RPC surface, for the UI and other callers | [Clients](./clients.md#engine-api) |
| Scene | TypeScript | `shared/clients/typescript/scene` | The composition model, editor and overlay renderer | [Clients](./clients.md#scene) |
| Twitch | TypeScript | `shared/clients/typescript/twitch` | Twitch's API and EventSub through the engine's token | [Clients](./clients.md#twitch) |
| Module SDK | TypeScript | `shared/clients/typescript/module-sdk` | The module author's side of the sandbox | [Module SDK](./module-sdk.md) |
| Widget host | TypeScript | `shared/clients/typescript/widget-host` | The host side of a widget | [Widget host](./widget-host.md) |
