# Module manifest: widgets and themes

The manifest entries for overlay widgets and the data-only themes that restyle them.

### Widget entry (`widgets[]`)

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `id` | string | yes | Manifest-local widget id. Forms the canonical id `{moduleId}:widget:{id}`. Must match `[A-Za-z0-9._-]+`. |
| `name` | string | yes | Display name. Presentation only. |
| `description` | string | no | |
| `entry` | string | no | HTML entry path in the ZIP. |
| `assets` | string | no | Directory prefix in the ZIP for static assets (all files under this prefix are uploaded). |
| `settingsSchema` | array | no | `ConfigField[]` describing the fields a user fills in when placing this widget on a scene; see [Field declarations](./trigger-fields.md#field-declarations). Per-instance values reach the widget as `widgetHost.settings` and through its setting bindings, and edits reach it while it runs (see [Live settings](../../libraries/module-sdk.md#live-settings)). |
| `surfaces` | string[] | no | Where the widget may be placed: `"scene"`, `"alert"` (inside an alert layout), or both. Defaults to `["scene"]`. |
| `hostsSurface` | string | no | Bundled system module only. Marks a widget whose placements host a surface: the `"alert"` widget is the area of a scene where alert layouts play. The scene manager draws it, so it declares no `entry`, and it cannot be placed on the surface it hosts. |
| `transitions` | object[] | no | Transition kinds the widget plays on its own content, each `{ id, label }`: `id` a lowercase token (`^[a-z][a-z0-9-]{0,31}$`) that is not one the overlay plays itself (`fade`, `slide`, `zoom`, `bounce`, `spin`, `pop`, `blur`), unique in the list, `label` 1 to 64 characters (trimmed). The overlay hands a transition of such a kind to the widget, whose CSS animates it (see [Transitions and effects](../../libraries/module-sdk.md#transitions-and-effects)). Not allowed on a widget that hosts a surface. |
| `effects` | object[] | no | Effect kinds the widget plays on its own content while shown, each `{ id, label }` under the same rules as `transitions`, except that `id` may not be one of the overlay's own effects (`shake`, `pulse`, `float`, `glow`, `flash`, `blur`). An effect id may repeat a transition id: kinds are per behavior type. |
| `theme` | object | no | Opts the widget into themes by declaring a theme contract. Absent means the widget cannot be themed and nothing about it changes. See [Themes](#themes). |

Files are stored under **`modules/{moduleId}/widgets/{widgetId}/…`**.

#### Declared behavior kinds

`transitions` and `effects` are the only kinds a widget is ever asked to play.
On install they are registered with the widget and stored in
`widgets.behavior_kinds` (migration `0059_widget_behaviors`) as
`{ "transitions": [{ "id", "label" }], "effects": [...] }`, both lists present
and empty for a widget that declares none. The catalog carries them as
`Widget.behavior_kinds` (`WidgetBehaviorKinds` in `module_widget.proto`), the
`module.widget.registered` / `deregistered` payloads as `behavior_kinds`, and
the api as `WidgetDefinition.behaviorKinds` and in `getAvailableWidgets`, so an
editor offers them beside the overlay's own kinds (`offeredKinds` in
@woofx3/scene's editor/catalog.ts). A composition may still name any
well-formed kind; the engine drops a behavior of a widget kind its widget
does not declare when it dispatches an alert, and the overlay skips one on a
scene (see [Scene documents](../../services/scene-manager/scene-documents.md)).

```json
{
  "id": "text",
  "name": "Text",
  "transitions": [
    { "id": "typewriter", "label": "Typewriter" },
    { "id": "letters", "label": "Letters" }
  ],
  "effects": [{ "id": "sparkle", "label": "Sparkle" }]
}
```

#### Widget runtime — the `widgetHost` contract

Streamware loads widget bundles into sandboxed iframes (`streamware/ui/src/components/WidgetFrame.tsx`) and a shim script injected by the frame assembler installs a `widgetHost` object onto the iframe's `window` as part of the P1 (`woofx3.widget`) handshake with the parent scene manager. Widgets read `window.widgetHost` directly; the postMessage plumbing underneath is invisible to widget code.

```typescript
interface WidgetHost {
  readonly moduleId: string;
  readonly instanceId: string;            // stable per-placement id
  readonly settings: Readonly<Record<string, unknown>>; // resolved from settingsSchema
  readonly surface: "scene" | "alert";    // placed on a scene, or playing in an alert
  readonly theme: WidgetTheme | null;     // null unless the widget declares a theme contract
  readonly linkedResources: Readonly<Record<string, string>>; // setting id -> instance its module links
  readonly storage: WidgetHostStorage;    // get / subscribe over module storage

  onEvent(handler: (event: WidgetEvent) => void): () => void;
  reportStatus(key: string, value: unknown): void;
  reportComplete(reason?: string): void;  // sugar for reportStatus("complete", { reason })
}

interface WidgetEvent {
  type: string;       // event type, e.g. "alert"
  source: string;     // CloudEvent source
  time: string;       // RFC3339
  data: unknown;      // event payload
}
```

`reportStatus` and `reportComplete` send a P1 `status.report` message to the scene manager, which records it in the `widget_status` table — see [Widget status reports](../../services/scene-manager/widget-events.md).

`onEvent` is the downward channel: the widget sends a P1 `events.subscribe` message and the scene manager relays deliveries as `event.deliver`. Scenes are only sent alerts, so a widget playing in an alert layout receives one `alert` event per alert (see [Alerts](../../services/scene-manager/widget-events.md#alerts)), and a widget placed on a scene receives nothing — the right default for display widgets.

`widgetHost.storage` reads the latest module-storage value for `(moduleId, key)` from the local cache populated by `module.storage.changed` events, delivered over the P2 `storage` frame.

The contract definition lives at `shared/clients/typescript/module-sdk/src/widget-host.ts`; the shim that implements it inside the iframe is `shared/clients/typescript/module-sdk/src/widget-host-shim.ts`.

### Themes

A widget author can let others sell (or give away) looks for a widget without each look re-implementing it. The widget opts in with a **theme contract**; a **theme** is data only — CSS variables, one stylesheet, asset files — aimed at one widget's contract. The widget keeps all behavior, so a fix to it reaches every theme. Everything here is opt-in: a module with no `theme`, `themes` or `requires` behaves exactly as before.

A look that needs its own HTML or script is not a theme; ship it as its own widget.

#### The contract (`widgets[].theme`)

```json
"widgets": [{
  "id": "countdown",
  "entry": "widgets/countdown/index.html",
  "assets": "widgets/countdown",
  "theme": {
    "contractVersion": 1,
    "variables": [
      { "id": "accent", "type": "color", "default": "#7ad7ff" },
      { "id": "font",   "type": "text",  "default": "Inter" }
    ],
    "assetSlots": [
      { "id": "background", "kinds": ["image", "video"], "default": "widgets/countdown/bg.png" },
      { "id": "endSound",   "kinds": ["audio"] }
    ]
  }
}]
```

| Field | Description |
|---|---|
| `contractVersion` | Integer from 1. The compatibility key for themes, independent of the module version: bump it only when a variable or slot changes incompatibly. |
| `variables[]` | `id`, `type` (`color`, `text` or `number`) and `default`. Each reaches the widget as the CSS custom property `--theme-{id}`. |
| `assetSlots[]` | `id`, `kinds` (`image`, `video`, `audio`, `font`, told apart by file extension) and an optional `default`: a file inside the widget's own `assets` directory. A filled slot reaches the widget as `--theme-asset-{id}: url(...)`. |

Declare the defaults as the widget's current look, and write the widget's CSS with the same values as `var()` fallbacks (`text-shadow: var(--theme-shadow, 0 2px 8px #000)`). Adding a contract to a widget already on screen then changes nothing. The bundled Timer widget (`modules/woofx3`) is the reference.

A widget with a contract gets a `theme` field appended to its settings (see [Field types](./trigger-fields.md#field-types)); a widget without one never shows it, and may not use `theme` as one of its own field ids.

#### Theme entries (`themes[]`) and `requires`

```json
{
  "id": "neonpack",
  "name": "Neon",
  "version": "1.0.0",
  "requires": { "timerpro": "^1.2.0" },
  "themes": [{
    "id": "neon",
    "name": "Neon",
    "target": "timerpro:widget:countdown",
    "contractVersion": 1,
    "variables": { "accent": "#ff2bd6", "font": "Orbitron" },
    "assets": { "background": "assets/grid.webm", "endSound": "assets/zap.mp3" },
    "stylesheet": "themes/neon.css",
    "preview": "assets/preview.png"
  }]
}
```

| Field | Description |
|---|---|
| `id`, `name`, `description` | Canonical id `{moduleId}:theme:{id}`. |
| `target` | The widget, as `{moduleId}:widget:{id}`. |
| `contractVersion` | Must equal the target contract's. |
| `variables` | Contract variable id to value. Unset variables keep their default. |
| `assets` | Contract slot id to a file in this zip. |
| `stylesheet` | A `.css` file linked after the widget's own styles. Refer to files through `var(--theme-asset-*)`; a `url()` or `@import` naming another host will not load, since the frame's policy limits styles, fonts, images and media to the engine's origins (see [Rendering](#rendering-and-fallback)). Install does not inspect the stylesheet: that policy is what keeps it from reaching other hosts. |
| `preview` | An image the settings picker shows. |

A theme entry carries nothing else: any other property fails the install, so there is nowhere for code to go. Any module may declare `themes` — a widget's own module can ship free themes for it — and a package whose manifest has only `themes` (plus metadata and `requires`) is a **theme pack**. `examples/theme-packs/timer-neon` is a sample pack for the bundled Timer widget.

`requires` maps module id to a semver range. A theme for another module's widget must name that module in `requires`.

The marketplace keys on both of these definitions, so they are a contract with it and not only with the engine: a package it finds to have `themes` and no triggers, actions, functions, widgets, workflows or commands becomes a **theme** listing rather than a module one, and the module named in `requires` is what its storefront prompts a buyer to install first. Widening what a theme pack may contain, or making `requires` optional for a theme targeting another module, changes what the storefront shows and what it installs. `examples/theme-packs/README.md` is the author-facing version of this.

#### Install-time validation

The install fails, naming the offending field, when:

- `requires` names a module that is not installed, or whose installed version is outside the range
- `target` names no installed widget, or a widget with no `theme` contract
- `contractVersion` differs from the target's
- a theme sets a variable or asset slot the contract does not declare, or a value does not fit the variable's type (a value may not contain `;`, braces, `<`, `>`, `\`, line breaks, unbalanced quotes, or anything that loads a file such as `url(`)
- an asset's kind is not one of its slot's `kinds`, or a file a theme or slot default names is missing from the zip
- a theme entry carries anything beyond the fields above
- a contract declares an unknown variable type or slot kind, a default that does not fit, or a slot default outside the widget's `assets` directory

#### Rendering and fallback

When the scene manager assembles a themeable widget's frame it passes the placement's `theme` setting to barkloader (`GET /widgets/{moduleId}/{widgetId}/frame?theme=...`), which resolves it against the installed modules. The frame then gets, before any widget code runs: a `:root` block setting every `--theme-*` property (theme values over defaults), the theme stylesheet, and `widgetHost.theme` (see [the SDK](../../libraries/module-sdk.md#themes)). Theme files are stored under `modules/{moduleId}/{hash}/themes/{themeId}/…` and served by barkloader itself.

Every widget frame is served with a Content-Security-Policy limiting what it loads to the engine's own origins (see [What a frame may load](../../libraries/module-sdk.md#what-a-frame-may-load)), so a stylesheet's `url()` or `@import` cannot reach another host, and cannot carry what its selectors match on the page out to one. The one exception is images from Twitch's CDN, `https://static-cdn.jtvnw.net`, where emotes, badges and profile pictures in event data are hosted: a fixed platform host no theme author controls, so a request a theme makes to it cannot hand anything to someone who could read it. Scripts and connections are not restricted by it.

A placement's media setting may still name a file hosted elsewhere (`{ "source": "url", "url": "https://…" }`). The scene manager hands overlays such a value with its `url` pointed at the engine's media proxy, `{public URL}/assets/media/{token}`, which is on the engine's origin; see [External media](../../services/scene-manager/asset-delivery.md#external-media). 

Only picker-shaped settings are proxied. That includes the media settings
of a widget playing in an alert, whether the workflow's alert step names
the URL or fills it from event data. A themeable widget cannot show
external media that arrives any other way: a URL typed into a plain string
setting, or one in the raw event it receives through `onEvent` (a clip
thumbnail, an emote from a service other than Twitch). Those are blocked by the frame's policy, apart from
images on Twitch's CDN.

A widget always renders. When the selected theme is uninstalled, is for another contract version, or no longer fits the contract, the frame uses the contract defaults and `widgetHost.theme.fallback` says why (`missing` or `incompatible`); a theme asset file missing from storage falls back to that slot's default.

#### Listing themes for a picker

`GET /themes?widget={moduleId}:widget:{id}` on barkloader (and `listWidgetThemes` on the API) returns the widget's `contractVersion` and every installed theme targeting it, each with `compatible` false when it no longer fits the current contract. Themes live in installed manifests, so the list changes only when a module is installed or removed.

#### Uninstalling

Saving a scene records an edge from the scene to every widget it places and every theme those widgets select, so uninstalling a module whose widget or theme is on screen is refused like any other in-use resource. Uninstalling a module that another installed module `requires` is refused too; the in-use list carries a `resource_type: "module"` entry naming each dependent and the range it requires.
