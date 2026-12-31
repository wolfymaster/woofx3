# Categories

A person building an automation picks a trigger, an action or a lookup by answering
short questions rather than scrolling one long list. `shared/common/contracts/categories.json`
is the one file that decides how those questions are laid out.

It keeps three things apart:

- A **category** is what an entry *is*: `follow.received`, `chat.send`. A module's
  manifest names one per trigger or action. Category ids are permanent.
- A **group** is what entries are *about*: "Follows and visits", "Chat". The same
  groups divide everything, so a tip from one module and a cheer from another are
  under one heading. A kind of thing a person can make, such as a counter, is a group
  of its own.
- A **shelf** is an answer to the first question: "A viewer does something", "An app".

Groups and shelves can be renamed, moved or replaced at any time. No manifest,
database row or saved automation holds either, so changing the layout needs no
migration, reinstall or resync.

## The file

| Key | Meaning |
| --- | --- |
| `limits.firstQuestion` | The most shelves of one kind. |
| `limits.question` | The most answers of any later question. Up to that many entries are shown together under their groups; with more, the group is asked for first. |
| `groups[]` | `id`, `label` and `icon`, in reading order. |
| `fallback` | The group of an entry nothing else places. |
| `shelves[]` | `id`, `kind`, `label`, `phrase` (the shelf inside a sentence), `icon`, and either `groups` or `by`. |
| `shelves[].by` | `"module"` lists the installed modules, each divided into the groups. `"resourceKind"` lists the kinds of thing a person can make; a new kind appears there by itself. Each category kind has exactly one of both. |
| `categories[]` | `id`, `kinds` (what an entry of the category can be), `description` and `group`. |

A kind is `trigger`, `action` or `lookup`. A lookup is an action that reads something
for the steps after it, and its manifest marks it with `lookup`.

## Naming a category

- A trigger category for an event in `event-rules.json` or the bundled module's manifest
  is the exact type of that event. One covering several events is the namespace they
  share: `stream` covers `stream.started` and `stream.ended`. The generator refuses
  another name in one of those namespaces. The event contract is never changed to fit a
  category.
- What several modules' own events have in common gets a plain word: `tip`, `order`.
- An action category uses a platform gateway action id where one applies (`chat.send`).
  The generator refuses another name in one of the gateway's namespaces.
- Things that would always move together share a category. Things that might one day be
  shown apart get their own.
- An entry that works on a kind of thing a person makes names it with `resourceKind`,
  not with a category.

A category, a group and a shelf may share a word: `stream` is all three. They are
separate lists.

## Where an entry is shown

`place` in `@woofx3/contracts/placement` is the only code that decides this. It takes a
catalog's entries and the installed resource kinds, and returns the shelves to draw
and the places of each entry.

What an entry is about comes from the first of these that says:

1. its `category`;
2. the kind of thing it works on: its `resourceKind`, else that of its first
   `resource_ref` setting;
3. for a trigger, its event: the category that is the event's type, or the longest
   namespace of it that is a category;
4. the `fallback` group.

So a module installed before categories existed is grouped as far as its events and settings
allow. An action with neither needs a category.

| Entry | Listed in |
| --- | --- |
| Built in | The shelf that holds its group. |
| From an installed module | Under its module, in its group. Also on the shelf that holds its group when the module sets `alsoOutsideApp`. |
| `"internal": true` | Nowhere. |

The module decides *whether* an entry is also listed outside it. This file decides
*where*. Nothing names a module or an entry.

The engine stores these fields on the trigger or action row as the manifest wrote them,
with a kind of thing named in full (`module:kind`), and sends them to clients in the listings and in the
registration events. A field the module left out is absent there. No client is sent a
shelf or a group, so moving a category needs no install, sync or migration. An update replaces the
fields and an uninstall removes them with the row.

An entry is **built in** when its module ships with the engine. The engine records that
on the module (`createdByType` is `SYSTEM`) for each module it bundles, so no list of
ids is kept anywhere.

`ShelfId` is a branded type, so a literal such as `"viewer.subs"` does not compile
where one is expected. Screens pass shelf ids along and never compare them with
a word. A test refuses any other import of the generated file, which holds each
category's group.

## Changing it

- **Add an entry**: name a category in the manifest. When none fits and the entry is not
  specific to its module, add one here.
- **Move something**: change `group` on its category, or the shelf a group is on.
- **Swap the layout**: replace `groups`, `shelves`, and `group` on every category. The
  tests place every category in a second, unrelated layout, so the code already works with
  any layout the generator accepts.

A test holds the whole tree of built-in entries, so a change to it is a change someone
sees.

Then run `scripts/gen-contracts.sh` and commit its output. Barkloader's copy holds the
categories alone: an install checks what an entry says it is, not where it is shown.

Module authors: see [Offering an entry](./module-manifest/offering-entries.md) for how to pick a category.
