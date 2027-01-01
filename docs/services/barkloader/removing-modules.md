# Removing modules

Removing a module takes away what it added and leaves what the streamer made of it. `GET /functions/{name}/removal-plan` says what a removal would do. `DELETE /functions/{name}` carries it out with the streamer's answers. Both read one plan, made by `ModuleRemovalService` in db-proxy (`db/proto/v1/module_removal.proto`).

## Whose an item is

A workflow or chat command the module added keeps a copy of the module's own version (`module_content`). A row that differs from it was edited. A row without a copy counts as edited, so nothing is deleted on a guess.

| Item | On removal |
| --- | --- |
| Added by the module, never edited | Deleted, counted in `untouched` |
| Added by the module and edited, or made by the streamer and using the module | Listed in `items`; each needs a decision |
| An overlay with one of the module's widgets or themes | Always stays, listed in `overlays`. One only in the overlay's unpublished draft counts too |
| Instances such as counters, settings and saved values | Stay, unless `delete_saved_data` is set |

An item uses the module when its trigger, a step or a widget in an alert layout is the module's. An alert plays without a widget that is gone, so widgets alone never switch an item off.

## Decisions

| Decision | What happens |
| --- | --- |
| `keep` | The item becomes the streamer's, unchanged. If its trigger or a step is the module's, it waits |
| `keep_without_steps` | The module's steps are taken out and the item stays on. Offered only when no other step reads what they produce and at least one step is left |
| `remove` | The item is deleted |

An item that waits reports `enabled: false` and names the module in `waiting_for`. Whether the streamer had it on is kept underneath, so it goes back on by itself when the module is installed again. Editing the module out of it ends the wait and leaves it off.

A removal is refused, with nothing changed, when:

- the module ships with the engine
- another installed module `requires` it, or has an item that uses it
- an item has no decision, including one that appeared since the plan was read
- the request has no body and something outside the module uses it

A client that cannot ask sends no body. Edited items are then kept.

## Order

1. Files that kept items use are copied from `modules/{id}/` to the streamer's own files.
2. `RemoveModule` writes everything else in one transaction.
3. The module's files and archive are deleted. A file that an overlay or a saved setting still shows is left.

A failure before or during step 2 leaves the module as it was. A failure in step 3 is logged and only leaves files behind.

## Installing it again

A module with instances leaves its row, in state `removed`, to hold them. No list or lookup returns it. The next install of the same module id takes the row over, and the instances with it.

A kept item stands in for the module's version: the install does not add a second one. `ListModuleVersions` lists these, and `UseModuleVersion` swaps one for the module's. An item that has since been joined with another cannot be swapped, because that would drop the other's steps.

An update follows the same rule. It leaves an edited item as it is, and an edited workflow that the new version no longer has becomes the streamer's.
