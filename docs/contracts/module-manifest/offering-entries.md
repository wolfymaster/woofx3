# Module manifest: offering an entry

How to describe a trigger or an action so that people find it and understand it. The
fields are listed under [Triggers](./triggers.md) and [Actions](./actions-and-commands.md).
Every one of them is optional, and at most one of `category`, `resourceKind` and
`internal` may be set.

## Say what it is

`category` says what the entry is **about**, not where it should show. Look for one in
[`categories.json`](../categories.md) that is true of the entry:

| The entry | `category` |
| --- | --- |
| A trigger for someone following | `follow.received` |
| An action that sends a chat message | `chat.send` |
| A trigger for a pizza oven reaching temperature | `other` |

To check that a category fits, cover the module's name. If "someone follows" still says
everything that matters, the category fits.

An entry that works on a kind of thing a person makes, such as a timer or a wheel, says
so with `resourceKind` instead:

```json
{ "id": "timer.start", "resourceKind": "timer" }
```

An entry with neither is grouped by the kind of thing its `resource_ref` setting picks,
or for a trigger by its event. Anything else is under "Everything else" in its module.

Do not pick a category because of the group it is shown in today. Groups move; what an
entry is does not.

## Decide whether it is also listed outside the module

An installed module's entry is always listed under the module. Leave `alsoOutsideApp` out
unless someone who has never heard of the module would look for the entry outside it
and be glad to find it there.

```json
{ "category": "follow.received", "alsoOutsideApp": true }
```

The module only opts in. Where that is comes from what the entry is about.

## Leave out what nobody should pick

`"internal": true` keeps an entry installed and working but never offers it. Use it for
wiring, and for an older entry kept so that saved automations go on running.

## Mark what only reads

`"lookup": true` marks an action that reads something for the steps after it, such as a
viewer's points. It is then offered where a person looks something up, not among the
things to do. A lookup needs `returns`, which says what later steps can use.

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

- A category of the wrong kind, such as a trigger's category on an action, refuses the
  install. So does more than one of `category`, `resourceKind` and `internal`.
- A `resourceKind` no installed module provides refuses the install.
- A category this engine does not know installs with a warning, so a newer module works
  on an older engine. The entry is then grouped as if it named none.
- `alsoOutsideApp` on an entry that is only ever found under its module installs with a
  warning.
