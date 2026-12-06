#!/bin/bash
set -e

CONFIG_FILE="$1"
shift
TARGETS=("$@")

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=resolve-build-paths.sh
source "$SCRIPT_DIR/resolve-build-paths.sh"

log_info() {
    echo -e "\033[0;32m[PACKAGE]\033[0m $1"
}

log_error() {
    echo -e "\033[0;31m[PACKAGE ERROR]\033[0m $1"
}

woofx3_set_output_dir "$CONFIG_FILE"

TEMPLATE_CONFIG="$SCRIPT_DIR/../config/.woofx3.json"
# The edge's routing config. Caddy itself is a prebuilt binary the container
# image installs; a package without it runs its services directly.
EDGE_CONFIG="$SCRIPT_DIR/../config/Caddyfile.edge"
if [[ ! -f "$TEMPLATE_CONFIG" ]]; then
    log_error "Missing packaging template: $TEMPLATE_CONFIG"
    log_error "Add a non-secret build/config/.woofx3.json for release archives."
    exit 1
fi

# The release this build is, reported by the api (GET /ready, getEngineInfo).
# Written into the packaged config so an archive run with no environment
# reports it, as the image does. Unset, the engine reports UNVERSIONED
# (api/src/version.ts).
RELEASE_VERSION="${WOOFX3_VERSION:-}"
if [[ -n "$RELEASE_VERSION" && ! "$RELEASE_VERSION" =~ ^[A-Za-z0-9][A-Za-z0-9._+-]*$ ]]; then
    log_error "WOOFX3_VERSION must be a release tag (letters, digits, '.', '_', '+' and '-'), got: $RELEASE_VERSION"
    exit 1
fi

# The public woofx3 Twitch app an engine links Twitch with (device login). It is
# a client id with no secret, so it ships in the packaged config; the template
# stays free of it so a build without the variable packages an engine with no
# public app, as the engine expects. The pattern must match
# TWITCH_CLIENT_ID_PATTERN in api/src/config.ts, which refuses anything else at
# startup.
TWITCH_PUBLIC_CLIENT_ID="${WOOFX3_TWITCH_PUBLIC_CLIENT_ID:-}"
if [[ -n "$TWITCH_PUBLIC_CLIENT_ID" && ! "$TWITCH_PUBLIC_CLIENT_ID" =~ ^[A-Za-z0-9]{1,64}$ ]]; then
    log_error "WOOFX3_TWITCH_PUBLIC_CLIENT_ID must be a Twitch client id (1 to 64 letters and digits)"
    exit 1
fi

# Writes the build's settings into a packaged copy of the template config.
write_packaged_config() {
    local destination="$1"
    jq --arg version "$RELEASE_VERSION" --arg twitchPublicClientId "$TWITCH_PUBLIC_CLIENT_ID" '
        (if $version != "" then .version = $version else . end)
        | if $twitchPublicClientId != "" then
            .twitchPublicClientId = $twitchPublicClientId
        else
            .
        end
    ' "$TEMPLATE_CONFIG" > "$destination"
}

# Get enabled services for copying config
readarray -t ENABLED_SERVICES < <(jq -c '.services[] | select(.enabled == true)' "$CONFIG_FILE")

if [[ ${#ENABLED_SERVICES[@]} -eq 0 ]]; then
    log_error "No enabled services found to package"
    exit 1
fi

log_info "Packaging builds for ${#TARGETS[@]} target(s)..."

for target in "${TARGETS[@]}"; do
    TARGET_DIR="$OUTPUT_DIR/$target"
    
    if [[ ! -d "$TARGET_DIR" ]]; then
        log_error "Target directory not found: $TARGET_DIR"
        exit 1
    fi
    
    log_info "Packaging $target..."
    
    # Copy services.json to the target directory for runtime use
    # Filter to only include enabled services
    jq '.services |= [.[] | select(.enabled == true)]' "$CONFIG_FILE" > "$TARGET_DIR/services.json"

    # Non-secret template config for runtime use (operators replace secrets)
    write_packaged_config "$TARGET_DIR/.woofx3.json"
    cp "$EDGE_CONFIG" "$TARGET_DIR/Caddyfile.edge"
    
    # Create a simple startup script
    case "$target" in
        linux-amd64)
            cat > "$TARGET_DIR/start.sh" << 'EOF'
#!/bin/bash
set -e

# Get the directory of this script
DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$DIR"
export WOOFX3_ROOT_PATH="${WOOFX3_ROOT_PATH:-$DIR}"

# The orchestrator migrates the database before any service starts.
exec "$DIR/woofx3.orchestrator"
EOF
            chmod +x "$TARGET_DIR/start.sh"
            ;;
        windows-amd64)
            cat > "$TARGET_DIR/start.bat" << 'EOF'
@echo off
cd /d "%~dp0"
if not defined WOOFX3_ROOT_PATH set WOOFX3_ROOT_PATH=%cd%
woofx3.orchestrator.exe
EOF
            ;;
    esac
    
    # Create README for the package
    cat > "$TARGET_DIR/README.md" << 'EOF'
# Service Deployment Package

This package contains all the compiled services and the orchestrator.

## Running

### Linux
```bash
./start.sh
```

### Windows
```cmd
start.bat
```

Or run the orchestrator directly:
```bash
./woofx3.orchestrator      # Linux
woofx3.orchestrator.exe  # Windows
```

Run from this directory (or set `WOOFX3_ROOT_PATH` to it). Services that
ship static assets (e.g. sceneManager) expect `public/` next to their binary.

## Configuration

Edit `.woofx3.json` in this directory (or set `WOOFX3_*` environment
variables). The engine's secrets are not in it: the orchestrator generates
them on first run and keeps them in the `data/secrets` folder, beside the
engine's database. To use your own, set `WOOFX3_BARKLOADER_KEY` and
`WOOFX3_SCENE_MANAGER_TOKEN_SECRET` to random values of at least 32 bytes.

The orchestrator starts all enabled services defined in `services.json`.

## Services Included

EOF
    
    # Add service list to README
    for service_json in "${ENABLED_SERVICES[@]}"; do
        SERVICE_NAME=$(echo "$service_json" | jq -r '.name')
        SERVICE_TYPE=$(echo "$service_json" | jq -r '.type')
        echo "- **$SERVICE_NAME** ($SERVICE_TYPE)" >> "$TARGET_DIR/README.md"
    done
    
    # Count binaries in target directory
    BINARY_COUNT=$(find "$TARGET_DIR" -maxdepth 1 -type f -executable | wc -l)
    log_info "  Found $BINARY_COUNT binaries in $target"
    
    if [[ "${PACKAGE_SKIP_ARCHIVE:-}" == "1" ]]; then
        log_info "  Skipping archive (PACKAGE_SKIP_ARCHIVE=1)"
        continue
    fi

    # Create archive
    ARCHIVE_NAME="services-$target"
    case "$target" in
        linux-amd64)
            ARCHIVE_FILE="$OUTPUT_DIR/${ARCHIVE_NAME}.tar.gz"
            (cd "$OUTPUT_DIR" && tar -czf "$(basename "$ARCHIVE_FILE")" "$(basename "$TARGET_DIR")")
            ;;
        windows-amd64)
            ARCHIVE_FILE="$OUTPUT_DIR/${ARCHIVE_NAME}.zip"
            (cd "$OUTPUT_DIR" && zip -r "$(basename "$ARCHIVE_FILE")" "$(basename "$TARGET_DIR")")
            ;;
    esac
    
    if [[ -f "$ARCHIVE_FILE" ]]; then
        ARCHIVE_SIZE=$(du -h "$ARCHIVE_FILE" | cut -f1)
        log_info "  ✓ Created archive: $(basename "$ARCHIVE_FILE") ($ARCHIVE_SIZE)"
    else
        log_error "  ✗ Failed to create archive: $(basename "$ARCHIVE_FILE")"
        exit 1
    fi
done

log_info "Packaging complete!"
if [[ "${PACKAGE_SKIP_ARCHIVE:-}" != "1" ]]; then
    log_info "Deployment packages:"
    for target in "${TARGETS[@]}"; do
        case "$target" in
            linux-amd64)
                echo "  - services-$target.tar.gz"
                ;;
            windows-amd64)
                echo "  - services-$target.zip"
                ;;
        esac
    done
fi
