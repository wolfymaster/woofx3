# CloudEvents

CloudEvents is the inter-service messaging format used throughout WoofX3. All events exchanged over the NATS message bus conform to the [CloudEvents specification v1.0](https://github.com/cloudevents/spec). The shared client library provides typed event factories for each integration, ensuring consistent event shapes across services.

## Overview

- **Format**: CloudEvents 1.0 over NATS
- **Transport encoding**: JSON serialized to `Uint8Array`
- **Subject routing**: The NATS subject is the CloudEvents `type` field (e.g. `chat.message.posted`)
- **Source identification**: Each service sets a `source` string when constructing its `EventFactory`
- **Command pattern**: Some integrations (TwitchApi) use a lightweight command envelope instead of CloudEvents for imperative operations

## Event names

Every event, command and request/reply subject on the bus has one name, built from 2 to 4 dot-separated segments. Each segment matches `^[a-z][a-z0-9_]*$`, and the name never carries a platform: `platform` is an envelope attribute (see below), so `follow.received` is the same event from every platform.

- **Facts and lifecycle events** end in a participle that says what happened: `<root>.<noun>.<participle>`, or `<root>.<participle>` where the root is the noun (`follow.received`, `subscription.gift_upgraded`, `chat.message.posted`, `stream.started`).
- **Commands and requests** end in an imperative that says what is asked: `<root>.<noun>.<imperative>` (`workflow.run.start`, `engine.scene.apply`, `platform.capabilities.get`).
- **Parameter segments** carry data and are exempt from the segment pattern, because a user chose them: the slug in `command.<slug>.invoked` (`!1up` is a valid command), the module id in `webhook.<moduleId>.<triggerId>` and `module.storage.<moduleId>.changed`. They are declared as families with a placeholder and validated by the slug function instead.
- **Other channels.** Events that happened in another channel during shared chat take the `shared.` prefix and the name of the event on this channel (`shared.subscription.started`), so a trigger on `subscription.started` never fires for another streamer's subscriber.
- **Outbox events.** A change the db service records publishes `db.<entity_snake>.<operation>`: the dots of a multi-word entity become underscores (`db.module_trigger.registered`, `db.workflow.created`), and the subject equals the CloudEvents `type`.
- **Module namespaces.** A module may publish and declare events under `module.<its id>.` only. The roots the engine owns (the namespaces in `shared/common/contracts/event-rules.json`) are reserved: a module's manifest may not declare an event under them, and a module's functions may not publish them. See [Engine integrity](../engine-integrity.md#reserved-subjects).
- **Not events.** Bus plumbing (`db.ack.<id>`, `_HEALTH.<app>.ping`, `_INBOX.*`) is outside the grammar.

Payload fields, `${trigger.data.*}` paths, conditions and `emits` do not depend on the event name. The grammar and its allowed participles and imperatives are in the rules file; [Event rules](../event-rules.md) describes the library that reads it. [Event names in stored data](../../operations/canonical-event-names.md) covers how a database written under earlier names is brought up to date.

## Base Event Structure

Every CloudEvent shares the same envelope:

```typescript
// shared/common/typescript/cloudevents/BaseEvent.ts
interface BaseEvent<T> {
  specversion: string;  // always "1.0.0"
  type: string;         // NATS subject / event type
  source: string;       // originating service identifier
  id: string;           // unique event ID
  time: Date;           // event timestamp
  platform?: string;    // extension attribute: where the event came from
  workflowChain?: string; // extension attribute: the workflow runs that led to it
  traceparent?: string; // extension attribute: W3C trace context of the publishing span
  tracestate?: string;  // extension attribute: W3C tracestate, paired with traceparent
  data: T;              // event-specific payload
}
```

`platform` is provenance rather than payload: `type` says what happened,
`platform` says where, so a subscriber can take `follow.received` from every
platform and narrow only when it cares. It is absent on events with no
originating platform — module lifecycle, db outbox, scheduler — and, today, also
absent from every family except Twitch, because only that factory stamps it
(`Twitch/index.ts:112-118`). See [Stream sessions](../../services/db/stream-sessions.md) for why
the next extension attribute is stamped centrally instead.

`workflowChain` names the workflow runs that led to the event, oldest first, as
comma-joined workflow ids. The workflow engine refuses a run whose chain is too
long, which stops a workflow that keeps triggering itself. Absent on an event
nothing in a workflow caused; a `chat.message.posted` carries it when the line is one
a workflow said through the platform gateway.

`traceparent` and `tracestate` are the CloudEvents
[Distributed Tracing extension](https://github.com/cloudevents/spec/blob/main/cloudevents/extensions/distributed-tracing.md),
carried as top-level lowercase attributes in W3C Trace Context format. `Event()`
stamps them from the active span, so a subscriber's handler span continues the
publisher's trace; an explicit `traceparent` in the options wins. They are
absent when the publisher has no active span. Trace context is engine-owned:
module code never reads or sets these attributes.

### Envelope extensions

Five attributes say who produced an event and when it happened. Their names are
lowercase, as CloudEvents requires of extensions, so the Go CloudEvents SDK sets
and keeps them like any other and every publisher spells them the same way;
`dataschema` is the standard attribute. The older `sessionId`, `triggerId` and
`workflowChain` attributes keep their camelCase spelling: engines already
publish them and readers outside the engine repository depend on it, so
renaming them needs a window in which both are read.

| Attribute | Value | Stamped by |
|---|---|---|
| `origin` | `platform`, `module`, `engine`, `dashboard`, `workflow` or `schedule` | Every publisher. `Event()` and the Rust `BaseEvent::new` default to `engine`; the Twitch builder sets `platform`, a module function's events `module`, a dashboard simulation `dashboard`. |
| `simulated` | `true` | The api routes that simulate an event (`simulateTwitchEvent`), a [simulated run](../../services/workflow/execution.md#simulated-runs), a command in a simulated chat line, and every event a workflow causes while handling a simulated one. A command run from the dashboard is real and never marked. Absent on every real event, including the api's own such as `session.started`. |
| `occurredat` | RFC 3339 time | When the event happened at its source; `time` is publish time. Defaults to `time`. A webhook a module handles gets the api's receive time, and an event the engine receives directly from Twitch gets the time the engine received it. |
| `platformeventid` | string | The source's own id for the event when the publisher has one, and an id the engine assigns otherwise. Only the source's id is a deduplication key for a redelivery; an engine-assigned id is fresh for every event, so it identifies the event for correlation only. An event the engine receives directly from Twitch carries an engine-assigned id. Only a host-side publisher sets it. |
| `dataschema` | URI ending `@<n>` | Every publisher: `urn:woofx3:event:<type>@1`. `schemaVersion` reads the number back; a missing one is version 1. |

Module code never stamps `occurredat` or `platformeventid`: the engine stamps
them after the module returns, and an event a webhook handler returns with an
envelope field of its own is refused whole.

Whether an event is a simulation is the envelope's `simulated` extension, read
through `classify` (its `simulated` fact), never inferred from the source. The
event log and the viewer facts projector skip a simulated event.

Events the db outbox publisher writes (`db.*`) carry `origin`, `occurredat` and
`dataschema` and never `simulated` or `platformeventid`.

The typed client that builds these events is documented in [CloudEvents client library](../../libraries/cloudevents.md).

## Pages

Each page covers one family of subjects and the shape of its payloads.

- [Message contracts](./message-contracts.md): declaring, generating and validating cross-language messages
- [Streaming platform events](./platform-events.md): what the connectors host publishes for platform activity
- [Command and action execution](./command-execution.md): running a command's workflow, and actions without one
- [Twitch API commands](./twitch-api-commands.md): the imperative command envelope
- [Engine control](./engine-control.md): OBS and scene requests
- [Engine-internal subjects](./engine-subjects.md): widget, outbox, user-page, workflow and module subjects
