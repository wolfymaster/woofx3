# Asset delivery

Module and user assets are served over HTTP through a public,
token-independent surface on sceneManager. Every asset URL is the asset's
repository key under one base:

```
{sceneManagerUrl}/assets/modules/{moduleKey}/{versionDir}/widgets/{manifestId}/{path}
{sceneManagerUrl}/assets/modules/{moduleKey}/{versionDir}/assets/{path}
{sceneManagerUrl}/assets/user/{resourceId}/{fileName}
```

`sceneManagerUrl` is the `scene.publicUrl` engine setting, falling back to
the required `WOOFX3_SCENE_MANAGER_URL` (see
[Engine settings the UI configures](../api/engine-settings.md)).

- **`modules/`** holds files unpacked from an installed module bundle.
  `versionDir` is the content-hash segment of the module's composite key
  (`{id}:{version}:{hash}`), so every version's files live under their
  own directory: upgrading a module never overwrites a previous version's
  bytes, and a key never changes content. The bundled `woofx3` widgets are
  an ordinary module under this prefix.
  Only what a browser renders is served: files under `widgets/`, `themes/`
  and `assets/` inside the version directory. Every other key, the
  server-side function sources (`functions/...`) and the manifest included,
  is refused like an unknown prefix. Widget, theme and asset files are public
  and carry no per-viewer capability: anyone holding an overlay URL can read
  them, as the engine's operator already can on a self-hosted install.
  Install enforces the split instead of trusting authors: a function must
  live under `functions/`, an asset under `assets/`, a widget's `assets`
  directory under `widgets/`, and a theme file under `themes/` or `assets/`,
  or the manifest is rejected. Files keep their path inside that directory, so
  relative URLs between a widget's files still resolve, but no declaration can
  move function source into a served directory.
- **`user/`** holds generic user uploads — photos, video, audio a
  streamer stores through the control plane. Each resource occupies its
  own directory, so a derived thumbnail (`.../{resourceId}/thumbnail.png`)
  sits beside the upload it came from and is removed with it. These keys
  carry no version: replacing an upload means creating a new resource.
- **`user/custom-modules/`** holds module archives uploaded for the engine
  to install (resources of kind `module`, declared with
  `requestUploadUrl({ kind: "custom_module", ... })`). They are stored, counted and
  purged like any other upload, but are never served: barkloader refuses
  every key under this directory as it refuses an unknown prefix, and the
  api reports no `url` for them. A media upload cannot take
  `custom-modules` as its resource id.
  `installModuleFromResource` installs one: the api reads it back through
  barkloader's service-only `GET /assets/custom-module`, checks the
  manifest against the caller's approval, and hands it to barkloader like
  any other install. The installed module records the resource as its
  `uploadResourceId`, and the resource cannot be deleted while the module
  is installed.

The api builds resource URLs, the workflow engine builds
`${woofx3_asset_url:...}` token values (see
[Expressions](../workflow/expressions.md)), and barkloader builds each
widget's resource base URL — all from the same setting.

## How an asset request is served

```
browser
  └─> GET {sceneManagerUrl}/assets/{key}          sceneManager
        └─> GET {barkloaderUrl}/assets/{key}      barkloader (not browser-reachable)
              ├─ S3 backend, not a widget bundle file → 302 to a presigned GET URL
              └─ file backend, or a widget bundle file → 200 with the bytes
```

sceneManager claims only `/assets/modules/` and `/assets/user/` here (and
`/assets/upload/`, `/assets/media/` and `/assets/read/`, below); its own static files under `/assets/` (such as `widget-host-shim.js`) are served
from its public directory. It forwards the path still percent-encoded,
relays `Location`, `Content-Type` and `Cache-Control`, and never follows a
redirect, so presigned bytes go straight from the bucket to the browser.

Barkloader checks that the key exists before redirecting, so a missing key
is the same 404 as any other rejection rather than a redirect to a storage
error. Presigned URLs are valid for 12 hours.

A browser checks a frame's policy again on a redirect, so barkloader's frame
answer names the bucket's origin as `storageOrigin`, and the frame allows it for
fonts, images and media. That only holds when the origin belongs to the bucket
alone (`{bucket}.host`). A store using path-style URLs shares its host with other
buckets, so barkloader does not redirect to it: it serves those files itself,
holding each in memory and without range requests.

Widget bundle files (`modules/{moduleKey}/{versionDir}/widgets/...`) are
always served inline. A browser resolves a stylesheet's `url(...)` and a
module script's relative `import` against the URL it finally loaded from;
after a redirect that is a presigned URL, and the sibling it points at
would carry no signature.

### Caching

| Response | `Cache-Control` | Why |
|---|---|---|
| Inline `modules/` bytes | `public, max-age=31536000, immutable` | Keys are content-addressed |
| Inline `user/` bytes | `public, max-age=60, must-revalidate` | A thumbnail is written after its original |
| Redirect | `public, max-age=3600` | Well inside the presigned URL's 12 hours |

### Stored documents are inert

A stored file is never allowed to run as a page on the engine's origin. Barkloader
sends `X-Content-Type-Options: nosniff` with every asset, and
`Content-Security-Policy: sandbox; default-src 'none'` with html, svg and xml
types. A `user/` file of one of those types is also sent as
`Content-Disposition: attachment`. Content types come from a fixed table of
extensions; anything else is served as `application/octet-stream`.

The scene manager relays those headers unchanged, so a browser sees the same
protection and the same attachment rule. The one exception is the sandbox on
files under `/assets/modules/{module}/{version}/widgets/` and `.../themes/`,
which a widget frame loads as its own scripts, styles, fonts and media; those
are the module's own code and still carry `nosniff`.

## How an upload is stored

A caller never sends bytes through the api. It asks for a grant, PUTs
once to the URL the grant names, then reports completion:

```
browser
  ├─> api.requestUploadUrl(...)                    api (capnweb)
  │     └─> POST {barkloaderUrl}/assets/upload-url barkloader
  │           ├─ relay (default) → PUT {scene.publicUrl}/assets/upload/{token}
  │           └─ direct, S3 only → presigned PUT at the bucket
  ├─> PUT {uploadUrl}  (bytes, exactly the grant's headers)
  └─> api.completeUpload(resourceId, size)         row becomes "ready"
```

The grant's shape is identical either way, so nothing upstream branches on
the provider or the mode.

A grant admits exactly the `size` it was requested for. On S3 the presigned
PUT signs `Content-Length`; on the relay the token carries the length. A
body of any other length is refused, so a grant can never store more than
was asked for, and the resource row, created with that size before any
bytes are sent, accounts for everything the grant can store.
`getResourceUsage()` totals the sizes of every file row, pending ones
included, for a caller that budgets storage. The grant's headers include
`Content-Length`; a browser cannot set that header itself, and `fetch`
sends the body's own length, which is the same value for the file the
grant was requested for.

A single grant is capped at 512 MiB when relayed and at R2's single-PUT
limit (5 GiB less 5 MiB) when presigned; larger requests are refused when
the grant is requested.

### Relay or direct

`storage.uploadMode` chooses where the browser sends the bytes: `relay`
(the default) or `direct`. The file backend cannot presign and always
relays, whatever the setting says.

Relay is the default because a presigned PUT straight at a bucket only
works from a browser if that bucket carries a CORS policy allowing PUT
from the dashboard's origin. A bucket without one — which is what a fresh
R2 or S3 bucket is — refuses the preflight, so the upload fails before a
byte is sent, and nothing in the engine can see it happen: the failure is
between the browser and the bucket. The relay goes through an edge that
already answers the preflight, so uploads work against any backend with
no bucket configuration.

Set `direct` to spend the bucket's bandwidth instead of the engine's, once
that bucket allows `PUT` with `content-type` from the dashboard's origin.

When relaying, the PUT lands on sceneManager, the only browser-reachable
edge, which streams the body on to barkloader without buffering it and
relays the answer:

```
browser
  └─> PUT {sceneManagerUrl}/assets/upload/{token}  sceneManager
        └─> PUT {barkloaderUrl}/assets/upload/{token}
```

Barkloader writes the bytes through the same repository either way, so a
relayed upload lands in the same bucket a presigned one would.

`/assets/upload/{token}` accepts only PUT (405 otherwise) and answers a
CORS preflight allowing PUT with `Content-Type`, since the dashboard is a
different origin. The token is a bearer capability in the URL, so no
origin is privileged over another. An upload over the size limit is
refused from its declared `Content-Length` before any bytes are relayed;
the limit is 512 MiB, and sceneManager and barkloader must agree on it.

The token is an HMAC-signed grant naming one key, one content type, one
byte length and one expiry (`barkloader/app/src/services/upload_token.rs`).
Barkloader holds the signing secret and is the only party that judges it.
It refuses a grant that is expired (410), forged or not under `user/`
(403), sent as a content type or declared length other than the one it was
issued for (403), whose body runs past its length (413) or ends short of
it (400), or whose key already holds an object (409) — a stored object is the record that the
grant was spent, which makes a grant single-use without a table of spent
tokens. Bytes are written to a staging file and renamed into place, so a
key never names a half-written object.

## Thumbnails

`api.requestProcessing(resourceId)` asks barkloader to derive
`thumbnail.png` beside the upload. It returns once the work is accepted;
the result lands on the resource as `thumbnailUrl`.

An image is decoded, bounded to 512 px on its longest edge and re-encoded
as PNG. Audio has nothing to show and keeps a null thumbnail.

The engine carries no video decoder, so a video's thumbnail is made from a
frame the caller captures — a browser can already play the clip. The
caller uploads that frame as the video's poster, then asks for processing:

```
browser
  ├─> capture one frame of the video as an image
  ├─> api.requestPosterUploadUrl(resourceId, contentType, size)
  │     └─> POST {barkloaderUrl}/assets/poster-upload-url
  ├─> PUT {uploadUrl}  (the frame, exactly the grant's headers)
  └─> api.requestProcessing(resourceId)
```

The poster grant has the same shape and rules as an upload grant, minus
the resource: a poster is not a resource and no row points at it.
Barkloader runs it through the image path, so what is stored as the
thumbnail is always the engine's own re-encoding, and then deletes the
poster whether or not it decoded, which frees the grant's key for a
replacement. A video
processed with no poster keeps a null thumbnail, as audio does.

## The `<base>` tag

A widget document references its sibling files (`style.css`, `logo.png`,
…) by plain relative path. The frame assembler injects a `<base>` tag
immediately after the boot payload script and the shim script so those
resolve against the widget's asset root:

```html
<script>window.__WOOFX3_WIDGET_BOOT__ = { ... };</script>
<script src="/assets/widget-host-shim.js"></script>
<base href="https://scene.example.com/assets/modules/spotify_sr/3f9c2a1b/widgets/now_playing/">
```

The href is barkloader's `resourceBaseUrl` from
`GET /widgets/{moduleKey}/{manifestId}/frame`, built from the same setting
and the module's currently installed `versionDir`:

```
{sceneManagerUrl}/assets/modules/{moduleKey}/{versionDir}/widgets/{manifestId}/
```

Upgrading a module changes the base URL rather than the bytes behind it.
An operator pointing `scene.publicUrl` at a different host (e.g. behind a
tunnel or reverse proxy) changes where **every** widget's assets resolve
from, uniformly — and where overlay browser-source links point, since it's
the same setting.

Barkloader resolves each frame (entry HTML, `resourceBaseUrl`, theme) once and
serves it from memory after that, keyed by module, widget, theme and the
public URL. An install, upgrade, rollback, uninstall or storage backend swap
clears every cached frame, so the next request resolves against what is
installed now. A changed `scene.publicUrl` needs no clear: it is part of the
key.

## Traversal pipeline

Barkloader is the gate. `sanitize_asset_key`
(`barkloader/app/src/routes/assets.rs`) runs, in binding order:

1. **Decode**: strict percent-decoding — `%` must be followed by two hex
   digits and the result must be valid UTF-8.
2. **Reject backslashes.**
3. **Canonicalize**: drop empty segments, collapsing duplicate, leading
   and trailing slashes.
4. **Reject `.` and `..`**: either segment rejects the key; neither is
   ever resolved.
5. **Require an allowlisted prefix**: `modules/` or `user/`.

Every rejection — traversal attempt, bad prefix, missing key — is a bare
404, so a caller cannot probe the key space.

The same rejection is enforced upstream, at module-install time: barkloader's
`normalize_rel_path` rejects any `..`-containing path — including one that only
appears as a raw ZIP archive member name, not just a manifest-declared string —
before it can become a repository write (see
[Module manifest reference](../../contracts/module-manifest/index.md)).

## External media

A placement's media setting can name a file hosted outside the engine:
`{ "source": "url", "name", "url", "type" }`, beside the library's
`{ "id", "name", "url", "type" }`. A widget's frame only loads images and
media from the engine's origins (see
[What a frame may load](../../libraries/module-sdk.md#what-a-frame-may-load)), so
sceneManager points such a value's `url` at the engine's media proxy before
it reaches an overlay:

```
browser (widget frame)
  └─> GET {publicUrl}/assets/media/{token}               sceneManager
        └─> GET {barkloaderUrl}/assets/media/{token}     barkloader
              └─> GET https://the.file/elsewhere.mp4     the upstream host
```

### What is rewritten

An object in placement settings, at any depth, marked `"source": "url"`
with an absolute http(s) `url`: the shape the dashboard's picker stores for
a file hosted elsewhere. Nothing else is: library values carry the engine's
own URLs, and a bare string or an unmarked object cannot be told apart from
a link or an API endpoint a widget calls. A URL already on the engine's
public origin is left as it is.

The placement's meta carries `mediaProxyBase`, set when the widget is framed:
the proxy's URL
prefix under barkloader's public URL (taken from the widget's resource base
URL, so a public URL with a path prefix keeps it). The rewrite happens
everywhere sceneManager hands settings to an overlay:

- the scene page and `GET /scene/{id}/config` (the overlay's view of the
  scene document, see [Scene documents](./scene-documents.md#what-overlays-see));
- every SSE `scene-ops` event, so a live edit in the scene editor reaches a
  widget already pointed at the proxy without reloading its frame;
- `POST /scene/{id}/draft-config` (below);
- an alert widget's frame, whose boot payload carries its settings (see
  [Alerts](#alerts-every-media-setting-is-signed) below).

All of these derive the settings with one function,
`MediaProxy.overlaySettings` (`sceneManager/src/scene/media-proxy.ts`),
which rewrites with the same helper the page uses for a draft answer's
`mediaUrls` (`replaceMediaUrls` in `public/scene-manager/media-url.ts`).

Media that does not arrive as a picker-shaped setting is not rewritten, and
a widget's frame cannot load it from another host: a URL in a
bare string setting, or one in the raw event a widget receives through
`onEvent` (a clip thumbnail, an image from another emote service). A
picker-shaped setting of an alert widget is rewritten even when the alert
step filled it from event data (see below). The one exception is images from Twitch's CDN,
which the frame's policy allows. A widget shows
external media only through a `media` / `asset` setting the picker filled,
or from Twitch's CDN.

### Drafts: only what an editor chose is signed

`POST /scene/{id}/draft-config` is authorized by an overlay session, which
anything showing the overlay holds, so the placements it posts are not
trusted to choose what the engine fetches. It signs a URL only when that
URL is already in the scene's published or draft document, where only an
editor (through its authenticated editor socket) or a save puts it. A URL
the editor has just picked reaches the document as the editor's op, whose
`scene-ops` event makes the previewing page ask for its draft again, and
the URL is signed then.

The answer carries `mediaUrls`: per placement id, each URL signed mapped to
its proxy URL. The editor posts settings to a previewing page as they are
typed, and the page points them at the proxy with that map. Each answer
replaces the last, so the page holds only what the newest draft names, and
a URL it has signed no longer asks for another draft.

### Alerts: every media setting is signed

An alert widget's settings come from the workflow's alert step, with its
expressions resolved, so a media setting may hold a URL the streamer typed
into the step or one filled from event data at runtime. An alert frame points every picker-shaped external media value in the
delivered settings at the proxy, wherever the URL came from.

What bounds the engine's fetches here is the proxy itself, not which URLs
get signed: it connects only to public addresses (redirects included),
relays only image, audio and video content within its size limits, and
caps its relay budget, concurrent relays and time per request. An alert
frame is reached only through the delivered alert, so its settings are
those the scene manager validated and delivered to the scene.

### On the page: refreshing before expiry

The page fetches its scene again six hours before the soonest proxy URL it
holds expires, which brings fresh URLs. When that fetch brings nothing (the
server is unreachable, or a draft preview is refused), it tries again after
a minute, doubling to half an hour, never later than the expiry, so a page
that lost the server for a while gets its media back soon after.

### The token

`{base64url(url)}.{expiresAt}.{hex HMAC-SHA256(key, base64url(url) + "." + expiresAt)}`,
where `expiresAt` is in unix seconds and `key` is HMAC-SHA256 of the label
`woofx3 media proxy v1` under the engine secret (`WOOFX3_BARKLOADER_KEY`).
sceneManager signs, barkloader verifies; the label keeps these signatures
apart from upload grants made with the same secret. URLs over 2048 bytes
are not signed and stay as entered.

A token is good for at least a day and at most two: its expiry is a day
from minting, rounded up to the next whole day, so every proxy URL minted
for one file on one day is the same URL and browsers keep their cached
copy. An overlay can stay open for days, so the scene page reads the
expiries of the proxy URLs it holds (only URLs under the placement's own
`mediaProxyBase` whose last segment is a whole token) and, six hours before
the soonest, fetches its scene again (`/config`, or its draft while
previewing one), which brings fresh URLs; a widget sees new URLs for the
same files about once a day. A token grants only what the proxy does for
that one URL, under the relay budget below, until it expires, and rotating
the secret revokes every token.

### What the proxy fetches and relays

- A token that does not verify, or has expired, gets a bare 404.
- **http or https**, with no credentials in the URL. Plain http is allowed
  because the browser never sees the upstream: the overlay loads the file
  from the engine either way, and the address checks are what keep the
  fetch off private networks.
- Every address a host resolves to must be public: loopback, private
  (RFC 1918), link-local (and so cloud metadata), CGNAT, multicast,
  reserved and documentation ranges are refused, and so is IPv6 outside
  global unicast (`2000::/3`), among it unique local, deprecated site-local
  and discard-only addresses. IPv6 forms that carry an IPv4 address
  (mapped, compatible, translated, NAT64 `64:ff9b::/96` and the local-use
  `64:ff9b:1::/48`, 6to4) are judged by that IPv4 address; Teredo is
  refused outright. The check runs in the resolver the connection is made
  from, so the address vetted is the address connected to, and a literal
  address in the URL is checked the same way. An `HTTP_PROXY` in the
  environment is ignored.
- Redirects are followed by the proxy, at most 5, and every hop is checked
  like the first.
- Only `Range` and `If-Range` are forwarded from the browser; no cookies or
  authorization go upstream.
- Only a 200 or 206 with an `image/*`, `audio/*` or `video/*`
  `Content-Type` and no content encoding is relayed (a 416 passes through
  as is); anything else is a 502, and a refused destination a 403.
- The file may be at most 512 MiB, the largest upload the engine accepts,
  judged by `Content-Length` or the total in `Content-Range`, and counted as
  it streams.
- Timeouts: 5 s to connect, 15 s to the response headers, 30 s between
  reads of the body. A long video streams for as long as it keeps arriving.
- **Relay budget**: each upstream URL may relay 2 GiB per 15 minutes,
  counted from its first request (`barkloader/app/src/services/media_budget.rs`).
  It is shared by every token for that URL, so a leaked token cannot pull a
  file on a loop. Bytes relayed are counted, not requests, so the many small
  `Range` requests a video makes as it seeks and loops cost what they carry;
  each request is also charged 256 KiB, so requests that relay nothing run
  out too. At most 4 relays of one URL, and 64 in all, run at once; a
  request past either gets 429 with `Retry-After: 1` before the upstream is
  asked. Once the upstream's headers arrive, the response's declared length
  (8 MiB when it declares none) is reserved against the budget, so relays
  running side by side count against each other before any bytes arrive; a
  request whose reservation finds the budget used up gets 429. Bytes past a
  relay's reservation are charged as they stream, and the relay is ended once
  they run the budget out; what a relay reserved and did not send (the
  viewer went away) is given back when it ends. A URL therefore overruns its
  budget by at most the reservations of the relays running when it runs
  out. Past it, the proxy answers 429 with a `Retry-After` until the window
  ends, which sceneManager relays. At most 4096 URLs are tracked at once; a
  URL is let go only once its window has ended and no relay of it is
  running, and while none can be, an unseen URL gets 429.

The response carries the upstream's `Content-Type`, `Content-Length`,
`Content-Range`, `Accept-Ranges`, `ETag` and `Last-Modified`, plus
`X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`,
`Cache-Control: public, max-age=3600` (the upstream's file may change), and
`Content-Security-Policy: default-src 'none'; …; sandbox`, so a relayed SVG
opened directly cannot run as a page on the engine's origin. A 416, a 429
and every failure are `Cache-Control: no-store`. There is no server-side
cache: barkloader's only cache is the in-memory one of resolved widget
frames, cleared when installed modules change, and a disk cache for upstream
files that may change under the same URL would be a new facility of its
own, so the relay budget is what bounds the fetching instead.
Browsers cache by the URL, which stays the same for a day. sceneManager adds no CORS headers: frames load the file through
`img`, `video` and `audio` elements, which need none, and no other origin
has a reason to read the bytes.

## Widgets reading a file's bytes

An `<img>`, `<audio>` or `<video>` follows the redirect to presigned storage
without asking anyone. A script that reads the bytes (a Lottie animation, a
data file) cannot: a widget frame is sandboxed with an opaque origin, so its
`fetch` reaches the bucket as `Origin: null`, and the bucket sends no CORS
headers. Widgets read such files through the host instead:

```
widget ─ host.assets.load(ref) ─> shim ─ asset.load {id, path} ─> overlay page
  overlay page: in scope for this frame's module?  no ─> asset.error out_of_scope
  overlay page ─> GET {sceneManagerUrl}/assets/read/{key}     sceneManager
                    └─> GET {barkloaderUrl}/assets/{key}, following the redirect here
  overlay page ─ asset.value {id, contentType, bytes} ─> shim ─> WidgetAsset
```

- **Reference.** `ref` is a media setting's value (`{ url, ... }`), an engine
  asset URL, or a path relative to the widget's own resources. The shim keeps
  only the path, since the engine answers under more than one origin; a
  reference outside `/assets/user/` and `/assets/modules/` is refused in the
  frame as `not_engine_asset`, and the widget may fetch it itself.
- **Scope.** A widget reads any file in the asset library and its own
  module's files (`/assets/modules/{its module}/...`), nothing else. The
  rules are module-sdk's `parseEngineAssetPath` and `widgetMayRead`, which
  the shim, the preview host, the page and the read route all use. The page
  decides, from the module the scene record (or the alert layout) names for
  the frame, never from what the widget claims. Each path segment is judged
  decoded, so an encoded separator or dot segment cannot step out.
- **`/assets/read/{key}`** serves what `/assets/{key}` serves, so it needs no
  session. It sends no CORS headers (only the page reads it), relays
  `Content-Type`, `Content-Length`, `ETag` and `Last-Modified`, passes
  `If-None-Match` and `If-Modified-Since` through to storage, and answers as a
  sandboxed, non-sniffed document, so an uploaded HTML file opened there never
  runs on the origin holding overlay sessions. `modules/` responses are cached
  for good; `user/` responses are revalidated on every use.
- **Read ahead.** One cache serves the page, so a file asked for by several
  frames at once is read once. The library files a placement's settings name
  that a script will read (any type but image, video, audio or font) are read
  as soon as the placement is mounted, while its frame loads; an alert's are
  read as soon as it is delivered, before its turn in the queue. The widget's
  ask then finds the bytes already on the page. The page holds a file for a
  minute after it arrives; later asks go to the browser's cache, which
  revalidates an upload (so a replaced one is picked up) at the cost of a
  round trip and no download.
- **No connections of its own.** Every widget frame is served with
  `connect-src 'none'` (see
  [What a frame may load](../../libraries/module-sdk.md#what-a-frame-may-load)), so
  widget code cannot `fetch`, open a socket or send a beacon. What it needs
  from the network it asks the host for; a file hosted outside the engine is
  for elements to load by URL, not for a script to read.
- **Failures** always reach the widget: `not_found`, `unavailable`,
  `out_of_scope`, `disposed`. There is no size limit; a large file is slow on
  its first read, never refused.

## Why asset URLs are public, not token-scoped

Asset URLs are built server-side before any specific scene or overlay token
is known — a single workflow execution may fan out to whichever scenes end
up rendering it — so there is no token to embed in them. Assets are
therefore public by design at every layer; only the storage bucket is
private, and presigned URLs are how bytes leave it. Scene pages, alert
frames and event streams stay behind an overlay token and session. A scene
widget's frame document is public too: it is the widget's code and nothing
else, and the placement reaches it through the URL's fragment.
