# Categories and topics

A person building an automation picks a trigger, an action or a lookup by answering
short questions rather than scrolling one long list. `shared/common/contracts/categories.json`
is the one file that decides how those questions are laid out.

It keeps two things apart:

- A **topic** is what an entry *is*: `follow.received`, `chat.send`. A module's
  manifest names one per trigger or action. Topic ids are permanent.
- A **category** is where things are *shown*: "A viewer does something", then
  "Follows and visits". Categories can be renamed, moved or replaced at any time.

Each topic carries the category it is shown in now. No manifest, database row or
saved automation holds a category id, so changing the layout needs no migration,
reinstall or resync.

## The file

| Key | Meaning |
| --- | --- |
| `limits.firstQuestion` | The most top categories of one kind. |
| `limits.question` | The most categories inside another, and the most entries of one kind a module lists before they are divided into groups. |
| `categories[]` | `id`, `parent`, `label` (the category as an answer), `title` (its heading, when `label` does not read as one), `question`, `phrase` (the category inside a sentence) and `icon`. A top category also sets `kind`. |
| `categories[].by` | `"module"` on the one top category of each kind that lists the installed modules. Its children are the groups a module with many entries is divided into. |
| `topics[]` | `id`, `kind`, `description`, and optionally `category` (the shared category it is shown in) and `group` (its group inside a module). |

`kind` is `trigger`, `action` or `lookup`. A lookup is an action that reads something
for the steps after it, so an action's `topic` may be one.

## Naming a topic

- A trigger topic is the exact type of its event, from `event-rules.json` or the
  bundled module's manifest. A topic covering several events is the namespace they
  share: `stream` covers `stream.started` and `stream.ended`. The generator refuses
  any other name. The event contract is never changed to fit a topic.
- An action topic uses a platform gateway action id where one applies (`chat.send`).
  The generator refuses another name in one of the gateway's namespaces.
- Things that would always move together share a topic. Things that might one day be
  shown apart get their own.
- An entry that only makes sense inside its own module needs no topic.

A topic and a category may share a word: `stream` is both. They are separate lists.

## Where an entry is shown

`place` in `@woofx3/contracts/placement` is the only code that decides this. It takes a
catalog's entries and returns the categories each is listed in.

| Entry | Listed in |
| --- | --- |
| Built in | Its topic's category. |
| From an installed module | Under its module. Also in its topic's category when the module sets `inCategory`. |
| A trigger with no topic, or an unknown one | As the topic of its event: the event's type, or the longest namespace of it that is a topic. |
| Still no topic, or one no category shows | Under its module. |
| `"topic": false` | Nowhere. |

Entries are listed in the order of `topics[]`, and those without a topic after them. A
module with more entries of one kind than `limits.question` has them divided into the
`group` of each topic. An action has no event to go by, so it is only grouped when it
names a topic.

The module decides *whether* an entry is also in a shared category. This file decides
*which* one. Nothing names a module or an entry.

The engine stores `topic`, `inCategory`, `icon` and `label` on the trigger or action
row as the manifest wrote them, and sends them to clients in the listings and in the
registration events. A field the module left out is absent there. No client is sent a
category, so moving a topic needs no install, sync or migration. An update replaces the
fields and an uninstall removes them with the row.

An entry is **built in** when its module ships with the engine. The engine records that
on the module (`createdByType` is `SYSTEM`) for each module it bundles, so no list of
ids is kept anywhere.

`CategoryId` is a branded type, so a literal such as `"viewer.subs"` does not compile
where one is expected. Screens pass category ids along and never compare them with
a word. A test refuses any other import of the generated file, which holds each
topic's category.

## Changing it

- **Add an entry**: name a topic in the manifest. When none fits and the entry is not
  specific to its module, add one here.
- **Move something**: change `category` on its topic.
- **Swap the layout**: replace `categories`, and `category` and `group` on every topic.
  The tests place every topic in a second, unrelated layout, so the code already
  works with any layout the generator accepts.

Then run `scripts/gen-contracts.sh` and commit its output. Barkloader's copy holds the
topics alone: an install checks what an entry says it is, not where it is shown.
