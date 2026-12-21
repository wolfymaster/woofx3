# Message bus

The message bus is an embedded NATS server (`services/nats`), a small Go program that
starts `nats-server` with the engine's configuration. Services publish and subscribe on it
instead of calling each other, and every message is a CloudEvent. It runs without JetStream,
so nothing on it outlives a restart.

## Listeners

| Listener | Port setting | Used by |
| --- | --- | --- |
| WebSocket | `WOOFX3_MESSAGEBUS_WEBSOCKET_PORT` | every engine service (`WOOFX3_MESSAGEBUS_URL`, `ws://127.0.0.1:<port>`) |
| TCP | `WOOFX3_MESSAGEBUS_SERVER_LISTENING_PORT` | the `nats` command line tool and the development compose file; can be turned off |

Both listen on `WOOFX3_MESSAGEBUS_HOST`, `127.0.0.1` by default, and have no default
port: the orchestrator assigns them (see
[Service ports](../../operations/deployment.md#service-ports)) and the server refuses to
start without them.

## Access

The server is locked down by default. Every client must present the engine's message bus
token on both listeners, WebSocket upgrades from other web pages are refused, and a
setting it does not recognise stops startup rather than leaving hardening off. The
settings, the clients that read the token and what each refusal means are in
[Message bus hardening](../../operations/deployment.md#message-bus-hardening).

## Health

The server counts as started when `ReadyForConnections` answers within 5 seconds;
otherwise it exits with an error. Services publish heartbeats on the bus
(`com.woofx3.heartbeat`), and the api reads barkloader's to answer `/ready`. See the
heartbeat messages in [Message contracts](../../contracts/cloudevents/message-contracts.md)
and [Runtime](../../libraries/runtime.md).

## Features

The bus is infrastructure and has no feature pages of its own. What travels on it is
documented per contract, below.

## APIs and contracts

| Surface | Where it is defined | Page |
| --- | --- | --- |
| Envelope and subject names | `shared/contracts/common/cloudevents.yaml` | [CloudEvents](../../contracts/cloudevents/index.md) |
| Messages on each subject | `shared/contracts/*/openapi.yaml` | [Message contracts](../../contracts/cloudevents/message-contracts.md) |
| Engine-internal subjects | | [Engine-internal subjects](../../contracts/cloudevents/engine-subjects.md) |
| Clients | `shared/clients/golang/nats`, `shared/clients/typescript/nats` | [Clients](../../libraries/clients.md#message-bus) |
