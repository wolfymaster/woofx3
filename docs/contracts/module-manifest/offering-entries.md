# Module manifest: offering an entry

How to describe a trigger or an action so that people find it and understand it. The
fields are listed under [Triggers](./triggers.md) and [Actions](./actions-and-commands.md).
Every one of them is optional.

## Pick a topic

`topic` says what the entry **is**, not where it should show. Look for one in
[`categories.json`](../categories.md) that is true of the entry:

| The entry | `topic` |
| --- | --- |
| A trigger for someone following | `follow.received` |
| An action that sends a chat message | `chat.send` |
| A trigger for a pizza oven reaching temperature | none |

To check that a general topic fits, cover the module's name. If "someone follows"
still says everything that matters, the topic fits. If the entry makes sense only
together with the name, leave `topic` out: it is found under the module.

Do not pick a topic because of the category it is shown in today. Categories move;
what an entry is does not.

## Decide whether it is also in a shared category

An installed module's entry is always listed under the module. Leave `inCategory` out
unless someone who has never heard of the module would look for the entry in the
shared category and be glad to find it there.

```json
{ "topic": "follow.received", "inCategory": true }
```

The module only opts in. Which category that is comes from the topic.

## Leave out what nobody should pick

`"topic": false` keeps an entry installed and working but never offers it. Use it for
wiring, and for an older entry kept so that saved automations go on running.

## Name it

- `name` is the whole thing: "Someone follows". Start with the word that tells it apart
  from its neighbours.
- `label` is the name where space is tight: "Follow". Leave out the module's name, which
  is shown beside it.
- `sentence` reads as the start of "When …" for a trigger and as an instruction for an
  action: "Someone gifts {amount}", "Say {message} in chat". Every setting a person is
  likely to change belongs in it. Use a field's `prefix` and `anyText` for words that
  come and go with its value.
- `label` on an `emits` or `returns` field is how that detail is offered to later steps:
  "their name", "how many subs". A field without one is offered only among further
  details. Give it an `example` so it can be previewed.

Write for someone who streams and does not program. Avoid ids, event names and the word
"payload".

## Filter on the platform

When an event can come from more than one platform, offer one trigger with a platform
setting instead of a trigger per platform:

```json
{
  "id": "platform",
  "label": "Platform",
  "type": "select",
  "source": { "kind": "platforms" },
  "eventPath": "platform",
  "scope": "envelope",
  "operator": "eq",
  "anyText": "on any platform",
  "prefix": "on"
}
```

See `scope` under [Trigger fields](./trigger-fields.md).

## What an install checks

- A topic of the wrong kind, such as a trigger's topic on an action, refuses the
  install.
- A topic this engine does not know installs with a warning, so a newer module works
  on an older engine. The entry is then found under its module.
- `inCategory` with no topic, or with one no category shows, installs with a warning.
