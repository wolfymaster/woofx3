# Edge

The edge is the engine's one public listener. It is Caddy, started by the orchestrator as
the `edge` service, and it routes by path to the two services that serve browsers: the api and
the scene manager. Every other process in the engine listens on loopback only.

It is needed where a host gives an engine one port and one domain, as Railway does. An
engine behind a tunnel or reverse proxy points that at the edge's port and reaches both
apps at one origin.

## Routing

The edge listens on `$PORT`, `8080` when unset, and is configured by
`build/config/Caddyfile.edge`:

| Path | Goes to |
| --- | --- |
| `/api`, `/api/*`, `/health`, `/ready`, `/logs/*` | the [api](../api/index.md) |
| everything else | the [scene manager](../scene-manager/index.md): overlays, the `/events` stream, assets, the upload relay |

Responses are proxied unbuffered, so event streams and WebSocket frames arrive as they are
written. The two upstream ports come from `WOOFX3_API_PORT` and
`WOOFX3_SCENE_MANAGER_PORT`, which the orchestrator hands the edge as it does every
service. There is no fallback: an edge started without them has nothing to proxy to.

The admin endpoint is off, because nothing reconfigures the edge at run time, and automatic
HTTPS is off, because TLS ends in front of the engine.

## Packaging

The container image includes Caddy. A release archive ships `Caddyfile.edge` but not Caddy,
and the orchestrator skips a `binary` service whose file is not installed, so an archive
runs its services directly. The edge declares no health endpoint and starts once the api
and scene manager are up (the api declares `/ready`). See
[One public port](../../operations/deployment.md#one-public-port) and
[Startup](../../operations/deployment.md#startup).

## Features

The edge has no features beyond routing.

## APIs and contracts

Its contract is the path table above. Host and Origin checks are done by the services
behind it, not the edge: see
[Host and Origin checks](../../operations/deployment.md#host-and-origin-checks).
