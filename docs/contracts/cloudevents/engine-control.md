# Engine control subjects

The request subjects that drive OBS and apply scenes.

## Engine control

### OBS control (`engine.obs.execute`)

barkloader's `ctx.obs` host extension controls OBS through the connectors host's obs adapter
with a request/reply CloudEvent on `engine.obs.execute`, on behalf of module
code holding the `obs.control` permission. Every request is answered with `{ ok, error? }`. `ctx.obs.listScenes` and its siblings read OBS
over the separate, read-only `engine.obs_options.get`. See [OBS control](../../services/connectors/obs/index.md).

### Scene control (`engine.scene.apply`)

The workflow engine's `scene.widget.visibility` action changes a scene with a
request/reply CloudEvent on `engine.scene.apply`, answered by the scene
manager with `{ "status": "ok" }` or `{ "status": "failed", "error": "<reason>" }`.
Its `data` is
`{ command: "set_placement_visibility", sceneId, placementId, visible }`
(the `SceneCommand` schema of the [scene contract](./message-contracts.md#message-contracts)). A
request that does not fit the contract is answered `{ "status": "failed", "error" }` and
changes nothing, and so is a message with no reply subject. The scene manager applies it as an op on the
published scene, so it reaches overlays and editors like any other change
(see [Scene documents](../../services/scene-manager/scene-documents.md)). See
[Task types → scene.widget.visibility](../../services/workflow/tasks.md#scene-widget-visibility).
