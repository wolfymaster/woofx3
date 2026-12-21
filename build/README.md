# Monorepo Build System

A cross-platform build system for services written in Bun, Rust, and Go.

## Quick Start

1. Configure your services in `build/config/services.json`
2. Run the build: `cd build && ./main.sh`
3. Deploy the generated archives from `dist/`

## Structure

```
build/
├── config/
│   └── services.json          # Service configuration
├── scripts/
│   ├── build-bun.sh          # Bun service builder
│   ├── build-rust.sh         # Rust service builder  
│   ├── build-go.sh           # Go service builder
│   ├── build-orchestrator.sh # Orchestrator builder
│   └── package.sh            # Archive packaging
├── orchestrator/
│   ├── main.go               # Supervisor process entry point
│   ├── internal/             # Its packages: config, ports, status,
│   │                         # supervisor, secrets, datadir, clock, fsutil
│   └── go.mod                # Go module
├── main.sh                   # Build entry point
└── README.md                 # This file
```

## Configuration

### services.json

Define your services in `build/config/services.json`:

```json
{
  "services": [
    {
      "name": "my-bun-service",
      "type": "bun", 
      "path": "./services/bun-service",
      "enabled": true,
      "entry": "src/index.ts",
      "output": "bun-service",
      "dependencies": [],
      "health_endpoint": "http://localhost:3001/health"
    },
    {
      "name": "my-rust-service",
      "type": "rust",
      "path": "./services/rust-service",
      "enabled": true, 
      "output": "rust-service",
      "dependencies": []
    },
    {
      "name": "my-go-service", 
      "type": "go",
      "path": "./services/go-service",
      "enabled": false,
      "output": "go-service",
      "dependencies": []
    }
  ],
  "build": {
    "output_dir": "./dist",
    "targets": ["linux-amd64", "windows-amd64"]
  }
}
```

A service's `health_endpoint` gates the services that depend on it: they start
once a `GET` of it answers `200`, or once its `health_timeout` (a Go duration
such as `"90s"`, 30 seconds when unset) has passed without that, with a warning.
Without one, a service counts as healthy as soon as it has started.

`${NAME}` and `${NAME:-default}` in an endpoint are filled from the same
configuration the services read: the ports the orchestrator resolved, then the
environment, then `.env`, then `.woofx3.json`. The shipped endpoints name the
port variables with no default, so each follows the port its service was
handed, pinned or picked (see `docs/operations/deployment.md`, Service ports).
The orchestrator refuses to start
when an enabled service's endpoint names a variable that is unset and has no
default, or does not expand to an absolute `http`/`https` URL.

A service with `"run_once": true` is a step that runs to completion instead of
a service that keeps running. It is started once, with its `args`, and the
services that depend on it start once it exits with status 0. Any other exit,
or a failure to start it at all, stops every service and the orchestrator,
which exits non-zero. A step is never restarted, never asked to stop (it is
killed only when the stop grace period is up), and takes no `health_endpoint`
or `health_timeout`. The shipped
`services.json` has one: `migrate` runs `migrate -cmd up`, and db-proxy, the
only service that opens the database, depends on it. Every way of running the
orchestrator therefore migrates before the engine starts, and an already
migrated database makes the step a no-op.

### Environment Variables

Override settings with BUILD_* environment variables in `.env`:

```bash
# Example .env file
BUILD_CLEAN=true
BUILD_VERBOSE=true
```

## Usage

### Basic Build
```bash
cd build
./main.sh
```

### Build Options
```bash
./main.sh --clean              # Clean before build
./main.sh --verbose            # Verbose output
./main.sh --target linux-amd64 # Build specific target
```

### Output

The build produces:
- `dist/linux-amd64/` - Linux binaries
- `dist/windows-amd64/` - Windows binaries
- `dist/services-linux-amd64.tar.gz` - Linux deployment package
- `dist/services-windows-amd64.zip` - Windows deployment package

## Prerequisites

- **Bun**: For compiling TypeScript/JavaScript services
- **Rust**: For compiling Rust services (with rustup for cross-compilation targets)
- **Go**: For compiling Go services and the orchestrator
- **jq**: For JSON configuration parsing

### Installing Cross-compilation Targets

```bash
# Rust targets
rustup target add x86_64-unknown-linux-musl
rustup target add x86_64-pc-windows-gnu

# Go supports cross-compilation out of the box
```

## Service Requirements

### Bun Services
- Must have a main entry file (default: `src/index.ts`)
- Should have `package.json` for dependencies
- Will be compiled to native executable

### Rust Services  
- Must have `Cargo.toml`
- Will be compiled as static binaries
- Binary name should match the `output` field or package name

### Go Services
- Must have `go.mod`
- Entry point defaults to current directory (`.`)
- Will be compiled as static binaries

## Deployment

1. Extract the appropriate archive on your target system
2. Edit `.woofx3.json` if needed. The engine's secrets are not in it: the
   orchestrator generates them on first run and keeps them under the data
   directory (see [Engine secrets](../docs/operations/deployment.md#engine-secrets)
   for where, and how to supply your own)
3. Run `./start.sh` (Linux) or `start.bat` (Windows) from the package directory
4. The orchestrator will migrate the database, then start and manage all enabled services

Services that ship static assets (e.g. `sceneManager`) expect a `public/`
directory next to their binary; `start.sh` / `start.bat` set `WOOFX3_ROOT_PATH`
to the package directory.

The orchestrator provides:
- Process supervision and restart on crash
- Graceful shutdown handling
- Service lifecycle management
- Environment variable inheritance

## Releasing

Every push to `master` that semantic-release finds a release in is published by [`.github/workflows/release.yml`](../.github/workflows/release.yml) (see `docs/operations/releases.md`):

1. semantic-release picks the next version (e.g. `v1.2.3`) from the Conventional Commits since the last tag
2. CI builds and pushes:
   - `ghcr.io/wolfymaster/woofx3:v1.2.3` and `:latest`
3. CI creates a GitHub Release and attaches:
   - `woofx3-v1.2.3-linux-amd64.zip` (extracted from the image `/app` layout)
   - `woofx3-v1.2.3-windows-amd64.zip` (cross-compiled via `./main.sh --target windows-amd64`)
4. semantic-release commits the release's entry to `CHANGELOG.md` on `master`; the tag points at that commit

Pull the image:

```bash
docker pull ghcr.io/wolfymaster/woofx3:v1.2.3
docker run --rm -v /path/to/.woofx3.json:/app/.woofx3.json:ro ghcr.io/wolfymaster/woofx3:v1.2.3
```

Local production image build (same as CI):

```bash
docker build -f Dockerfile.production -t woofx3:production .
```

## Adding New Services

1. Add service definition to `services.json`
2. Ensure service directory has proper structure for its type
3. Optional: set `"assets": "public"` for Bun services that need static files copied next to the binary
4. Run build - no code changes required!

## Troubleshooting

### Build Fails
- Check that all required tools are installed and in PATH
- Verify service paths in `services.json` are correct
- Use `--verbose` flag for detailed output

### Service Won't Start
- Check that service binary exists in deployment package
- Verify service reads configuration from environment variables
- Check orchestrator logs for startup errors

### Cross-compilation Issues
- Ensure cross-compilation targets are installed
- For Rust static linking issues, check MUSL toolchain installation
- For Windows builds on Linux, ensure MinGW-w64 is available

