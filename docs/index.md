# Welcome to WoofX3 Documentation

WoofX3 is a unified streaming control plane consisting of various services that work together to provide a powerful streaming experience.

## Services

- **[Barkloader](/barkloader/)** - Rust-based module and plugin system that manages upload, manifest parsing, storage, and sandboxed execution of user-uploaded modules
- **[Workflow Engine](/workflow/)** - Event-driven workflow execution engine with triggers, conditional branching, event aggregation, and sub-workflows

## Cross-cutting

- **[Engine integrity](/services/engine-integrity)** - Modules request, the engine acts: module code never drives the bus directly
- **[Engine capabilities](/services/engine-capabilities)** - How the UI detects which features a connected engine supports, and the rule for adding capability ids
- **[Engine callbacks](/services/engine-callbacks)** - How the engine reaches its clients: webhooks to a callback URL and the event stream over the capnweb session, the requests it asks, and which client and transport each goes to
- **[CloudEvents](/services/cloudevents)** - Inter-service messaging format and the canonical NATS subject list
- **[Widget status reports](/services/widget-events)** - How widgets report status, and the `widgetHost` API contract
- **[Widget storage](/services/widget-storage)** - Design: how an overlay widget reads and follows a module's stored values
- **[Asset delivery](/services/asset-delivery)** - How module and user assets reach the browser: URL shape, the sceneManager relay, and barkloader's presigned redirects
- **[Engine settings the UI configures](/services/engine-settings-ui)** - DB-backed settings (asset base URLs, etc.) surfaced through `getEngineInfo()` / `set*()` on `Woofx3EngineApi`
- **[Chat commands & groups: the UI contract](/services/commands-ui)** - Endpoints and webhook callbacks for managing chat commands and the user groups that gate them
- **[Contracts](/services/contracts)** - The rules every cross-component contract follows: one source, everything else generated, CI regenerates and compares, input checked at run time against the generated schema
- **[Adding a platform integration](/services/platform-integrations)** - How a platform's native subscriptions map to events in the event rules, how an engine on the proxy transport derives which subscriptions it holds and which events it drops, and the steps and coverage test for a new platform
- **[Platform gateway contract](/services/platform-gateway)** - The action catalog every component uses to post to a streaming platform: subjects, request and reply shapes, validation, and the Go and TypeScript code generated from one contract
- **[Chat moderation](/services/moderation)** - Bot-style chat filters (links, caps, repetition, symbols, banned phrases) run by the connectors host on every platform, acting through the platform gateway
- **[Twitch channel controls](/services/twitch-channel)** - The Twitch api commands (title, category, tags, markers, timeouts), what modules reach through `ctx.twitch`, and the chatbot's `!title`, `!category` and `!marker`
- **[Module settings: the UI contract](/services/module-settings-ui)** - Endpoints for reading and writing a module's engine-typed configuration values (`ctx.module.settings`)
- **[Config bundles](/services/config-bundles)** - Export, preview and import a creator's workflows, commands, groups and resource instances as one portable file
- **[Scene documents](/services/scene-documents)** - How a saved scene reaches every overlay as sequenced ops, without reloading
- **[Stream sessions](/services/stream-sessions)** - The logical span a broadcast belongs to: the partition key every event is stamped with
- **[Marketplace installs](/services/marketplace-install)** - How the engine installs a marketplace listing by id: the buyer token it forwards, the download host allowlist, size and SHA-256 checks, the consent check and the install key
- **[Marketplace catalog](/services/marketplace-catalog)** - Catalog reads through the engine: search, counts, a listing, an author page and a quote, answered with the marketplace's JSON unchanged, and the error format a caller parses
- **[Connectors host](/services/connectors)** - The service that runs platform and local-app adapters while they are linked and enabled: adapter states, served subjects, the scoped bus, configuration and `/health`
- **[Companion gateway](/services/companion-gateway)** - How the connectors host finds a route to an endpoint on the streamer's network: endpoint claims, route policies, the bridge-open cap, route changes, and the sessions it holds for module code's requests to its own endpoints
- **[Companion gateway module requests](/services/companion-module-requests)** - The contract module code reaches its own local endpoints through: the `engine.companion_module.request` request and reply, their validation, and the TypeScript and Rust code generated from one contract
- **[Local endpoints and the companion bridge](/services/local-endpoints)** - How the engine reaches a module's `local[]` endpoints: straight to the address, or through the woofx3 companion's bridge for a cloud engine
- **[OBS control](/services/obs)** - Connecting OBS, the `ctx.obs` host extension the OBS module calls, and the `engine.obs.execute` request/reply contract
- **[Analytics](/services/analytics)** - Design: turning stream events into per-session and lifetime totals, and why counters are not that
- **[User page forms](/services/user-page-forms)** - How form submissions from public user pages reach the engine: the delivery API, its failure modes, and the `userpage.form.submitted` trigger
- **[Viewer facts](/services/viewer-facts)** - Per-viewer values defined as data: fact definitions, aggregates, the `where` tree, how events are counted before workflows run, segments and their enter/leave events, and `${viewer.*}` in workflows
- **[Local UI settings](/services/local-ui-settings)** - The dashboard's own data kept by the engine for a dashboard without an account: engine-wide revisions, tombstones, conflict checks and how a sync with Convex reads them
- **[Browser pairing](/services/pairing)** - How a web app gets its own client of a local or self-hosted engine: the code a browser shows, approval from a client the operator already has, origin binding and the limits

## Getting Started

Browse the documentation using the sidebar to learn about each service.
