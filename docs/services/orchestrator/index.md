# Orchestrator

The orchestrator (`build/orchestrator`) is the Go program that runs the engine. Whatever
starts an engine, whether the container entrypoint, the release archive's `start.sh` or
`start.bat`, or a desktop shell, starts the orchestrator, and the orchestrator starts
everything else.

## What it does

1. **Reads `services.json`** from beside the binary. Each enabled entry names a service, its
   dependencies, an optional health endpoint and how to run it. See
   [Services](../index.md#start-order) for the shipped list and order.
2. **Resolves the ports** every service needs, before starting any. A port set in the
   environment, `.env` or `.woofx3.json` is used as is; the rest are free loopback ports
   picked for this run. The scene manager's port is picked once and saved, because it is copied
   into OBS. A port that cannot be bound is reported and never silently replaced. See
   [Service ports](../../operations/deployment.md#service-ports).
3. **Resolves the engine's secrets**, generating each on first run and keeping it under the
   data directory unless the operator supplied one. See
   [Engine secrets](../../operations/deployment.md#engine-secrets).
4. **Runs the migration step** and starts services in dependency order, waiting on each
   health endpoint until it answers `200` or the service's `health_timeout` passes. A
   timeout is a warning, not a failure.
5. **Supervises.** A service that crashes is restarted. A `run_once` step that fails stops
   the engine and the orchestrator exits non-zero.
6. **Stops everything** on SIGINT or SIGTERM, with a grace period before it kills.

## Supervision by a parent process

A program that starts the orchestrator, such as a desktop shell, can ask for machine-readable
status as JSON lines (`WOOFX3_SUPERVISOR_STATUS=stdout-jsonl`, or `--status-file <path>`),
and for the engine to stop when its stdin closes (`--exit-on-stdin-eof`). It can also answer
a held port. The events and commands are in
[Supervision by a parent process](../../operations/deployment.md#supervision-by-a-parent-process).

## Configuration

Its own settings are the service list and the same `WOOFX3_*` configuration every service
reads (see [Configuration](../../libraries/configuration.md)). Its code is split by concern
under `build/orchestrator/internal`: `config`, `ports`, `secrets`, `datadir`, `status` and
`supervisor`. The build and packaging steps are in `build/README.md`.

## Features

The orchestrator has no feature pages. How an engine is deployed, versioned and released is
under [Operations](../../operations/deployment.md) and [Releases](../../operations/releases.md).

## APIs and contracts

| Surface | Where it is defined | Page |
| --- | --- | --- |
| `services.json` | `build/config/services.json` | [Services](../index.md#start-order) |
| Status events and commands | the `status` package | [Supervision by a parent process](../../operations/deployment.md#supervision-by-a-parent-process) |
| Readiness (`/ready`) | the api | [Readiness and version](../../operations/deployment.md#readiness-and-version) |
