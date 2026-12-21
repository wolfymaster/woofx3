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
5. **A copy of another repository's source is regenerated, not edited.** A
   consumer that must hold a copy of a contract owned elsewhere keeps it as a
   vendored copy of the owner's document, refreshed from the owner's source by
   hand and never edited, and generates its types from the copy. Nothing
   compares the copy with the owner's repository: drift that makes an answer
   stop fitting is caught at run time by the consumer's check of answers
   (rule 4), which fails naming the route.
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
`alwaysLogged`, `browserDefault`, `logWithheld`, `wakesEngine`, `proxySubscription`), `retention(facts)`, `isFresh(facts, now, maxAge?)`,
`mayPublish(publisher, type)`, `mayPublishAsModule(moduleId, provenance, type)`,
`mayDeclare(moduleId, trigger, provenance, claimed?)`, `mayKeep(moduleId, trigger, provenance)`, `mayClaim(namespace)`,
`isPattern(subject)`, `isDefaultAlertTaxonomy(entry)`, `proxySubscriptions()` and `staticTypes(policy)`, the static types a policy holds for (the session total types are `staticTypes(sessionTotal)`),
`sources(type, platform)`, the platform's own subscription types that can produce
an event type, and its inverse `eventsFrom(platform, native)`, the event types one
of them can produce, in catalog order. Both answer an empty list for a type,
platform or subscription type the catalog does not name. `proxyNatives(platform)`
lists the platform's subscription types a platform proxy relays: those every event
of which is in `proxySubscriptions()`, in catalog order. An unknown event type is never an
error: `classify` returns facts with no entry and every policy answers false. A
malformed envelope is an error, and so is a second entry for a type the catalog
already holds. `classify`'s `simulated` fact is the envelope's own `simulated`
extension.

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
  (`engine`, `workflow`, `module`), and which modules may declare events there
  (`declaredBy`: `anyModule`, `systemModule` or `noModule`). `ownNamespace` lets a
  module declare events under `<prefix><module id>.`, and publish there too
  (`mayPublishAsModule`); a system module may publish any well-formed name.
  `mayPublish` matches a
  prefix without a trailing dot exactly; `mayKeep` and `mayDeclare` match every
  prefix as a prefix, so a manifest cannot declare a near-twin of a reserved
  name. `mayKeep` is that check alone, for a module already installed.
  `mayDeclare` is for a manifest being installed or updated and is deny by
  default: past `mayKeep`, a name must lie in a namespace of the file (a listen
  on an engine event, or the module's own `ownNamespace`) or under `<claimed>.`,
  the namespace the manifest claims; anything else is refused as `unclaimed`
  with the name's first segment. `mayClaim` refuses a claim that is not one
  lowercase snake_case word (`claimMalformed`) or that starts an engine
  namespace, event type or the alert root (`claimReserved`). A system
  module needs no claim. Uniqueness of a claim among installed modules is the
  database's, not the library's.
- `kinds`: one entry per event type, with its axes, the payload paths of its
  viewer (`actor`, with `anonymousWhen`) and amount, the platform whose stream
  tallies count it (`tallyPlatform`), the payload path of a boolean that keeps
  an event of the type out of the metrics when true (`metricUnless`: a
  subscribe a gift paid for, `isGift`), whether it fires at chat rate
  (`highVolume`), its retention class, and `sources`: per platform id, the
  platform's own subscription types that can produce it, such as
  `{ "twitch": ["channel.subscribe", "channel.chat.notification"] }`. The
  subscription type strings are the platform's names and are not interpreted.
  An entry with no `sources` is produced by the engine itself on every
  transport (`ad_break.scheduled`, `ad_break.ended`, engine events). The
  generator refuses `sources` on an event whose origin is not `platform`, an
  unknown platform id, a platform with an empty list and a subscription type
  listed twice. Scopes, versions and conditions of a subscription are the
  platform adapter's, not the catalog's. [Adding a platform integration](../services/connectors/adding-a-platform.md)
  describes how the connectors host derives its subscriptions from `sources`. Its origin is the
  origin of its namespace. Platform ids are read from `platform-gateway.json`.
- `policies`: named predicates over facts, never over event types or platforms.
  The language is closed: `all`, `any`, `not`, `eq`, `in`, a policy name and a
  boolean fact (`simulated`, `tallied`, `highVolume`, and `exempt`, true when the
  payload holds true at the entry's `metricUnless` path). The generator compiles each to a typed
  function and refuses an unknown field, an axis value no axis has, a cycle, and
  an unknown operator, so no rule can sniff a prefix.
- `alertTaxonomy`: the `root` of the taxonomy entries that make a module's
  event an alert, and the `notDefault` entries, with everything under them,
  that are offered but not on by default.
- `retentionDefaults` (ISO 8601 durations or `forever`) and
  `freshness` (a default maximum age and the predicate it applies to).
- `grammar`: the participles and imperatives a name's last segment may use.
  Every catalog key follows the naming grammar (`<root>.<noun>.<participle>`
  for a fact or lifecycle event, `<root>.<noun>.<imperative>` for a command; two
  to four lowercase snake_case segments, no platform id; the last segment may
  carry one qualifier, as in `gift_upgraded`), and the generator refuses a
  non-conforming name.

### Envelope extension names

The envelope extensions `origin`, `simulated`, `occurredat`, `platformeventid`
and `dataschema` have one spelling on every message contract, and it is
lowercase, as CloudEvents requires of extension names. See
[CloudEvents](./cloudevents/index.md#envelope-extensions).

### Log and alert defaults

Two questions about the event catalog are answered by the rules, from what the
old hand-kept lists did:

- Which events the streamer is offered for the event log. `logWithheld` is true
  for an event that fires at chat rate (`chat.message.posted`, the only
  `highVolume` entry, which has its own channel) or that happened in another
  channel (the `otherChannel` audience: every `shared.*` event). Every other
  subject is offered, including every event a module declares, since an event
  with no kind entry is never withheld. A wildcard pattern is not an event and is
  left out with `isPattern`.
- Whether a module's event is on by default as an alert. A module declares the
  taxonomy of its triggers in its manifest, so this is a predicate over one
  taxonomy entry, `isDefaultAlertTaxonomy`: an entry under the `alertTaxonomy`
  root, except the `notDefault` entries (`alert.chat`: chat alerts fire per
  message; `alert.shared`: they are about another channel) and what lies under
  them. Which entries make an event an alert at all is the dashboard's Alerts
  menu, which this repository does not hold.

### Conformance vectors

`shared/common/contracts/testdata/event-rules` holds plain JSON cases (`classify.json`,
`policies.json`, `declare.json`) and a README on how to run them. Each runtime runs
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
facts, err := eventrules.Classify(eventrules.StaticCatalog(), eventrules.Envelope{Type: "bits.cheered", Source: "twitch", Platform: "twitch"})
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
| Platform gateway | `woofx3` | `shared/common/contracts/platform-gateway.json`, a JSON contract with its own generator that predates these rules | [Platform gateway contract](/contracts/platform-gateway) |
| Companion gateway | `woofx3` | `shared/common/contracts/companion-gateway.json`, the same generator | [Companion gateway](/services/connectors/companion/gateway) |
| Event rules (kinds, policies, namespaces) | `woofx3` | `shared/common/contracts/event-rules.json`, the same generator | [Event rules](#event-rules) |
| Scene manager messages (`engine.scene.apply`) | `woofx3` | `shared/contracts/scene/openapi.yaml` | [Message contracts](/contracts/cloudevents/message-contracts#message-contracts) |
| Barkloader messages (`barkloader.field_options.get`) | `woofx3` | `shared/contracts/barkloader/openapi.yaml` | [Message contracts](/contracts/cloudevents/message-contracts#message-contracts) |
| Streaming platform events (`chat.message.posted`, `follow.*`, `reward.redeemed`, `stream.started`, `stream.ended`) and chat command invocations (`command.<slug>.invoked`) | `woofx3` | `shared/contracts/stream/openapi.yaml` | [Streaming platform events](/contracts/cloudevents/platform-events#streaming-platform-events) |
| Heartbeat messages (`com.woofx3.heartbeat`) | `woofx3` | `shared/contracts/heartbeat/openapi.yaml` | [Message contracts](/contracts/cloudevents/message-contracts#message-contracts) |
| Session messages (`session.started`, `session.ended`) | `woofx3` | `shared/contracts/session/openapi.yaml` | [Message contracts](/contracts/cloudevents/message-contracts#message-contracts) |
| Stream status messages (`stream.status.observed`, `connectors.stream_status.refresh`) | `woofx3` | `shared/contracts/streamstatus/openapi.yaml` | [Message contracts](/contracts/cloudevents/message-contracts#message-contracts) |
| Module storage events (`module.storage.changed`) | `woofx3` | `shared/contracts/module/openapi.yaml` | [Message contracts](/contracts/cloudevents/message-contracts#message-contracts) |
| Outbox events (`database.record.changed`, `userpage.form.submitted`, `viewer.segment.entered`, `viewer.segment.left`) | `woofx3` | `shared/contracts/outbox/openapi.yaml` | [Message contracts](/contracts/cloudevents/message-contracts#message-contracts) |
| Workflow messages (`workflow.run.start`, `workflow.run.*`, `workflow.health.*` and the rest) | `woofx3` | `shared/contracts/workflow/openapi.yaml` | [Message contracts](/contracts/cloudevents/message-contracts#message-contracts) |
| Maintenance API | `woofx3-maintenance` | route definitions, `openapi/maintenance.json` | the repository's `CLAUDE.md` |
| Operators' billing API | `woofx3-maintenance` | route definitions, `openapi/billing.json` | the repository's `CLAUDE.md` |
| Ops API | `woofx3-ui` | `convex/lib/ops/contract.ts`, `openapi/ops.json` | the UI's `docs/developers/patterns/ops-api.md` |
| Marketplace API | `woofx3-marketplace-api` | `openapi/marketplace.yaml`, embedded and checked against every request | the repository's `CLAUDE.md` |

A repository that consumes another's contract vendors its document (`openapi/ops.json`,
`openapi/marketplace.yaml`) as a copy of the owner's spec, generates its types from
the copy, and checks every answer against it at run time with the one shared checker.
