# CloudEvents message contracts

How a message that crosses a language boundary is declared once, generated for every consumer, validated at run time and covered by fixtures.

## Message contracts

A message that crosses a language boundary (a Go producer and a TypeScript consumer, a TypeScript
producer and a Rust consumer) is described once, in an OpenAPI 3.1 document, and every language's
types and validator are generated from it. Nothing else holds the shape: not a hand-written type, not
an enum list, not a second validator. This is the message half of the [contracts rules](../index.md).

| Contract | Messages | Producer | Consumer |
| --- | --- | --- | --- |
| `shared/contracts/scene/openapi.yaml` | `engine.scene.apply` request and reply | workflow engine (Go) | scene manager (TypeScript) |
| `shared/contracts/barkloader/openapi.yaml` | `barkloader.field_options.get` request | api (TypeScript) | barkloader (Rust) |
| `shared/contracts/heartbeat/openapi.yaml` | `com.woofx3.heartbeat`, published on `service.heartbeat.reported` | every service (Go, TypeScript, Rust) | the runtime health monitors (Go, TypeScript) and the api's readiness probe |
| `shared/contracts/session/openapi.yaml` | `session.started`, `session.ended` | api (TypeScript) | every publishing process (TypeScript, Rust), the api's session summary emitter |
| `shared/contracts/streamstatus/openapi.yaml` | `stream.status.observed`, `connectors.stream_status.refresh` | connectors host, api (TypeScript) | api, connectors host |
| `shared/contracts/stream/openapi.yaml` | the [streaming platform events](./platform-events.md#streaming-platform-events) | connectors (TypeScript) | workflow engine (Go), api (TypeScript) |
| `shared/contracts/module/openapi.yaml` | `module.storage.changed` | barkloader (Rust), api (TypeScript) | api, scene manager (TypeScript) |
| `shared/contracts/outbox/openapi.yaml` | `database.record.changed`, `userpage.form.submitted`, `viewer.segment.entered`, `viewer.segment.left` | db service (Go) | api (TypeScript), workflow engine (Go) |
| `shared/contracts/workflow/openapi.yaml` | `workflow.run.start`, `workflow.run.cancel` (request and reply), `workflow.run.replay`, `workflow.command.execute`, `workflow.run.started`, `.completed`, `.failed` and `.cancelled`, `workflow.health.reported`, `.changed` and `.get` | api and connectors (TypeScript) for the requests, workflow engine (Go) for the replies and events | workflow engine, api |

All the documents take their CloudEvents attributes (`specversion`, `id`, `source`, `time`) and the
opaque id type from `shared/contracts/common/cloudevents.yaml`, a document with no operations of its
own.

Every contract message carries `specversion` `1.0.0`, one value defined once in that document. It is
not a CloudEvents specification value (the specification's is `1.0`): it is what the TypeScript and
Rust event factories wrote first, and a factory serves every event family. A reader refuses `1.0`.
The Go SDK cannot set a version it does not know, so a Go producer writes the generated constant
itself, and the db service's outbox encoder replaces the SDK's `specversion` on the encoded envelope.

### Writing a message

- Each message is a schema in `components.schemas`, and an operation under `paths` references it.
  The operation exists so the generators reach the schema; its path is the message's `type` (the
  NATS subject, except for the heartbeat, which is published on `service.heartbeat.reported`), and its request body
  and `200` response are the message's request and reply. A message nobody replies to, an event, has
  only a `202` response with no body.
- A request is the whole CloudEvent: `additionalProperties: false`, every attribute listed, `type`
  an `enum` with one value, the subject. A reply is the raw reply body and is open, so a producer
  can add a field before its consumers know it.
- `data` is bounded: `maxLength` on every string, `minimum` and `maximum` on every number, `enum`
  for every closed set, and a name for every id type.
- Only one subset of the language is used, so one validator per language enforces all of it: no
  `if`/`then`/`else`, no `uniqueItems` on arrays of objects, no `propertyNames`, no
  `nullable`. Optional fields are omitted by their producer, never sent as `null` or empty, and the
  schema refuses both.
- A union is written with `oneOf` over variants, each with a single-value string `enum` property
  (the scene reply's `status`), and a `discriminator` with an explicit `mapping`. The tools read
  the `mapping`: ogen and typify emit a tagged union, and openapi-typescript the constant enums. Ajv
  does not take a `mapping`, so the validator generator drops the `discriminator` and validates the
  plain `oneOf`, which the disjoint enums make equivalent. A boolean cannot discriminate in ogen,
  which is why the reply carries a string `status` rather than `ok`.

The subject is a generated constant in every language: the `type` enum becomes
`SceneCommandRequestTypeEngineSceneCommand` in Go (package `messages`), the
`SceneCommandRequestType.engine_scene_command` enum in TypeScript, and
`SceneCommandRequestType::EngineSceneCommand` in Rust (`to_string()` is the subject). A
producer sets `type` from it and a consumer subscribes on it. `scripts/gen-schemas.sh` refuses a
document whose operation path is not the `type` its request fixes.

### Heartbeat, session and stream status

These are published events with no reply, so each document holds the producer's whole CloudEvent,
closed, and every reader checks what it receives against the same schema.

- **`com.woofx3.heartbeat`** carries a fresh `id`, `source`, `subject`
  `service.heartbeat.reported`, `time` and `data: { application, ready }`. A reader takes `application` as the
  service's runtime name. A message on `service.heartbeat.reported` that does not fit, such as a bare ping, is not a
  heartbeat and is ignored. The runtime monitors' liveness ping is not published there: it goes to
  `_HEALTH.<application>.ping`.
- **`session.started`** and **`session.ended`** carry no `sessionId` attribute, since they are what
  establishes the session. **`stream.status.observed`** carries the `platform` attribute and, when
  its publisher knows a session, the `sessionId` attribute; `data` is `{ live, startedAt? }` and
  `startedAt` is present only for a live stream whose platform says when it began.
  **`connectors.stream_status.refresh`** has no `data`.

### Generating

```bash
bun install                  # once; installs the pinned TypeScript generators
scripts/gen-schemas.sh       # regenerate every contract
scripts/gen-schemas.sh --check   # generate into a temporary directory and diff; exit 1 on drift
```

`scripts/gen-schemas.sh` bundles every document under `shared/contracts` into one, then writes one
output per language from the operations that language consumes. Each operation names its consumers
with `x-consumers: [go, ts, rust]`; a language gets code for those operations and the schemas they
reach, and a language no operation names gets none. A schema name is one definition across all the
documents: two documents that define the same name differently fail the run, so a shared shape
belongs in `shared/contracts/common/cloudevents.yaml`.

| Language | Generator | Output |
| --- | --- | --- |
| Go | `ogen` 1.25 | `shared/common/golang/messages/*_gen.go`, one package: types, enum constants and `Validate()` methods |
| TypeScript | `openapi-typescript` 7.13 with `--enum`, Ajv 8 | `messages.gen.ts` (types and enums) and `messages.validate.gen.ts` (precompiled validators, one type guard per schema), in `shared/common/typescript/cloudevents/` |
| Rust | `cargo-typify` 0.10.1 | `shared/common/rust/cloudevents/src/messages_gen.rs`: serde types and the document as `DOCUMENT` |

The tools and their pins are in `scripts/contracts/` (`go.mod`, `package.json`, the `typify`
version in the script). Generated files carry a header naming the command and are never edited.
`scripts/check.sh schemas` runs the check, and the `schemas` job of `go-checks.yml` runs it in CI,
so a document changed without its outputs, or an output edited by hand, cannot merge.

### Adding a message

1. Add the schemas and the operation to a document under `shared/contracts/<name>/openapi.yaml`
   (or create one with its `fixtures/` directory), and list the languages that read or write the
   message in the operation's `x-consumers`.
2. Run `scripts/gen-schemas.sh` and commit the outputs. It also checks every fixture against the
   document.
3. Add fixtures, and for Go and Rust a test line for each schema they consume (below).
4. Use the generated types in the producer and the consumer. What stays hand-written is the mapping
   between a domain object and its generated type.

A language that starts consuming a message the contracts did not generate for it fails to compile
until the language is added to the operation's `x-consumers`.

### Fixtures

`shared/contracts/<name>/fixtures/*.json` hold, for one schema each, named cases
`{ name, valid, value }`: valid values, and invalid ones (an unknown field on a request, a missing or
mistyped field, a `null`, an empty value, a value over a bound, a reply with an extra field, which is
valid). A valid case with fields the generated type does not know carries `unknownFields: true`.
`scripts/contracts/fixtures.ts` checks every case against the contract document when the code is
generated. The same files then run through the generated types and the run-time validator of each
language that consumes the message: Go in `shared/common/golang/messages/fixtures_test.go`,
TypeScript in `shared/common/typescript/cloudevents/contracts.test.ts` (which picks up every fixture
whose validator exists), Rust in `shared/common/rust/cloudevents/tests/contracts.rs`. A valid case
must round-trip through the generated type unchanged.

### Events

An event has no reply, so its operation answers `202` and the document says who publishes it and
who reads it. Its schema is closed like a request, and lists every attribute the publisher puts on
the wire, extension attributes included.

The `outbox` document describes events the db service writes to its outbox inside the transaction
that changed the data. They are published on the subject equal to their `type`, because workflows
trigger on the type, and not on the `db.<entity_snake>.<operation>` subjects of the other outbox
rows. `EventPublisher.PublishEventIn` takes the generated data type and calls its `Validate()`
before it writes the row, so data that breaks the contract fails the transaction that produced it
and never reaches the outbox; the worker does no validation of its own, which keeps the publish
path cheap. The worker builds the envelope from the row in one function (`encodeCloudEvent`), and
a test validates what it builds against the generated envelope. Where the contract allows a
`null` (a deleted row's `publicValues`, the platform fields of an anonymous viewer), the value is
required and nullable, never optional.

`module.storage.changed` is published per module on `module.storage.<moduleId>.changed`, once for
every storage write, so it is validated once per consumer at the edge, not by the publishers:
barkloader builds its data from the generated type, and the api's session-end clear builds it from
the generated TypeScript type. Its `value` is any JSON value, `null` included, and is always
present.

### Workflow messages

The `workflow` document covers what the engine receives and announces, except `workflow.action.execute`
(whose actions are workflow task definitions, a contract of their own) and the `db.workflow.*`
change events. Two things set it apart from the other documents:

- The engine's own events carry no `specversion`, because its publisher writes only the attributes it
  has. Requests from the api and the connectors carry `1.0.0`. The contract describes what each side
  sends; it does not change either.
- `workflow.run.cancel` is a plain JSON request and `workflow.health.get` has no body, so only a request
  that is a CloudEvent fixes its `type` to the operation path.

The engine validates every request it reads and every run or health event it publishes
(`workflow/contracts.go`); a refused request is answered `refused`, a refused event is logged and not
published. The api validates the engine's replies and the events it forwards as webhooks, and checks
its own requests before sending them.

### Run-time validation

A consumer validates what it receives against the same document that typed it:

- **Go**: `json.Unmarshal` into the generated type, then its `Validate()`. The workflow engine
  validates its own request before publishing, and the reply it receives. The runtime's NATS monitor
  builds each heartbeat from the generated type, validates it before publishing, and ignores a message
  on `service.heartbeat.reported` that does not validate.
- **TypeScript**: the `validate<Schema>` type guard from `messages.validate.gen.ts`. The scene manager
  validates every `engine.scene.apply` request; the api validates a `barkloader.field_options.get`
  request before sending it. The api's resolver and the connectors host check each `session.*` and
  `stream.status.*` event they publish with `encodeContract` (`cloudevents/utils.ts`), which throws when
  the serialised event does not fit; every reader checks what it receives with `parseContract`, as the
  runtime monitors and the api's readiness tracker do for heartbeats. The api validates
  `database.record.changed` and `module.storage.changed` before projecting them onto webhooks, and the
  scene manager validates `module.storage.changed`; an event that breaks its contract is logged and
  dropped. The validators are precompiled, so they need no document at run time
  (and run under Convex); `ajv` is the only dependency.
- **Rust**: the `jsonschema` crate over the `DOCUMENT` the generated module embeds, then serde into the
  generated type. Barkloader validates every field-options request and every `session.started` message this way,
  and builds each heartbeat it publishes from the generated types. A serde type alone
  accepts `null` for an optional field, so the validator is the check, not the type.
