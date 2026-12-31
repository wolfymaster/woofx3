# Categories and topics

A person building an automation picks a trigger, an action or a lookup by answering
short questions rather than scrolling one long list. `shared/common/contracts/categories.json`
is the one file that decides how those questions are laid out.

It keeps three things apart:

- A **topic** is what an entry *is*: `follow.received`, `chat.send`. A module's
  manifest names one per trigger or action. Topic ids are permanent.
- A **group** is what entries are *about*: "Follows and visits", "Chat". The same
  groups divide everything, so a tip from one module and a cheer from another are
  under one heading. A kind of thing a person can make, such as a counter, is a group
  of its own.
- A **category** is an answer to the first question: "A viewer does something", "An app".

Groups and categories can be renamed, moved or replaced at any time. No manifest,
database row or saved automation holds either, so changing the layout needs no
migration, reinstall or resync.

## The file

| Key | Meaning |
| --- | --- |
| `limits.firstQuestion` | The most categories of one kind. |
| `limits.question` | The most answers of any later question. Up to that many entries are shown together under their groups; with more, the group is asked for first. |
| `groups[]` | `id`, `label` and `icon`, in reading order. |
| `fallback` | The group of an entry nothing else places. |
| `categories[]` | `id`, `kind`, `label`, `phrase` (the category inside a sentence), `icon`, and either `groups` or `by`. |
| `categories[].by` | `"module"` lists the installed modules, each divided into the groups. `"resourceKind"` lists the kinds of thing a person can make; a new kind appears there by itself. Each topic kind has exactly one of both. |
| `topics[]` | `id`, `kind`, `description` and `group`. One without a `group` goes with the kind of thing its entry works on. |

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
- An entry that works on a kind of thing, through a `resource_ref` setting, needs no
  topic: the setting already says it.

A topic, a group and a category may share a word: `stream` is all three. They are
separate lists.

## Where an entry is shown

`place` in `@woofx3/contracts/placement` is the only code that decides this. It takes a
catalog's entries and the installed resource kinds, and returns the categories to draw
and the places of each entry.

What an entry is about comes from the first of these that says:

1. its `topic`;
2. the resource kind of its first `resource_ref` setting;
3. for a trigger, its event: the topic that is the event's type, or the longest
   namespace of it that is a topic;
4. the `fallback` group.

So a module installed before topics existed is grouped as far as its events and settings
allow. An action with neither needs a topic.

| Entry | Listed in |
| --- | --- |
| Built in | The category that holds its group. |
| From an installed module | Under its module, in its group. Also in the category that holds its group when the module sets `inCategory`. |
| `"topic": false` | Nowhere. |

The module decides *whether* an entry is also listed outside it. This file decides
*where*. Nothing names a module or an entry.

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
topic's group.

## Changing it

- **Add an entry**: name a topic in the manifest. When none fits and the entry is not
  specific to its module, add one here.
- **Move something**: change `group` on its topic, or the category a group is in.
- **Swap the layout**: replace `groups`, `categories`, and `group` on every topic. The
  tests place every topic in a second, unrelated layout, so the code already works with
  any layout the generator accepts.

A test holds the whole tree of built-in entries, so a change to it is a change someone
sees.

Then run `scripts/gen-contracts.sh` and commit its output. Barkloader's copy holds the
topics alone: an install checks what an entry says it is, not where it is shown.

Module authors: see [Offering an entry](./module-manifest/offering-entries.md) for how to pick a topic.
