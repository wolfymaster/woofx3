# Scene manager

The scene manager (`sceneManager/`) is the Bun service that serves what an overlay and the
scene editor load: scene documents and their live updates, widget frames, module and user
assets, and the upload relay. OBS browser sources and the dashboard's preview connect to it.
It reads its data through [db-proxy](../db/index.md) and listens for scene changes on the
[message bus](../message-bus/index.md).

## What it serves

| Path | What it is |
| --- | --- |
| `/scene/:sceneId` | The overlay page for a scene |
| `/scene/:sceneId/config`, `/draft-config` | The scene's published and draft configuration |
| `/scene/:sceneId/events` and the `delivered`, `started` and `completed` acknowledgements | The live event stream an overlay follows and how it reports back |
| `/scene/:sceneId/widget/:instanceId/status`, `/storage` | A widget's status reports and stored values |
| `/frames/:moduleId/:manifestId` | A widget's frame document |
| `/assets/*`, `/assets/read/*`, `/assets/upload/:grant` | Module and user assets, the file reads a widget makes and the upload relay |
| `/health` | Liveness, which the orchestrator checks |

Its static files are in `public/`, shipped next to the binary. Its port is assigned by the
orchestrator (`WOOFX3_SCENE_MANAGER_PORT`) and kept between boots, because streamers copy
it into OBS. Which origins may call it is set by `WOOFX3_SCENE_MANAGER_ALLOWED_ORIGINS`;
see [Host and Origin checks](../../operations/deployment.md#host-and-origin-checks). It
starts after the message bus and db-proxy, and the [edge](../edge/index.md) routes every
path that is not the api's to it.

## Features

| Page | What it covers |
| --- | --- |
| [Scene documents](./scene-documents.md) | How a saved scene reaches every overlay as sequenced operations |
| [Composition preview](./composition-preview.md) | How the dashboard shows an alert being edited, with the real runtime and widget frames |
| [Widget status reports](./widget-events.md) | How widgets report status, and the `widgetHost` contract |
| [Widget storage](./widget-storage.md) | How a widget reads and follows a module's stored values |
| [Asset delivery](./asset-delivery.md) | How module and user assets reach the browser |

## APIs and contracts

| Surface | Where it is defined | Page |
| --- | --- | --- |
| `engine.scene.apply` request | `shared/contracts/scene/openapi.yaml` | [Message contracts](../../contracts/cloudevents/message-contracts.md) |
| Widget host (the frame and page around a widget) | `shared/clients/typescript/widget-host` | [Widget host](../../libraries/widget-host.md) |
| Composition model and renderer | `@woofx3/scene` | [Clients](../../libraries/clients.md#scene) |
| Module widgets and themes | the module manifest | [Widgets and themes](../../contracts/module-manifest/widgets-and-themes.md) |
| Host and Origin checks | `@woofx3/common/http` | [Common utilities](../../libraries/common-utilities.md) |
