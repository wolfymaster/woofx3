# Event rules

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

## The rules file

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
- A kind entry whose `kind` is `rollup` restates facts the platform also
  published, once per occurrence and in one shape for every platform:
  `subscription.received` stands for a new sub, a shared renewal or a whole
  gift. It is for triggers. No total or tally counts it and the event log does
  not offer it, because the facts beside it are already counted and logged. See
  [Rollup events](./cloudevents/platform-events.md#rollup-events).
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

## Envelope extension names

The envelope extensions `origin`, `simulated`, `occurredat`, `platformeventid`
and `dataschema` have one spelling on every message contract, and it is
lowercase, as CloudEvents requires of extension names. See
[CloudEvents](./cloudevents/index.md#envelope-extensions).

## Log and alert defaults

Two questions about the event catalog are answered by the rules, from what the
old hand-kept lists did:

- Which events the streamer is offered for the event log. `logWithheld` is true
  for an event that fires at chat rate (`chat.message.posted`, the only
  `highVolume` entry, which has its own channel), that restates events already
  offered (a `rollup`) or that happened in another channel (the `otherChannel`
  audience: every `shared.*` event). Every other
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

## Conformance vectors

`shared/common/contracts/testdata/event-rules` holds plain JSON cases (`classify.json`,
`policies.json`, `declare.json`) and a README on how to run them. Each runtime runs
all of them in one table test, so a case one language fails fails CI.

## Changing the rules

1. Edit `event-rules.json` and raise `rulesVersion` by one.
2. Run `scripts/gen-contracts.sh` and commit the generated files in their own commit.
3. Add or update the vectors the change affects, and the `rulesVersion` they name.
4. `scripts/gen-contracts.sh --check` and the three vector tests run in CI.

Rules data is a versioned contract: engines apply the rules they were built with,
and a consumer generated from a newer `rulesVersion` than an engine is supported.

## Copies in other repositories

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

## Example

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

