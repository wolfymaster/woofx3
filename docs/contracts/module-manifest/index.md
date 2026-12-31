# Module Format

A module is a ZIP archive whose root contains a **`manifest.json`** or **`manifest.yaml`** manifest. The canonical JSON field names and semantics match **`module-improvements-spec.md`** in the **woofx3-ui** repository. The archive also includes function sources, widget HTML/assets, overlay entry files, and any other paths referenced by the manifest.

## Structure (example)

```
my-module.zip
  |-- manifest.json
  |-- functions/
  |     +-- handler.lua
  +-- widgets/
        +-- alerts/
              +-- index.html
              +-- static/
                    +-- style.css
```

The manifest is **required**. If no manifest file is found (after extraction), processing fails.

**Manifest selection:** if multiple JSON/YAML files exist, barkloader ranks them `manifest.json`, `manifest.yaml`, `manifest.yml`, then the legacy `module.json`, `module.yaml`, `module.yml` (including under subpaths), and finally falls back to the first manifest-looking file.

## Manifest (canonical shape)

The manifest uses **camelCase** JSON keys. All top-level sections are optional **except** `id` and `name`, which must be present for a valid module record.

### Example `manifest.json`

```json
{
  "id": "twitch-platform",
  "name": "Twitch Platform",
  "version": "1.0.0",
  "description": "Twitch eventbus triggers and platform actions",

  "triggers": [
    {
      "id": "channel_subscribe",
      "name": "Twitch Subscription",
      "description": "Fires when a viewer subscribes",
      "type": "eventbus",
      "event": "subscription.started",
      "schema": [{ "id": "tier", "label": "Tier", "type": "select" }],
      "emits": {
        "fields": [
          { "path": "userName", "type": "string", "description": "Who subscribed." },
          { "path": "tier", "type": "string", "example": "1000" },
          { "path": "isGift", "type": "boolean" }
        ]
      }
    }
  ],
  "functions": [
    {
      "id": "play_alert",
      "name": "Play Alert Handler",
      "runtime": "lua",
      "path": "functions/play_alert.lua"
    }
  ],
  "actions": [
    {
      "id": "play_alert",
      "name": "Play Alert",
      "description": "Trigger the alert widget",
      "type": "function",
      "function": "play_alert",
      "schema": [{ "id": "alertType", "label": "Alert type", "type": "text" }]
    }
  ],
  "commands": [
    {
      "id": "clip",
      "name": "!clip",
      "pattern": "!clip",
      "type": "prefix",
      "workflow": "create_clip_workflow",
      "requiredRole": "everyone"
    }
  ],
  "workflows": [
    {
      "id": "on_subscription",
      "name": "New Subscription Alert",
      "trigger": "channel_subscribe",
      "steps": [
        {
          "id": "alert",
          "type": "action",
          "action": "play_alert",
          "parameters": { "alertType": "subscription" }
        }
      ]
    }
  ],
  "widgets": [
    {
      "id": "alerts-widget",
      "name": "Alerts Widget",
      "description": "Stream alert animations",
      "entry": "widgets/alerts/index.html",
      "assets": "widgets/alerts/",
      "settingsSchema": [
        { "id": "theme", "label": "Theme", "type": "text", "defaultValue": "default" }
      ]
    }
  ]
}
```

> **`overlays[]` is not a manifest surface.** A module contributes the visual as
> a **widget**; the operator composes widgets into a **scene** and points a
> browser source at that scene's overlay token. A manifest that still declares
> `overlays[]` is rejected at install with a message naming the replacement.

### Canonical IDs and References

Every resource a module contributes — triggers, actions, functions, commands, workflows, widgets — gets a **canonical id** that the rest of the system uses to refer to it. Canonical ids are stable across module versions, unique system-wide, and structured so they encode the resource's provenance. Read this section before the per-section field tables below; the validation rules and reference syntax depend on it.

#### Format

```
{moduleId}:{kind}:{resourceId}
```

| Segment | Source | Notes |
|---------|--------|-------|
| `moduleId` | the manifest's top-level `id` field | **Required.** Namespace-claimed: planned to become globally unique across all modules ever published, like an npm package name (once a moduleId is taken, it stays taken). Install fails if missing or empty. |
| `kind` | reserved keyword identifying the resource type | One of `trigger`, `action`, `function`, `command`, `workflow`, `widget`, `overlay`, `asset`, `theme`. Not author-supplied. |
| `resourceId` | the resource's `id` field from the manifest | **Required.** Every trigger / action / function / command / workflow / widget / overlay must declare its own `id`. Install fails if missing or empty. The author still supplies a `name` for display, but downstream lookups never use it. |

**Examples** for a module whose top-level `id` is `twitch_platform`:

| Manifest entry | Canonical id |
|---|---|
| `triggers[0]` with `id: "subscription.started"` | `twitch_platform:trigger:subscription.started` |
| `triggers[1]` with `id: "channel_cheer"` | `twitch_platform:trigger:channel_cheer` |
| `actions[0]` with `id: "play_alert"` | `twitch_platform:action:play_alert` |
| `functions[0]` with `id: "play_alert"` | `twitch_platform:function:play_alert` |

The trigger and function above share `play_alert` as their resource segment — this is fine because the `kind` segment makes the canonical ids distinct.

**Allowed characters in explicit `id` values:** `[A-Za-z0-9._-]+`. The `:` character is reserved as the canonical id separator. Whitespace, `/`, and other special characters are rejected at install time. Lowercase is recommended for consistency with slugged ids; case is preserved as written but matched case-sensitively in references.

> **Not the same as `module_key`.** The `module_key` (`{moduleId}:{version}:{hash}`) identifies a specific *release* of a module and changes on every upgrade. A canonical id identifies a *resource* within a module and is stable across versions. They share the first segment (`moduleId`) and the same `:` separator but have disjoint shapes — `kind` is always a reserved keyword while `version` is a semver string.

#### Validation rules

Install fails with a clear error message when any of the following hold:

- The manifest's top-level `id` is missing or empty.
- Any trigger / action / function / command / workflow / widget / overlay has a missing or empty `id`.
- Any explicit `id` (top-level or resource) contains characters outside `[A-Za-z0-9._-]`.
- Two resources of the same kind would produce the same canonical id (per-kind duplicates). Resources of different kinds may share a resource segment, since the kind segment disambiguates them.

Cross-module collisions are not the author's responsibility — the namespace claim on `moduleId` is what prevents them.

#### Intra-manifest references

Several manifest fields reference other resources in the same manifest. Authors write these references using the resources' manifest-local `id`. Barkloader resolves each reference to canonical form before persisting.

| Reference | Targets | Persisted form (example) |
|-----------|---------|---------------------------|
| `actions[].function: "play_alert"` (when `actions[].type` is `"function"`) | a function in the same manifest | `twitch_platform:function:play_alert` |
| `workflows[].trigger: "channel_subscribe"` | a trigger in the same manifest | `twitch_platform:trigger:channel_subscribe` |
| `workflows[].steps[].action: "play_alert"` | an action in the same manifest | `twitch_platform:action:play_alert` |
| `commands[].actions[].action: "play_alert"` | an action in the same manifest | `twitch_platform:action:play_alert` |
| `commands[].workflow: "on_subscription"` | a workflow in the same manifest | `twitch_platform:workflow:on_subscription` |

If a reference can't be resolved (no resource of the expected kind has the referenced id), install fails.

References to **other modules'** resources may use the full canonical id directly — `"some_other_module:trigger:foo"` is accepted as-is and stored without lookup.

#### What ends up in the database

After install, every persisted reference — entries in `module_resources`, edges in `resource_references`, the workflow trigger config, action `call` strings, command type values — carries the canonical id. The author-supplied `id` and `name` are preserved on the source rows for display, but every downstream lookup, join, and event subscription uses the canonical id. This is what makes the `CheckModuleResourceUsage` join trivial: ledger rows and inbound reference rows both key on the same canonical id string.

### Top-level fields

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `id` | string | **yes** | Stable module identifier. Used as the `moduleId` segment in every canonical id, as the storage namespace (`modules/{id}/…`), and as `CreateModule.name` until the DB API adds a dedicated `module_id`. **Cannot be auto-generated** — install fails if missing or empty. |
| `name` | string | yes | Human-readable name. |
| `version` | string | no | Semver (recommended). Used for archive naming (`archives/{id}/{version}.zip`) and as the `version` segment of `module_key`. Defaults to empty. |
| `description` | string | no | Short description. |
| `taxonomy` | array of string | no | Open, multi-valued UI classification for the module as a whole. **Legacy:** superseded by `category` (single string) on older manifests — see [Taxonomy](./trigger-fields.md#taxonomy). |
| `category` | string | no | **Legacy.** UI catalog grouping for the module as a whole (e.g. `platform`, `automation`). Still accepted; folded into `taxonomy` at parse time when `taxonomy` is unset. New manifests should use `taxonomy` instead. |
| `minEngineVersion` | string | no | The oldest engine release that runs this module version: one exact semver version such as `"0.88.0"` (no range, no `v` prefix). Absent means no requirement. See [Requiring an engine version](./triggers.md#requiring-an-engine-version). |
| `eventNamespace` | string | no | The one event namespace this module claims. See [Declaring events](./triggers.md#declaring-events). |
| `triggers` | array | no | Event sources; see below. |
| `actions` | array | no | Module-contributed actions — implementations of the workflow engine's `action` step type. Each carries a `type` — `function` (a sandboxed module function) or `native` (an engine handler; bundled system modules only) — and that type's config (`function` or `handler`). See [Module actions vs. action handlers](./actions-and-commands.md#module-actions-vs-action-handlers). |
| `functions` | array | no | Callable assets (`runtime`, `path` relative to ZIP root). |
| `commands` | array | no | Chat/bot commands (`pattern`, `type`: `prefix` \| `exact` \| `regex`, optional `actions` or `workflow`, `requiredRole`). See [Command entry](./actions-and-commands.md#command-entry-commands). |
| `workflows` | array | no | Bundled workflows (`trigger` reference + `steps`). |
| `widgets` | array | no | Scene and alert widgets (`entry`, optional `assets` directory, `settingsSchema`, `surfaces`). |
| `resources` | array | no | Runtime-instance kind declarations — the K8s CRD analog. Each entry says "this module is the controller for instances of kind `X`". See [Resource entry](./resources-and-settings.md#resource-entry-resources) and [Runtime resource instances](./../../services/barkloader/resources.md#runtime-resource-instances). |
| `settings` | array | no | Module-level configuration values (API keys, tokens, etc.) registered into the `module_settings` table at install time and exposed to sandboxed functions as `ctx.module.settings`. Same `ConfigField[]` shape as every other declaration — see [Field declarations](./trigger-fields.md#field-declarations) — but unlike a widget's `settingsSchema` the *values* are stored engine-side; see [Module-level settings](./resources-and-settings.md#module-level-settings-settings). |
| `backgroundTasks` (alias: `background_tasks`) | array | no | Cron-scheduled functions barkloader fires for the lifetime of the module. See [Background tasks](./tasks-and-deadlines.md#background-tasks-backgroundtasks). |
| `deadlines` | array | no | One-shot, point-in-time invocations the module's own functions may schedule with `ctx.schedule.at`. See [Deadlines](./tasks-and-deadlines.md#deadlines-deadlines). |
| `requires` | object | no | Other modules this one needs installed: module id to a semver range, e.g. `{ "timerpro": "^1.2.0" }`. See [Themes](./widgets-and-themes.md#themes). |
| `themes` | array | no | Data-only appearance variants for widgets that declare a `theme` contract. See [Themes](./widgets-and-themes.md#themes). |
| `permissions` | array of string | no | Privileged host functions this module's code may call, e.g. `["twitch.moderation"]`. See [Permissions](./permissions-and-integrations.md#permissions-permissions). |
| `oauth` | array of object | no | OAuth providers the module's code calls through `ctx.oauth`, with tokens the engine keeps. See [OAuth integrations](./permissions-and-integrations.md#oauth-integrations-oauth). |
| `local` | array of object | no | Things on the streamer's own network the module reaches (OBS, lights), and which of its settings hold the address. See [Local endpoints](./permissions-and-integrations.md#local-endpoints-local). |

How Barkloader installs a module and runs it is described in [Installing modules](../../services/barkloader/installing-modules.md), [Module resource instances](../../services/barkloader/resources.md) and [Writing functions](../../services/barkloader/functions.md).

## The dated format

A manifest that sets `manifestVersion` is in the dated format. The value is a date, such as `"2026-12-31"`, and must match one this engine knows exactly. A manifest without it is in the undated format the rest of these pages describe.

The dated format is defined by `shared/common/contracts/module-manifest.schema.json`, with an example per store category in `shared/common/contracts/testdata/module-manifest/`. It differs from the undated one in these ways:

- What describes the package (`id`, `name`, `version`, `author`, `description`, `category`, `icon`, `tags`, `minEngineVersion`) is in `meta`.
- What the user approves (`permissions`, `hosts`, `oauth`, `local`) is in `access`.
- `category` takes one value from a fixed list, and there is no `taxonomy`.
- `settings` is the name of every list of fields, `path` of every file and `folder` of every directory.
- An unknown name is refused rather than ignored.

Barkloader rewrites a dated manifest as an undated one when it reads the archive (`shared/common/rust/modulemanifest`), so the stored manifest and everything that reads it have one shape. What a trigger or action says about how it is offered is stored under its `offer`. A package with `scenes` or `alerts`, or with nothing but `downloads`, is refused.

## Manifest sections

Each page covers a group of manifest fields.

- [Triggers](./triggers.md): trigger entries, webhook triggers, fields, emits and returns
- [Trigger fields](./trigger-fields.md): taxonomy, field declarations and conditional fields
- [Actions, functions, commands and workflows](./actions-and-commands.md): what a module can do
- [Widgets and themes](./widgets-and-themes.md): overlay widgets and their themes
- [Resources and settings](./resources-and-settings.md): resource kinds and module settings
- [Background tasks and deadlines](./tasks-and-deadlines.md): scheduled work
- [Permissions, OAuth and local endpoints](./permissions-and-integrations.md): privileged host functions and outside connections
