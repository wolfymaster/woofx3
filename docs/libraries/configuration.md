# Configuration

`shared/common/golang/config` finds and reads an engine's configuration for Go
programs: the `.woofx3.json` (or `.woofx3.config`) file, the `.env` beside it and
the process environment, merged into one map keyed as `WOOFX3_*` variables. It
depends on nothing outside the standard library, so every Go program can share it,
the message bus included. The TypeScript and Rust runtimes read the same files with the
same precedence through [Runtime](./runtime.md).

## Precedence

1. Environment variables, highest.
2. The `.env` file.
3. `.woofx3.json`, lowest. Its camelCase keys become `WOOFX3_` variables
   (`messagebusWebSocketPort` is `WOOFX3_MESSAGEBUS_WEBSOCKET_PORT`).

A blank value never overrides a non-blank one from a lower source. A missing
`.woofx3.json` is not an error: an engine can be configured through variables alone.
The file is found by searching parent directories from the working directory.

## What it provides

| Function | Purpose |
| --- | --- |
| `ResolveLocation`, `FindProjectRoot`, `FileIn` | Where the configuration files are |
| `LoadSources`, `Load`, `MergeByPrecedence` | Reading each source and merging them |
| `ValidateSecret` | The rule every engine secret must pass (see [Engine secrets](../operations/deployment.md#engine-secrets)) |
| `DataDir`, `CheckDataDir`, `ResolveDataPath` | Where an engine keeps its data |

Services validate what they need at startup and exit naming the key that is
missing. The package's tests are beside it (`load_test.go`, `location_test.go`,
`secret_test.go`, `datadir_test.go`).
