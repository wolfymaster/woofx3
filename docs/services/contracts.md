# Contracts

A contract is any shape two components agree on: an HTTP route, an event, an
RPC method, a manifest, a message, an environment variable. Every contract in
the platform follows the same rules, so a change to one is seen by everything
that depends on it and cannot be missed or left to rot.

The rules apply to every contract that crosses a service or a language
boundary, inside the engine as well as at its edges. A message used inside one
service only has to be a valid CloudEvents envelope.

## The rules

1. **One source, never copied.** Each contract has one source of truth, in the
   repository of the component that owns it: route definitions that emit an
   OpenAPI 3.1 document, or that document written directly. A second
   hand-written copy of a shape, an enum, a limit or a signature scheme is a
   defect, whatever the comment above it says.
2. **Everything else is generated from it.** Types, parsers, validators,
   clients and the specification itself come from the source, and are written
   into the consuming package's own tree, not copied there by hand. Generated
   files carry a header naming the command that wrote them and are never
   edited. No shape is written by hand in any language: types, unions, enum
   lists and validators are generated, and the only hand-written code is the
   mapping between a domain object and its generated type, which stops
   compiling when the contract changes.
3. **CI regenerates and compares.** One command regenerates every output of a
   repository, and the same command with `--check` (or a test that does the
   same) fails when any output differs from what is committed. A change to a
   source cannot merge until its outputs follow.
4. **Input is checked at run time against the generated schema.** A producer
   validates what it receives, and a request's schema is closed
   (`additionalProperties: false`), so an unknown field is refused. A consumer
   validates what it is answered with, so a response that does not fit is a
   failure naming the route, not a wrong figure. A reply's schema is open,
   because the producer deploys first and adds fields before its consumers
   know them; it never tolerates a missing or mistyped one. Both sides use the
   same schema that types the call, never a second hand-written one.
5. **A copy of another repository's source is pinned and compared.** A
   consumer that must hold a copy of a contract owned elsewhere records the
   commit and SHA-256 it was taken from, and CI compares the copy with the
   owner's default branch. A difference fails the consumer's build, so a change
   to the contract reaches every consumer instead of waiting to be noticed.
6. **Every contract is documented where its owner's documentation lives.** The
   page says where the source is, what is generated from it, how CI checks it
   and where the run-time check is. It describes how the contract works today.

## The mechanisms

| Kind of contract | Source | Generated | CI check | Run-time check |
| --- | --- | --- | --- | --- |
| HTTP routes (request and response) | route definitions in the owner (Zod with `@hono/zod-openapi`), rendered as an OpenAPI 3.1 document checked in as `openapi/<name>.json` | the document, and TypeScript types for each consumer (`openapi-typescript`), written beside the consumer | a test regenerates the document and the types and fails on a difference | the owner validates requests from the route definitions; a consumer validates answers with Ajv against the document it was typed from |
| Messages on a bus, and webhooks | an OpenAPI 3.1 document; each message is a schema in `components`, referenced from a stand-in operation that carries the subject as an extension and the languages that consume it (`x-consumers`) | TypeScript types (`openapi-typescript` with `--enum`), Go types, unions and validators (`ogen`), Rust types (`cargo-typify`), only for the languages that consume the message, each in one package or file | one command regenerates every language and `--check` fails on a difference | TypeScript: Ajv, precompiled for Convex; Go: the validators `ogen` generates; Rust: the `jsonschema` crate |

Three rules about HTTP documents keep the generated types honest:

- A nullable use of a named schema is written as a union with null, never with
  `.nullable()`, which renders as an `allOf` no null satisfies. A test fails on
  the pattern in route schemas, and a consumer's run-time check fails on a
  document that has it.
- A nullable enum lists `null` among its values, or the document refuses the
  very answer it allows. Types cannot show this; the run-time check of a real
  answer against the document does, so a producer's contract test validates
  each real answer against its own published document, as a consumer would.
- A field with a default is optional in the request that omits it, so the
  types are generated with `defaultNonNullable: false`.

Every contract is written in one subset of the document language so one validator
per language enforces all of it: no `if`/`then`/`else`, no `uniqueItems` on arrays of
objects and no `propertyNames`. A rule such as "a refusal carries no results" is a union of
variants discriminated by a constant, not a conditional. A producer omits an optional
field it has no value for instead of sending `null` or an empty value, and the schema does
not treat either as absent. Each limit is written once in the schema, and a caller that
needs the number reads it from the document.

A route must be registered in its repository's document builder as well as in
the application, or its consumers cannot name it. `bun run openapi` in
`woofx3-maintenance` regenerates every document and every consumer's types.

## Event rules

Every rule about an event is answered from `shared/common/contracts/event-rules.json`:
what kind of event it is, whether it counts toward a metric, a session total or a
stream tally, whether it may alert, is always logged or offered for the log, is
pushed to a subscriber by default, wakes a sleeping engine, how long it is kept,
whether it is still fresh, and who may publish or declare it. `scripts/gen-contracts.sh`
generates typed code from it for each language, and a small hand-written runtime
beside the generated code does the lookups.

| Language | Package | Generated | Runtime |
| --- | --- | --- | --- |
| Go | `github.com/wolfymaster/woofx3/common/eventrules` (`shared/common/golang/eventrules`, its own module, reached through a `replace` directive) | `rules_gen.go` | `runtime.go` |
| TypeScript | `@woofx3/contracts/eventrules` (`shared/common/contracts/eventrules`) | `rules.gen.ts`, which imports nothing | `index.ts` |
| Rust | `woofx3-eventrules` (`shared/common/rust/eventrules`, a crate of its own so `lib_module` and `lib_sandbox` can both use it) | `src/rules_gen.rs`, pulled in with `include!` | `src/lib.rs` |

The three expose the same functions, in each language's naming: `Catalog.static()`
and `Catalog.with(entries)`, `classify(catalog, envelope)`, `kindFromTrigger(catalog,
trigger)`, the policies (`metric`, `sessionTotal`, `streamTally`,
`alwaysLogged`, `browserDefault`, `wakesEngine`, `proxySubscription`), `retention(facts)`, `isFresh(facts, now, maxAge?)`,
`mayPublish(publisher, type)`, `mayDeclare(moduleId, trigger, provenance)`,
`isPattern(subject)`, `proxySubscriptions()` and `staticTypes(policy)`, the static types a policy holds for (the session total types are `staticTypes(sessionTotal)`). An unknown event type is never an
error: `classify` returns facts with no entry and every policy answers false. A
malformed envelope is an error, and so is a second entry for a type the catalog
already holds. `classify`'s `simulated` fact is the envelope's stamp, read
through `fromLegacy`.

A module's own events name their viewer through the `"identity": "viewer"`
annotation on their trigger's `emits` rather than a kind entry. `emitsViewerFields(emits)`
lists the annotated fields and `emitsActor(emits)` reads where the actor is:
unmarked when no field is annotated; one actor only through exactly one viewer
field of type `string`; marked but naming no single actor with several viewer
fields or an array of viewers. `actorAt(paths, data)` reads the actor out of
an event's data, as `classify` does for a kind entry's `actor`. Emits that is
not a data shape is an error.

### The rules file

- `rulesVersion`, a positive integer raised on every change to the file.
- `axes`: the closed value sets of a kind entry: `domain`, `kind`, `audience`,
  `unit`, `origin` and `lifecycle`.
- `namespaces`: blocks of event names, matched in order. A prefix ending in `.`
  holds every name it starts, any other prefix exactly that name. Each names the
  `kind` and `origin` of the events in it, the `publishers` that may publish there
  (`engine`, `workflow`), and which modules may declare events there
  (`declaredBy`: `anyModule`, `systemModule` or `noModule`). `ownNamespace` lets a
  module declare events under `<prefix><module id>.`. `mayPublish` matches a
  prefix without a trailing dot exactly; `mayDeclare` matches every prefix as a
  prefix, so a manifest cannot declare a near-twin of a reserved name.
- `kinds`: one entry per event type, with its axes, the payload paths of its
  viewer (`actor`, with `anonymousWhen`) and amount, the platform whose stream
  tallies count it (`tallyPlatform`), the payload path of a boolean that keeps
  an event of the type out of the metrics when true (`metricUnless`: a
  subscribe a gift paid for, `isGift`), and its retention class. Its origin is the
  origin of its namespace. Platform ids are read from `platform-gateway.json`.
- `policies`: named predicates over facts, never over event types or platforms.
  The language is closed: `all`, `any`, `not`, `eq`, `in`, a policy name and a
  boolean fact (`simulated`, `tallied`, and `exempt`, true when the payload
  holds true at the entry's `metricUnless` path). The generator compiles each to a typed
  function and refuses an unknown field, an axis value no axis has, a cycle, and
  an unknown operator, so no rule can sniff a prefix.
- `simulatedSources`, `retentionDefaults` (ISO 8601 durations or `forever`) and
  `freshness` (a default maximum age and the predicate it applies to).
- `renames`: the only place a pre-grammar event name may appear, as the left
  side of a row. Every catalog key and every right side follows the naming
  grammar (`<root>.<noun>.<participle>` for a fact or lifecycle event,
  `<root>.<noun>.<imperative>` for a command; two to four lowercase snake_case
  segments, no platform id; the last segment may carry one qualifier, as in
  `gift_upgraded`), with the participles and imperatives listed in `grammar`.
  The generator refuses a non-conforming name, a duplicate old name, two old
  names with one new name, and a new name that is another row's old name.
  `families` rename names with a slug segment (`chat.command.{slug}` to
  `command.{slug}.invoked`), and `outbox` describes the database outbox subjects
  (`db.<entity>.<op>.system` to `db.<entity_snake>.<op>`). `retiredPrefixes` name
  the legacy prefixes whose every name is renamed, so a pattern under one expands
  to canonical names alone. `busNames` says which spelling the bus carries in the
  release the code is generated for: `legacy` until the flip, then `canonical`.

The TypeScript and Go runtimes generate `canonicalName`, `legacyName`,
`canonicalPattern` and `busName` (`CanonicalName` and so on in Go, where
`BusName` takes the `BusNames` era as an argument) from `renames`. The catalog is keyed by the
spelling the bus carries, so a lookup by either spelling finds one entry, and
`mayPublish` and `mayDeclare` judge a legacy spelling by its canonical one too.
The Rust runtime reads the same data in later work; until then it classifies
the legacy spellings the bus carries.

### Envelope extension names

The envelope extensions `origin`, `simulated`, `occurredAt`, `platformEventId`
and `dataschema` have one spelling on every message contract, and `occurredAt`
and `platformEventId` are camelCase, which deviates from the CloudEvents rule
that extension names are lowercase. The outbox contract keeps the lowercase
names its own attributes already use. See
[CloudEvents](./cloudevents.md#envelope-extensions).

### Lists still kept by hand

Two rules about the event catalog have no policy in the rules file, because no
predicate over the axes reproduces today's behaviour, and each stays in
`api/src/event-catalog.ts`:

- `NOT_DEFAULT_ALERT_ROOTS` and `isDefaultTaxonomy`: whether a module's event is
  on by default is read from the taxonomy its trigger declares, and module events
  have no kind entry to derive it from.
- `isExcludedSubject`, kept in step with `EventLogSettings.offered`: which events
  the streamer is offered for the log. `user.message` has the same axes as
  `channel.announcement`, so only a new field or axis value could single it out.

### Conformance vectors

`shared/common/contracts/testdata/event-rules` holds plain JSON cases (`classify.json`,
`policies.json`, `declare.json`, `legacy.json`, `renames.json`) and a README on how to run them. Each runtime runs
all of them in one table test, so a case one language fails fails CI.

### Changing the rules

1. Edit `event-rules.json` and raise `rulesVersion` by one.
2. Run `scripts/gen-contracts.sh` and commit the generated files in their own commit.
3. Add or update the vectors the change affects, and the `rulesVersion` they name.
4. `scripts/gen-contracts.sh --check` and the three vector tests run in CI.

Rules data is a versioned contract: engines apply the rules they were built with,
and a consumer generated from a newer `rulesVersion` than an engine is supported.

### Copies in other repositories

A repository that cannot import the engine's module, such as the marketplace API,
keeps its own generated copy instead of importing by tag:

```bash
cd shared/common/contracts/gen
go run . event-rules-go ../event-rules.json ../../golang/eventrules/runtime.go <package> <output-dir>
```

The copy is the in-repo package with only its package clause changed. Commit it
with a copy of the vectors directory taken at the same `rulesVersion`, and run the
vectors there. To move to a new version, rerun the command from the engine commit
that has it, copy the vectors again, and run them; the vectors are what catch a
copy that drifted.

### Example

```go
facts, err := eventrules.Classify(eventrules.StaticCatalog(), eventrules.Envelope{Type: "channel.cheer", Source: "twitch", Platform: "twitch"})
if err == nil && eventrules.Metric(facts) { /* count it */ }
```

```ts
const result = classify(Catalog.static(), envelope);
if (result.ok && metric(result.value)) { /* count it */ }
```

```rust
let facts = classify(&Catalog::static_catalog(), &envelope)?;
if metric(&facts) { /* count it */ }
```

Runnable versions are `ExampleClassify` in the Go package, the crate's doc test and
the example in `api/tests/event-rules-contract.test.ts`.

## Where the contracts are

| Contract | Owner | Source | Documented in |
| --- | --- | --- | --- |
| Platform gateway | `woofx3` | `shared/common/contracts/platform-gateway.json`, a JSON contract with its own generator that predates these rules | [Platform gateway contract](/services/platform-gateway) |
| Companion gateway | `woofx3` | `shared/common/contracts/companion-gateway.json`, the same generator | [Companion gateway](/services/companion-gateway) |
| Event rules (kinds, policies, namespaces) | `woofx3` | `shared/common/contracts/event-rules.json`, the same generator | [Event rules](#event-rules) |
| Scene manager messages (`engine.scene.command`) | `woofx3` | `shared/contracts/scene/openapi.yaml` | [Message contracts](/services/cloudevents#message-contracts) |
| Barkloader messages (`barkloader.module.field_options`) | `woofx3` | `shared/contracts/barkloader/openapi.yaml` | [Message contracts](/services/cloudevents#message-contracts) |
| Streaming platform events (`user.message`, `channel.*`, `channelpoints.redeem`, `stream.online`, `stream.offline`) and chat command invocations (`chat.command.<slug>`) | `woofx3` | `shared/contracts/stream/openapi.yaml` | [Streaming platform events](/services/cloudevents#streaming-platform-events) |
| Heartbeat messages (`com.woofx3.heartbeat`) | `woofx3` | `shared/contracts/heartbeat/openapi.yaml` | [Message contracts](/services/cloudevents#message-contracts) |
| Session messages (`session.started`, `session.ended`) | `woofx3` | `shared/contracts/session/openapi.yaml` | [Message contracts](/services/cloudevents#message-contracts) |
| Stream status messages (`stream.status.observed`, `stream.status.requested`) | `woofx3` | `shared/contracts/streamstatus/openapi.yaml` | [Message contracts](/services/cloudevents#message-contracts) |
| Module storage events (`module.storage.changed`) | `woofx3` | `shared/contracts/module/openapi.yaml` | [Message contracts](/services/cloudevents#message-contracts) |
| Outbox events (`database.record.changed`, `userpage.form.submitted`, `viewer.segment.entered`, `viewer.segment.left`) | `woofx3` | `shared/contracts/outbox/openapi.yaml` | [Message contracts](/services/cloudevents#message-contracts) |
| Workflow messages (`workflow.execute`, `workflow.run.*`, `workflow.health.*` and the rest) | `woofx3` | `shared/contracts/workflow/openapi.yaml` | [Message contracts](/services/cloudevents#message-contracts) |
| Maintenance API | `woofx3-maintenance` | route definitions, `openapi/maintenance.json` | the repository's `CLAUDE.md` |
| Operators' billing API | `woofx3-maintenance` | route definitions, `openapi/billing.json` | the repository's `CLAUDE.md` |
| Ops API | `woofx3-ui` | `convex/lib/ops/contract.ts`, `openapi/ops.json` | the UI's `docs/patterns/ops-api.md` |
| Marketplace API | `woofx3-marketplace-api` | `openapi/marketplace.yaml`, embedded and checked against every request | the repository's `CLAUDE.md` |

A repository that consumes another's contract vendors its document (`openapi/ops.json`,
`openapi/marketplace.yaml`) with a manifest naming the commit and SHA-256 it came from, generates its types from
the copy, and checks every answer against it at run time with the one shared checker.
