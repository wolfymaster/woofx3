# Logging

Every service logs through one library per language, so a record has the same
fields wherever it came from and the engine's log reader can treat them alike.

| Language | Package | Used by |
| --- | --- | --- |
| Go | `github.com/wolfymaster/woofx3/common/logging` (`shared/common/golang/logging`) | db-proxy, workflow, the orchestrator |
| TypeScript | `@woofx3/common/logging` (`shared/common/typescript/logging`) | api, connectors, sceneManager |
| Rust | `woofx3-logging` (`shared/common/rust/logging`) | barkloader |

## What it provides

- A console transport and a single-line file transport that writes
  `logs/<service>_YYYYMMDD_HHMM.log`.
- One record shape: `timestamp`, `service`, `level`, `message` and `metadata`,
  with optional trace fields (`instanceId`, `requestId`, `traceId`, `spanId`,
  `eventId`, `eventType`). The Rust crate writes the same file name through
  `tracing`.
- Key-based redaction of sensitive metadata.
- Child and context loggers that inherit the parent's fields.
- Runtime level control, where a service turns it on.
- Opt-in OpenTelemetry export of logs, spans and metrics. With no `WOOFX3_OTEL_*`
  setting the logger writes the console and the file only.
- File retention: `WOOFX3_LOG_RETENTION_DAYS`, 7 days when unset.

The same `WOOFX3_OTEL_*` configuration drives all three languages. The package
READMEs list every variable.

## Using it

```go
logger, err := logging.New(logging.Config{ServiceName: "workflow"})
if err != nil {
    return err
}
defer logger.Close()
logger.Info("workflow started", "requestId", "req-123")
```

```ts
const logger = createServiceLogger({ serviceName: "api", logDir: `${rootDir}/logs` });
logger.info("api started", { port: 8080 });
```

```rust
let logging = woofx3_logging::init("barkloader").expect("initialize logging");
tracing::info!("service started");
```

## Where it connects

The files it writes are what [Engine logs](../services/api/engine-logs.md) serves and
exports to the dashboard. Each package has its tests beside the code
(`logger_test.go`, `logging.test.ts`, `tests/`).
