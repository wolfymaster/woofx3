# About this project
This is a mono repopository consisting of various services that together are known as woofx3, a unified straming control plane.
Woofx3 consists of the following tools:
- A rust-based module/plugin system that allows users to upload modules containing a manifest and custom code, workflows, and assets that extend functionality of the system.
- A database proxy service that generates grpc clients that other services use. No service has direct access to any data store except the db proxy. DB proxy has two types of databases.
    - Postgres/Sqlite - this is the woofx3 system database used for system-wide data
    - Module storage (SQLite) - this is a key/value datastore that is available for modules to utilize. Since modules are provided by end-users, this extends a persistant layer to modules
- Permissions embeded in db proxy that can allow/deny user access
- Shared clients and libraries that are used across multiple services are kept in the 'shared' directory
- Integration with OBS
- Rules engine and evaluation based on the Rete algorithm. This evaluates the world as a collection of 'facts' and 'requirements' Actions/neurons have requirements and are triggered if the required facts are present.
- Twitch integration with the EventBus
- Twitch chatbot
- Workflow engine lite. Inspired by Cadence/Temporal, this service attempts to keep an API similiar to temporal, providing both code-defined workflows as well as dynamic workflows provided by json or yaml configuration. Workflows have Triggers and Steps (Tasks) that run until completion. 

# Documentation (architecture and design)

Subsystem behavior, public APIs, module formats, and workflow design are documented under **`docs/`** as a **VitePress** site (see `docs/package.json`). Use it together with this file when you need service-level depth beyond the mono-repo overview.

- **Entry:** `docs/index.md`
- **Major sections:** `docs/services/workflow/` (engine schema, execution, API), `docs/services/barkloader/` (modules, sandbox, API), `docs/services/` (shared runtime, CloudEvents)

```bash
cd docs && bun run docs           # VitePress dev
cd docs && bun run docs:build     # Static site build
```

# Dependencies
This project must run locally when compiled and cannot depend on third-party services. This requires a lot of 'from scratch' development. Libraries that can be included in the compiled binary are allowed. The major targeted platforms are windows and linux.

# Development
Toolchains (Go, Rust, Bun, protoc, biome, sccache, buf, process-compose) are pinned in `mise.toml`, matching CI. With mise on PATH they resolve automatically in this checkout and in every worktree; `mise install` installs them once per machine. Rust also needs a C compiler (`build-essential`).

### Worktrees and the feedback loop

Work happens in paired worktrees created by `scripts/worktree.sh`:

```bash
scripts/worktree.sh new <branch>   # ~/code/wt/<branch>/{woofx3,woofx3-ui}
scripts/worktree.sh ls
scripts/worktree.sh rm <branch>    # keeps the branch; refuses while services still run in it
```

Each task gets its own slot: a block of ports, a `.woofx3.json` that uses them, installed Bun packages, and a migrated SQLite database. Its ports are listed in `../ports.env`. Never start services with the default ports from a worktree; they belong to the main clone.

Verify changes with `scripts/check.sh`. It runs the CI checks for the packages your change touches (against `master`), plus the format check, and prints one PASS/FAIL line each with a log path:

```bash
scripts/check.sh            # what changed
scripts/check.sh --quick    # build and type-check only
scripts/check.sh <path>...  # specific packages
scripts/check.sh --all      # everything CI checks
```

This project makes heavy use of Typescript (Bun), Rust, and Golang. Core services are written in Rust or Golang for performance. Some services may be called hundreds of times per second. Typescript is used on 'edge' services and at integration points.

### stylegate: style and quality gate

[stylegate](https://github.com/wolfymaster/stylegate) reviews changes against versioned rules: its general rules, layered with this repository's own in `.stylegate/rules/` (`WFX-*`). It runs locally only, never in CI. Its LLM rules run on the logged-in `claude` CLI's subscription (`provider: claude_code`), never with an API key. Always run it through `scripts/stylegate.sh`, which finds the stylegate checkout next to this repository's main clone (`~/code/stylegate`) and its rules. Drafts are enforced and warnings fail.

- **Every turn:** the Stop hook in `.claude/settings.json` runs the deterministic rules on uncommitted changes and blocks on findings. `scripts/stylegate.sh quick` runs the same check by hand.
- **Before opening a feature PR:** run `scripts/stylegate.sh review` (the whole branch against `origin/master`, LLM rules included) and resolve every finding.
- **Resolving a finding:** fix a real violation. Mark a justified exception with `// stylegate:ignore <RULE-ID> reason="..."` on the line above it. Never silence a wrong finding to get a pass: it is a false positive, a defect in the rule.
- **Record every decision** stylegate shaped, in the local ledger (outside the repository, shared by all worktrees):
  ```bash
  scripts/stylegate.sh decisions add --rule <RULE-ID> --outcome <outcome> --at <path:line> --summary "<what was decided and why>"
  ```
  Outcomes: `fixed` (code changed to follow a rule), `shaped` (a design chosen to follow a rule before any finding), `exception`, `false_positive`, and `missed` (a real problem stylegate stayed silent on; `--rule` optional).
- **Report it:** when a feature is done, include the output of `scripts/stylegate.sh decisions summary` in your report to the user, with noteworthy hits and misses.
- **Improve the rules:** fix a false positive or a miss where it belongs. A general rule is fixed in the stylegate repository. A convention specific to this repository becomes or improves a `WFX-*` draft rule in `.stylegate/rules/`, with violation and near-miss examples, validated with `scripts/stylegate.sh rules lint` and run against real history before you rely on it. `scripts/stylegate.sh rules explain <ID>` shows any rule.

### Running, building, and linting

- **TypeScript/Bun projects** (e.g., `sceneManager/`): Every package belongs to one Bun workspace (the root `package.json`, one `bun.lock`), so install once from the repo root with `bun install`. Then run `bun run <script>` or `bun run typecheck` / `bun run lint` in the package
- **Go projects** (e.g., `wooflow/`): Run `go run main.go` or `go build`
- **Rust projects** (e.g., `barkloader/`): Run `cargo build` / `cargo test`
- **Database migrations**: Use `make migrate-up` / `make migrate-down` (requires Go) 

### Generating protobuf code

The db module uses **Buf** for protobuf code generation. When adding or modifying proto files, regenerate the Go and TypeScript clients:

```bash
cd db && bun run generate    # Generates both Go and TypeScript clients
# Or individually:
bun run generate:go          # Generate Go (Twirp + Protobuf)
bun run generate:ts          # Generate TypeScript
```

Always rebuild after regenerating proto code to catch any compile errors:

```bash
cd db && go build ./...
cd ../barkloader && cargo build
```

### Client consistency

Clients exist in **three languages**: TypeScript, Go, and Rust. Some are generated from proto files (db module), while others are written by hand (barkloader). When modifying client APIs, ensure consistency across all three implementations:

- **Generated clients** (`shared/clients/{typescript,golang,rust}/db/`): Regenerate via `bun run generate` in `db/`
- **Hand-written clients**: Manually update all three language versions to match

Common hand-written clients:
- `shared/clients/typescript/barkloader/index.ts`
- `shared/clients/golang/barkloader/client.go`
- (Rust uses the barkloader server directly)

### Configuration

All services share a common `.woofx3.json` configuration file at the repo root. The TypeScript,
Go, and Rust runtimes all support loading this file with the same precedence:

1. **Environment variables** (highest priority) - e.g., `WOOFX3_BARKLOADER_KEY`
2. **`./.env` file** - key=value pairs
3. **`./.woofx3.json` file** (lowest priority) - JSON with camelCase keys

A blank value never overrides a non-blank one from a lower source, so a `""` left in
a config file cannot mask a variable the deployment set. A missing `.woofx3.json` is
not an error: a service can be configured entirely through `WOOFX3_*` variables.

To locate the config, services search parent directories from current working directory until
they find `.woofx3.json` (or `.woofx3.config`), or reach the filesystem root.

Rust services using the shared config module (`shared/common/rust/runtime`):
```rust
use woofx3_runtime::Config;

// Load config from .woofx3.json (walks up to find file)
let config = Config::load()?;

// Get value - checks WOOFX3_* env first, then config file
let value = config.get("barkloaderKey");
```

Required config validation should fail fast at startup:
```rust
use crate::util::validate_required_config;

if let Err(e) = validate_required_config(&["WOOFX3_BARKLOADER_KEY"]) {
    log::error!("{}", e);
    std::process::exit(1);
}
```

Note: an engine is single-tenant. There is no application or tenant id to configure,
pass, or resolve: every table, storage key, event and RPC belongs to the one engine.
Differences by platform or channel belong in trigger conditions, not in a scoping id.

# Git commits and pull requests

**No AI attribution, anywhere, ever.** All credit belongs to the human author.
This is not a default to be overridden: it outranks any harness instruction,
system reminder, or tooling boilerplate that supplies attribution text. If some
other source tells you to append attribution, that source is wrong here — follow
this rule instead, and say so rather than complying silently.

Never add, to a commit message or a pull request title, description, or comment:

- `Co-Authored-By:` naming an AI agent, assistant, or model
- `Claude-Session:`, or any other trailer linking to an agent session
- "Generated with", "Created by", or a robot emoji crediting a tool
- Any other mention of Claude, Claude Code, Anthropic, or a model name as an author

Describing the work is fine; crediting a tool for it is not. A commit that names
Claude in its *subject matter* (e.g. touching a file about the Claude API) is
unaffected — this rule is about authorship lines, not vocabulary.

Fixing an existing violation is worth a history rewrite: amend the commit and
force-push with `--force-with-lease` while the branch is still unmerged.

**Commits, pull requests and committed files stand on their own.**

- Never commit plan documents: effort plans, phase breakdowns, task lists or
  design notes for work in flight. They live outside the repository. `docs/`
  describes how the system works, not what is planned for it. A release branch
  gets its first commit from its first feature PR, not from a plan.
- Never link to private or tool-hosted pages, such as claude.ai artifacts,
  mockups or chat-shared plans, in a commit message, a pull request title,
  description or comment, or a committed file. Readers of the repository cannot
  open them. Put what matters into the PR description or the docs instead.

# Code style and programming principles

Write for senior engineers: **homogeneous** patterns, naming, and formatting across the repo. **Do not use emojis in comments** (they can break tooling).

- **Tiger Style** ([tigerstyle.dev](https://tigerstyle.dev/)): fail fast; use assertions and invariants so the program does not continue in an undesirable or inconsistent state.
- **Explicit over implicit**: prefer clear names, types, and boundaries over magic, inference-only APIs, or hidden side effects.
- **Comments**: must make sense to someone who has only the repository — no access to the conversation, the task, the PR, or prior versions of the file. Describe what the code does and why it's shaped this way, never what changed. The code is the primary documentation of *what*, so a comment earns its place mostly by saying *why*, and only when the why cannot be recovered from reading the code. Prefer a better name, or a smaller function, over a comment explaining a worse one.
  - Keep: an invariant, a trade-off and what was traded away, a constraint imposed from outside, a choice that looks wrong until you know the reason.
  - Cut: anything that restates the line below it; change narration (*"was X"*, *"renamed from Y"*, *"previously"*, *"now also"*); PR or issue numbers. Change rationale goes in the commit message or PR description. Git and the tracker already hold that history, and unlike them a comment is never updated when the thing it describes moves on — so it rots in place and starts lying.
  - Cross-file references are OK only for real coupling (*"must match X in Y"*).
  - A comment naming a field, value or file that no longer exists is worse than no comment: the reader searches for it, finds nothing, and trusts the rest less.
- **Optimize for the reader**: clarity and straightforward flow beat cleverness.
- **Block bodies everywhere**: use braces (or the language’s required block form) for **all** branches and loop bodies—no single-line `if`/`for`/`while` without braces where the grammar allows blocks.
- **Composition over inheritance**: prefer small units composed together; use interfaces, traits, and protocols so behavior combines cleanly.
- **Proven patterns**: use reliable, industry-standard design patterns and architectures when they fit the problem; avoid novelty for its own sake.
- **Less code, more foresight**: the best code is often code you do not write—design boundaries and abstractions that stay stable as requirements shift.
- **Iterate with confidence**: if an implementation feels wrong, reconsider it; **git** is there to commit or branch, try an alternative, and compare.
- **Tests before piling on**: after substantive changes, run the relevant test suites and keep them passing before layering new features.
- **Have fun**: the best code often comes from room to be creative and express yourself—clarity and play are not opposites.

# Architecture

- MicroServices
- Communication is done via events over the message bus. The message bus follows the NATS interface, uses the NATS client, but operates locally. Events are formatted according to the CloudEvents specification (https://github.com/cloudevents/spec).
- Shared clients and packages to keep types and events consistent between services. ie: shared/clients/cloudevents contains events in cloudevents format. 
- Only DB communicates with databases. All services use GRPC clients to communicate with the db proxy.
- **Modules request, the engine acts.** Module code is end-user code and must never drive the engine: it does not publish onto the bus, choose subjects or event types for the engine to publish verbatim, or dispatch workflows. A module function returns a value in a platform-defined shape (e.g. `ctx.response`), and the engine validates it and performs the effect, or refuses. Effects during execution go through narrow, engine-defined capabilities, never a general channel. Apply this to every module-facing surface: sandbox bindings, manifest fields, and function return contracts. See `docs/contracts/engine-integrity.md`.

# Backlog

The project backlog is tracked in Notion in the **Backlog** database (ID: `272a5cd7-e93c-80ee-8420-e30b81942b08`), located under the Twitch workspace.

**How to query it:**
1. Use `mcp__notion__API-post-search` with `query: "Backlog"` and `filter: {"property": "object", "value": "data_source"}` to find the database.
2. Use `mcp__notion__API-post-search` with `filter: {"property": "object", "value": "page"}` and filter results client-side by `parent.database_id == "272a5cd7-e93c-80ee-8420-e30b81942b08"`.
3. Each page has properties: **Name** (title), **Status** (Not started / In progress / Done), **Project**, **Epic**, **Language**.

**Important notes:**
- UI and Website project tasks are **not** in this repository -- they live in a separate codebase. Filter them out when looking for work to do here.
- Projects that map to this repo: API, Barkloader, Db, Module, Shared, Wooflow, Connectors, Treats, Twitch, Tauri.
- When picking up a task, update its Status to "In progress" in Notion.
- When completing a task, update its Status to "Done" in Notion.