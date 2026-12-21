# Clients

A client is the one way code in a language reaches another service. A service
never hand-writes a second client for a service that has one here. Some clients are
generated from the owner's protobuf definitions; the rest are written by hand and
kept in step across languages (see [Contracts](../contracts/index.md) for how).

## Message bus

| Language | Package | Notes |
| --- | --- | --- |
| Go | `github.com/wolfymaster/woofx3/clients/nats` (`shared/clients/golang/nats`) | `CreateMessageBus`, then `Publish`, `Subscribe`, `Request` and `SubscribeWithReply`. Reconnects without limit, with jitter, and subscriptions survive a bus restart. |
| TypeScript | `@woofx3/nats` (`shared/clients/typescript/nats`) | `createMessageBus`, plus `RequestError`, `TimeoutError` and `NoRespondersError` for failed requests. |
| Rust | `barkloader/app/src/services/nats.rs` | Barkloader's own wrapper over `async-nats`. |

Every client sends the engine's message bus token. The token and the listener
settings are in [Message bus](../services/message-bus/index.md#access).

## db-proxy

[db-proxy](../services/db/index.md) is the only service that opens the database. Its
protobuf definitions (`db/proto/v1`) generate a Twirp client in each language:

| Language | Package |
| --- | --- |
| Go | `github.com/wolfymaster/woofx3/clients/db` (`shared/clients/golang/db`) |
| TypeScript | `@woofx3/db` (`shared/clients/typescript/db`), which adds the service-token header and RPC metrics |
| Rust | the `woofx3` crate (`shared/clients/rust/db`), on `woofx3-twirp` (`shared/clients/rust/twirp`) |

The generated files are never edited. After changing a proto, run `bun run generate`
in `db/` and rebuild every consumer.

## Barkloader

Calls to a module function go over Barkloader's WebSocket: Go
(`shared/clients/golang/barkloader`) and TypeScript (`@woofx3/barkloader`,
`shared/clients/typescript/barkloader`). Both are written by hand and send the engine
secret as a bearer header on the upgrade request, never in the URL. The wire is
described in the [Barkloader API](../services/barkloader/api.md).

## Engine API

`@woofx3/api` (`shared/clients/typescript/api`) holds the types and helpers for the
[api service's](../services/api/index.md) RPC surface: the engine client, capabilities,
engine events, logs, the module manifest types, pairing, the workflow definition and
the marketplace catalog. The UI and other TypeScript callers import it.

## Scene

`@woofx3/scene` (`shared/clients/typescript/scene`) is the composition model behind
scenes and alerts, in three parts: `model` (the document, its type registry and timeline),
`editor` (the headless editor) and `runtime` (the overlay renderer). The
[scene manager](../services/scene-manager/index.md) uses it. Its tests are in `tests/`.

## Twitch

`woofx3-twitch-client` (`shared/clients/typescript/twitch`) builds a Twurple API client
and EventSub listener for the linked Twitch account. `selectStrategy` decides who renews
its token: the engine refreshes a token its own Twitch app issued, and a token a
dashboard's app issued is requested from that dashboard over the bus (`requestTokenOverNats`).

## Other clients

The [module SDK](./module-sdk.md) and the [widget host](./widget-host.md) are
clients too and have their own pages.
