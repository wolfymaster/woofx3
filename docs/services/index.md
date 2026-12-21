# Services

The engine is a set of services supervised together. Each owns one concern and talks to
the others over the message bus or a typed RPC; none reaches into another's data. The
list below is `build/config/services.json`, the file the orchestrator starts services
from.

| Service | Owns | Language | Page |
| --- | --- | --- | --- |
| [api](./api/index.md) | The engine's public RPC surface for the dashboard and other clients, webhooks, log access, readiness | TypeScript (Bun) | [api](./api/index.md) |
| [barkloader](./barkloader/index.md) | Module install, storage and sandboxed execution of module code | Rust | [Barkloader](./barkloader/index.md) |
| [connectors](./connectors/index.md) | The connections to Twitch, OBS and other platforms and local apps, and the platform gateway | TypeScript (Bun) | [Connectors](./connectors/index.md) |
| db-proxy (and its `migrate` step) | All persistent data: the system database, module storage, permissions, the outbox | Go | [Database proxy](./db/index.md) |
| message-bus | The NATS server every service publishes and subscribes on | Go (embedded NATS) | [Message bus](./message-bus/index.md) |
| sceneManager | Scenes and alerts as served to overlays and the editor, widget frames, assets | TypeScript (Bun) | [Scene manager](./scene-manager/index.md) |
| wooflow | Workflow definitions, triggers and runs | Go | [Workflow engine](./workflow/index.md) |
| edge | The engine's one public port, routing to the api and sceneManager | Caddy | [Edge](./edge/index.md) |
| orchestrator | Starting, ordering, health-checking and stopping the rest | Go | [Orchestrator](./orchestrator/index.md) |

## Who talks to whom

```
                       dashboard, OBS, browsers
                                 |
                              [ edge ]  :8080 (the only public listener)
                         /api, /health, /ready, /logs      everything else
                                 |                              |
                              [ api ]                    [ sceneManager ]
                                 |                              |
     +-----------+---------------+------------+-----------------+----------+
     |           |               |            |                 |          |
 [barkloader] [wooflow]    [connectors]    message bus        [ db-proxy ]
     |           |               |         (NATS, CloudEvents)       |
     +-----------+---------------+------------+                 system database,
                                                                 module storage
```

- **State.** db-proxy is the only service that opens a database. Every other service
  reads and writes through its Twirp RPC, authenticated with the engine's service token.
  db-proxy also writes events for changes in its own transaction and publishes them
  to the bus from a worker, so consumers learn of a change after it is stored.
- **Events.** Services do not call each other for things that happened. They publish a
  CloudEvent on a subject and whoever cares subscribes. The envelope and subjects are the
  [CloudEvents contract](../contracts/cloudevents/index.md); each message's shape is in
  [Message contracts](../contracts/cloudevents/message-contracts.md).
- **Requests.** Some subjects are request and reply: the platform gateway, OBS control,
  the companion gateway. The service that answers owns the contract and documents it.
- **Modules.** Module code runs only inside barkloader's sandbox. It requests and the
  engine acts, see [Engine integrity](../contracts/engine-integrity.md).
- **Clients.** Every service reaches another through the shared client for it, see
  [Clients](../libraries/clients.md).

## Start order

The orchestrator starts a service once the services it depends on are up and, where the
service declares a health endpoint, answering. `migrate` is a run-once step that must
exit successfully first.

| Service | Starts after | Health endpoint |
| --- | --- | --- |
| migrate | nothing | exits 0 |
| message-bus | nothing | none declared |
| db-proxy | migrate | none declared |
| barkloader | message-bus, db-proxy | none declared |
| connectors | message-bus, db-proxy | `/health` |
| sceneManager | message-bus, db-proxy | `/health` |
| wooflow | message-bus, db-proxy | none declared |
| api | message-bus, db-proxy, barkloader | `/ready` |
| edge | api, sceneManager | none declared |

How ports are chosen, the loopback rule and the readiness answer are in
[Deploying the engine](../operations/deployment.md). Everything that is not the edge
listens on `127.0.0.1` only.

## Beyond the engine

The [Guide](https://docs.woofx3.tv/) and [Developers](https://docs.woofx3.tv/developers/)
sites cover the dashboard and building modules. The engine side of modules is the
[module SDK](../libraries/module-sdk.md) and the
[module manifest](../contracts/module-manifest/index.md).
