# Module storage and the registry

Where Barkloader keeps module files after an install and how it registers and invokes them.

## Repository backends

Module files are stored via the `Repository` trait (filesystem or S3). See [API -- Storage](./api.md#storage-api).

### Repository layout (after install)

```
modules/
  {module-id}/
    functions/
      ...                    # paths from manifest function.path, e.g. functions/foo.lua
    assets/
      ...                    # paths from manifest assets[].path, e.g. assets/bell.mp3
    widgets/
      {widget-id}/...
archives/
  {module-id}/
    {version}.zip
```

`functions[].path` and `assets[].path` are both **full zip-relative paths**,
already including whatever directory the author put the file under (by
convention `functions/` and `assets/` respectively) — the upload key is
`modules/{module-id}/{path}` verbatim, not `modules/{module-id}/assets/{path}`.
Declaring `"path": "assets/bell.mp3"` is correct; it does not produce
`modules/{module-id}/assets/assets/bell.mp3`.

**Registration** (`POST /functions/{name}/register`) loads **`.lua` and `.js`** files found under `modules/{name}/` into the in-memory `ModuleRegistry` for WebSocket invocation. Other extensions in the tree (HTML, CSS, etc.) are ignored by the registry but remain in storage for browser sources / future loaders.

At **startup**, the same rule applies: only `*.lua` / `*.js` under each module prefix are loaded into the sandbox registry.

### File repository (default)

- Destination: `MODULES_DIR`
- Nested keys create nested directories automatically

### S3 repository

See deployment configuration for bucket and endpoint settings.

## Module registry

The `ModuleRegistry` (`lib_sandbox`) holds registered modules for **invocation**. See the previous sections for which files are loaded.

### Invocation

WebSocket invoke uses `module_id/function_id`-style paths (see [API](./api.md#invoke-a-function)); resolution uses the registry built from stored `.lua` / `.js` files.

### Registry API

| Method | Description |
|--------|-------------|
| `get_function(path)` | Resolve `module/function` path, return `Function` clone. Rejects disabled modules. |
| `register_module(name, module)` | Insert or replace a module in the registry. |
| `unregister_module(name)` | Remove a module from the registry. |
| `update_module(name, module)` | Replace an existing module. |
| `set_module_state(name, state)` | Toggle `Active`/`Disabled`. |
| `list_modules()` | Return metadata for all registered modules. |
| `has_module(name)` | Check if a module exists. |
