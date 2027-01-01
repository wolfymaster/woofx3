# API

## HTTP Endpoints

**Base URL:** `http://localhost:9653`

### Authentication

Barkloader listens on loopback only, but that alone does not keep a web page
in the streamer's browser out: a page can send simple cross-origin requests to
`127.0.0.1`, and DNS rebinding can make it look same-origin. So every route
except the public ones below requires all of:

- `Authorization: Bearer <barkloaderKey>`, the engine secret. A missing or
  wrong key is answered `401`.
- No `Origin` header, and no `Sec-Fetch-Site` of `cross-site` or `same-site`.
  A request from a browser context is answered `403`.
- A `Host` header naming barkloader: `127.0.0.1:<port>`, `localhost:<port>` or
  `[::1]:<port>`, where `<port>` is `WOOFX3_BARKLOADER_PORT`, plus one more host set
  with `barkloaderAllowedHost` (`WOOFX3_BARKLOADER_ALLOWED_HOST`) for a
  deployment whose services reach barkloader by another name. Any other Host
  is answered `403`. `X-Forwarded-Host` and `Forwarded` are ignored.

A refusal has the body:

```json
{ "error": { "code": "unauthenticated", "message": "..." } }
```

with `code` `unauthenticated` (`401`) or `forbidden` (`403`). An unknown path
is refused the same way rather than answered `404`.

The key is accepted only in the header. A key in the query string
(`/ws?token=...`) is ignored, and the access log records the path without its
query string.

Every engine service that calls an authenticated route sends the key. A
manual `curl` needs it too:

```bash
curl -H "Authorization: Bearer $WOOFX3_BARKLOADER_KEY" http://127.0.0.1:9653/functions
```

**Public routes.** A browser reaches these through the scene manager's relays,
so they take no service key. Each is public by design or guarded by its own
token:

| Route | Guard |
|-------|-------|
| `GET /assets/{key}` | none: module and user assets are public; only the bucket is private |
| `GET /assets/media/{token}` | the signed media proxy token |
| `PUT /assets/upload/{token}` | the signed upload grant |

### Upload Module

Upload a module as a ZIP archive. The file is processed asynchronously -- the response returns immediately after the upload is accepted.

```
POST /functions
Content-Type: multipart/form-data
```

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `file` | File | yes | ZIP archive containing manifest and code |

**Response (200):**

```json
{
  "success": true,
  "original_filename": "my-module.zip",
  "extension": "zip",
  "message": "File uploaded and processing started"
}
```

**Processing pipeline (background):**

1. Stream multipart upload to a temp directory (UUID-named)
2. Detect file extension, decompress if ZIP or gzip
3. Classify each extracted file: `.js`/`.lua` programs, `.json`/`.yaml` manifests, or **asset** (any other extension, stored as bytes)
4. Select and parse the manifest (`manifest.json` / `manifest.yaml` preferred, legacy `module.*` accepted; see [Module format](../../contracts/module-manifest/index.md))
5. Run **install**: upload functions to `modules/{id}/functions/…`, widget/overlay assets, then (when `databaseProxyUrl` is set in `.woofx3.json`) Twirp `CreateModule` and `RegisterTrigger` per manifest `triggers`
6. Log-only stubs for manifest `actions`, `commands`, and `workflows` until those services are wired
7. Archive the original ZIP to `archives/{id}/{version}.zip`
8. Clean up the temp directory via `SafeTempDir` (RAII drop)

Install failures after the HTTP response are **logged**; the client does not receive a second callback today.

**Upload limits:**

The archive is counted as it streams in and refused with 413 past `max_archive_bytes`. Extraction then counts the bytes each entry really inflates to, not the sizes the archive declares, and install fails (through the usual failed-install notification) when a limit is crossed. A request may carry only one `file` field (a second is refused with 400), and its text and unrecognised fields share a 64 KiB budget. Rollback unpacks the stored archive under the same limits.

| Variable | Default | Limit |
|----------|---------|-------|
| `WOOFX3_UPLOAD_MAX_ARCHIVE_BYTES` | 512 MiB | Archive size, matching the scene manager's upload ceiling |
| `WOOFX3_UPLOAD_MAX_ENTRIES` | 10000 | Entries in the archive |
| `WOOFX3_UPLOAD_MAX_UNCOMPRESSED_BYTES` | 500 MiB | Total inflated size, aligned with the module-storage entitlement |
| `WOOFX3_UPLOAD_MAX_ENTRY_BYTES` | 100 MiB | Inflated size of one entry |
| `WOOFX3_UPLOAD_MAX_RATIO` | 100 | Inflated bytes per archive byte, applied once an archive inflates past 1 MiB |

Values must be positive integers; anything else stops barkloader at startup. Installs, deletes and rollbacks of the same module run one at a time.

**Error responses:**

| Code | Condition |
|------|-----------|
| 400 | Missing or repeated `file` field, invalid file, unrecognized format, or a body cut short |
| 413 | The archive, a text field, or the other form fields together are over its size limit |
| 500 | Storage or processing failure |

Error body:

```json
{
  "code": "INVALID_FILE",
  "message": "No file field found in upload"
}
```

### Register Module

Register an uploaded module for execution. Reads code files from the repository at `modules/{name}/` and loads them into the in-memory `ModuleRegistry`.

```
POST /functions/{name}/register
```

**Response (200):**

```json
{
  "success": true,
  "module": "my-module",
  "message": "Module registered successfully"
}
```

**Error responses:**

| Code | Condition |
|------|-----------|
| 404 | No files found in repository for the given module name |
| 500 | Repository read failure |

### List Modules

List all registered modules.

```
GET /functions
```

**Response (200):**

```json
{
  "modules": [
    { "name": "my-module", "version": "1.0.0" },
    { "name": "another-module", "version": "unknown" }
  ]
}
```

### Get Module

Get metadata for a specific registered module.

```
GET /functions/{name}
```

**Response (200):**

```json
{
  "name": "my-module",
  "version": "1.0.0"
}
```

**Error responses:**

| Code | Condition |
|------|-----------|
| 404 | Module not found in registry |

### Plan a removal

What removing the module would do, as `RemovalPlan`. See [Removing modules](./removing-modules.md).

```
GET /functions/{name}/removal-plan
```

| Code | Condition |
|------|-----------|
| 404 | The module is not installed |
| 409 | The module ships with the engine |

### Delete Module

Remove a module and its files.

```
DELETE /functions/{name}
```

The body holds the streamer's answers. Without one, the removal fails as in use when something outside the module uses it, and otherwise keeps what the streamer edited.

```json
{
  "decisions": [{ "type": "workflow", "id": "9d0c...", "action": "keep" }],
  "delete_saved_data": false
}
```

**Response (202):** the removal was accepted. Its outcome arrives as `module.deleted` or `module.delete_failed`.

### Set Module State

Enable or disable a module. Disabled modules remain in memory but reject invocations.

```
PATCH /functions/{name}/state
Content-Type: application/json
```

**Request body:**

```json
{
  "state": "active"
}
```

Valid states: `active`, `disabled`.

**Response (200):**

```json
{
  "success": true,
  "module": "my-module",
  "state": "active"
}
```

**Error responses:**

| Code | Condition |
|------|-----------|
| 400 | Invalid state value |
| 404 | Module not found in registry |

### List Versions

List all archived versions available for a module.

```
GET /functions/{name}/versions
```

**Response (200):**

```json
{
  "module": "my-module",
  "versions": ["1.0.0", "1.1.0"]
}
```

### Rollback Module

Rollback a module to a previously archived version. Extracts the archived ZIP, replaces files in the repository, and re-registers the module.

```
POST /functions/{name}/rollback?version=1.0.0
```

**Response (200):**

```json
{
  "success": true,
  "module": "my-module",
  "version": "1.0.0",
  "message": "Module rolled back to version 1.0.0"
}
```

**Error responses:**

| Code | Condition |
|------|-----------|
| 404 | Archive not found for the given module/version |
| 500 | Extraction or registration failure |

### List Archive Files

List the files inside the zip a module was installed from. Paths are relative to the module root, the directory holding the manifest, so a zip that wraps the module in one top-level folder lists the same paths as a flat one. Directories, `__MACOSX/` and `.DS_Store` entries, and members outside the module root are left out. The API serves this to the dashboard as `listModuleFiles`.

```
GET /archives/files?key=archives/{module_key}.zip
```

**Response (200):** sorted by path; `size` is the uncompressed size the zip declares.

```json
[
  { "path": "functions/hello.js", "size": 17 },
  { "path": "manifest.json", "size": 412 }
]
```

### Read Archive File

Read one file from a module's archive as raw bytes. At most 1 MiB + 1 byte is inflated and returned; the `X-Archive-Entry-Size` header carries the size the zip declares, so a caller can tell a capped read from a whole one. The API serves this as `getModuleFile`.

```
GET /archives/file?key=archives/{module_key}.zip&path=functions/hello.js
```

**Error responses (both archive routes):**

| Code | Condition |
|------|-----------|
| 400 | `key` is not `archives/{...}.zip`, or contains `..`; `path` is empty or contains `..` |
| 404 | No archive is stored under `key`, or (`/archives/file`) it holds no such file |
| 500 | The archive is not a readable zip |

### Reload Modules

Force reload of all modules from the repository.

```
PATCH /functions/reload
```

**Response (200):**

```json
{
  "success": true,
  "message": "Modules reloaded"
}
```

### Health Check

```
GET /echo
```

Authenticated like every other management route.

**Response (200):** `"Hello, Wolfy!"`

## WebSocket Protocol

**Endpoint:** `ws://localhost:9653/ws`

The upgrade request is authenticated like any management route (see
[Authentication](#authentication)): the key goes in the `Authorization: Bearer`
header of the upgrade request, never in the URL.

Each WebSocket connection creates its own `Sandbox` instance backed by a shared `ModuleRegistry`. This means all connections see the same set of loaded modules, but execution is isolated per connection.

Max continuation frame size: 1 MB (2^20 bytes).

### Message Format

All messages are JSON with a `type` field and a `data` field.

```typescript
{
  type: string;   // message type
  data: any;      // type-specific payload
}
```

### Invoke a Function

**Client -> Server:**

```json
{
  "type": "invoke",
  "data": {
    "function": "module_name/function_name",
    "args": { "key": "value" }
  }
}
```

The `function` field uses the format `module_name/function_name`:
- `module_name` maps to a subdirectory under `modules/`
- `function_name` maps to a file within that directory (extension is resolved automatically)

The `args` value is forwarded as-is to the function's `main()` entry point.

**Server -> Client (success):**

```json
{
  "type": "result",
  "data": {
    "response": "ok",
    "result": "return value from main()"
  }
}
```

The `result` field contains whatever JSON-serializable value the function returned.

**Server -> Client (error):**

```json
{
  "type": "error",
  "data": "Function not found: mymodule/missing"
}
```

### Error Conditions

| Error | Cause |
|-------|-------|
| `Module not found: {name}` | No module with this name in the registry |
| `Module disabled: {name}` | Module exists but is in `Disabled` state |
| `Function not found: {name}` | No function matching the requested name in the module |
| `Invalid function path: {path}` | Path is not in `module/function` format (must have exactly one `/`) |
| `Unsupported runtime: {ext}` | File extension has no registered runtime adapter |
| `Runtime execution error: {msg}` | The function threw or failed during execution |

## Storage API

Module file storage is handled through the `Repository` trait, which abstracts the underlying backend (filesystem or S3). Both upload and registration use the same repository operations. See [Module Format -- Repository Backends](./storage-and-registry.md#repository-backends) for details.

### Module manifest and KV storage

The **module manifest** processed by barkloader follows the woofx3-ui **module-improvements-spec** (see [Module format](../../contracts/module-manifest/index.md)). It does **not** include a `storage` / manifest-declared storage key map; module file assets use the `Repository` layout only.

A separate in-process **StorageClient** (gRPC to the DB proxy) may exist for other features; it is **not** driven by the current manifest schema.
