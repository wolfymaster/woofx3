# api

The api is the engine's front door for clients: the dashboard, the desktop app and other
programs talk to it, and it reaches the rest of the engine on their behalf. It is a Bun
service (`api/`) built on Cap'n Web RPC, and `/api` accepts both HTTP batch requests and a
WebSocket.

It owns no data. Reads and writes go through [db-proxy](../db/index.md); things that
happen are published on the [message bus](../message-bus/index.md).

## What it serves

| Path | What it is |
| --- | --- |
| `/api` | The RPC surface (HTTP batch and WebSocket). Methods are grouped by route file under `api/src/routes/`: workflows, commands, modules, resources, scenes, alerts, marketplace, pairing and more. |
| `/webhooks/barkloader/processing` | Where barkloader reports a module's processing result. |
| `/ready` | Readiness: db-proxy answers, the database is migrated and barkloader is past its boot work. See [Readiness and version](../../operations/deployment.md#readiness-and-version). |
| `/health` | Liveness, with the engine's name, version, uptime, whether the stream is live and its capabilities. |
| `/logs/*` | The log stream and export. See [Engine logs](./engine-logs.md). |

Everything above is reached through the [edge](../edge/index.md); the api itself listens on
loopback on the port the orchestrator assigns (`WOOFX3_API_PORT`, see
[Service ports](../../operations/deployment.md#service-ports)). It starts after the
message bus, db-proxy and barkloader.

## Features

| Page | What it covers |
| --- | --- |
| [API keys](./api-keys.md) | Giving a program its own access to an engine, limited to what it needs |
| [Chat commands and groups](./chat-commands.md) | Endpoints and callbacks for managing chat commands and the groups that gate them |
| [Config bundles](./config-bundles.md) | Export, preview and import a creator's setup as one file |
| [Engine capabilities](./capabilities.md) | How a client learns which features an engine supports |
| [Engine callbacks](./engine-callbacks.md) | How the engine reaches its clients: webhooks and the event stream |
| [Engine logs](./engine-logs.md) | Reading and exporting the engine's logs |
| [Engine settings](./engine-settings.md) | Settings the UI configures, such as asset base URLs |
| [Local UI settings](./local-ui-settings.md) | The dashboard's own data, kept for a dashboard without an account |
| [Marketplace catalog](./marketplace-catalog.md) | Catalog reads through the engine |
| [Marketplace installs](./marketplace-install.md) | Installing a listing by id |
| [Module settings](./module-settings.md) | Reading and writing a module's configuration values |
| [Browser pairing](./pairing.md) | Giving a web app its own client of an engine, or a program its own API key |
| [User page forms](./user-page-forms.md) | How form submissions from public pages reach the engine |

## APIs and contracts

| Surface | Where it is defined | Page |
| --- | --- | --- |
| Engine client (RPC types, helpers) | `@woofx3/api`, `shared/clients/typescript/api` | [Clients](../../libraries/clients.md#engine-api) |
| Events the engine sends to clients | the engine event stream and webhooks | [Engine callbacks](./engine-callbacks.md) |
| Platform gateway (calls it makes to post to a platform) | `shared/common/contracts/platform-gateway.json` | [Platform gateway](../../contracts/platform-gateway.md) |
| Messages it publishes and consumes | `shared/contracts/*/openapi.yaml` | [Message contracts](../../contracts/cloudevents/message-contracts.md) |
| Module manifests it stores | the module manifest | [Module manifest](../../contracts/module-manifest/index.md) |
| Event classification | `shared/common/contracts/event-rules.json` | [Event rules](../../contracts/event-rules.md) |
| Workflow RPC (the UI-facing layer over db-proxy) | `api/src/routes/workflows.ts` | [Workflow API](../workflow/api.md) |
