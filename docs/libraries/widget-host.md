# Widget host

`@woofx3/widget-host` (`shared/clients/typescript/widget-host`) is the host side of a
widget. A widget's own side, the shim it loads and the protocol it speaks, is in
the [module SDK](./module-sdk.md).

| Entry | What it does |
| --- | --- |
| `@woofx3/widget-host/frame` | Builds the frame document a widget runs in: the entry HTML with the scaffold that boots the shim, its theme, and the policy every frame is served under (`frameDocument`). |
| `@woofx3/widget-host/page` | The page around the frame: mounting it (`mountWidgetFrame`), the `WidgetBridge` that answers the shim, the event queues that feed it, the `AssetCache` that decides which files it may read, and `settingsUpdate`, which decides whether a settings change can be patched into a running widget. |
| `preview/` | `woofx3-widget-preview`, a dev server that hosts a module's widgets from its folder. |

The [scene manager](../services/scene-manager/index.md) serves overlays with `frame` and
`page`, so anything else that hosts a widget hosts it the same way. The bridge's
protocol is described in [Widget status reports](../services/scene-manager/widget-events.md)
and [Widget storage](../services/scene-manager/widget-storage.md); the files a widget
may read are in [Asset delivery](../services/scene-manager/asset-delivery.md).

## Previewing a module's widgets

```bash
bun shared/clients/typescript/widget-host/preview/cli.ts path/to/my-module
```

The folder is the module as it is zipped, with its `manifest.json`. The preview
builds each frame with `frameDocument` under the same policy as an overlay, answers it
with the real bridge, event queue and asset cache, and reloads when a file changes.
`--port` (default 4400, `0` for any free port) and `--host` (default `127.0.0.1`) are
its options. It has no asset library, installed themes or linked resources, so a
widget that runs there can still fail to install.

Tests are in `shared/clients/typescript/widget-host/tests`.
