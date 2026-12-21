# WoofX3 Engine

The engine is the part of WoofX3 that runs on a streamer's machine or a hosted instance:
a set of services that watch the stream, run workflows and modules, and serve overlays and
the dashboard's API. These pages describe how it works and how its parts fit together. For
using WoofX3, read the [Guide](https://docs.woofx3.tv/); for building modules, the
[Developers](https://docs.woofx3.tv/developers/) docs.

## Services

| Service | Owns | Language |
| --- | --- | --- |
| [api](./services/api/index.md) | The public RPC surface for the dashboard and other clients, webhooks, logs | TypeScript |
| [Barkloader](./services/barkloader/index.md) | Module install, storage and sandboxed execution | Rust |
| [Connectors](./services/connectors/index.md) | Connections to Twitch, OBS and other platforms, and the platform gateway | TypeScript |
| [Database proxy](./services/db/index.md) | All persistent data, permissions and the outbox | Go |
| [Message bus](./services/message-bus/index.md) | The NATS server every service publishes and subscribes on | Go |
| [Scene manager](./services/scene-manager/index.md) | Scenes, alerts, widget frames and assets for overlays | TypeScript |
| [Workflow engine](./services/workflow/index.md) | Workflow definitions, triggers and runs | Go |
| [Edge](./services/edge/index.md) | The one public port, routing to the api and scene manager | Caddy |
| [Orchestrator](./services/orchestrator/index.md) | Starting, ordering and supervising the others | Go |

[Services](./services/index.md) shows how they talk to each other and in what order they start.

## Libraries

Code shared across services lives once per language: the runtime, logging, configuration,
CloudEvents, and the clients that reach the bus, db-proxy and Barkloader. See
[Libraries](./libraries/index.md).

## Contracts

The shapes services agree on: the CloudEvents envelope and subjects, the module manifest,
the platform gateway, event rules and the rule that modules request while the engine acts.
They are generated from one source each and checked in CI. See
[Contracts](./contracts/index.md) and [the contract standard](./contracts/standard.md).

## Operations

- [Deploying the engine](./operations/deployment.md): ports, the public listener, secrets,
  readiness, supervision and module storage
- [Releases](./operations/releases.md)
- [Event names in stored data](./operations/canonical-event-names.md)
- [This docs site](./operations/docs-site.md)

## Good places to start

- [Engine integrity](./contracts/engine-integrity.md): modules request, the engine acts
- [CloudEvents](./contracts/cloudevents/index.md): the inter-service message format
- [Engine capabilities](./services/api/capabilities.md): how a client learns what an engine supports
- [Engine callbacks](./services/api/engine-callbacks.md): how the engine reaches its clients
- [Adding a platform integration](./services/connectors/adding-a-platform.md)
