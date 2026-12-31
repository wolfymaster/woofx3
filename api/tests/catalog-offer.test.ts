import { describe, expect, test } from "bun:test";
import { parseModuleActionRegistered, parseModuleTriggerRegistered } from "../src/module-event-handlers";
import { triggersRoutes } from "../src/routes/triggers";

const none = { category: "", notOffered: false, inCategory: false, icon: "", label: "" };

const CASES = [
  { name: "nothing declared", stored: none, want: {} },
  { name: "never offered", stored: { ...none, notOffered: true }, want: { category: false } },
  {
    name: "everything declared",
    stored: { category: "chat.send", notOffered: false, inCategory: true, icon: "message", label: "Send" },
    want: { category: "chat.send", inCategory: true, icon: "message", label: "Send" },
  },
  { name: "a row from a db without offers", stored: undefined, want: {} },
];

/** The offer fields a definition carries, under every name one could leak out as. */
function offerOf(definition: object | undefined) {
  const keys = ["category", "inCategory", "icon", "label", "offer", "notOffered"];
  return Object.fromEntries(Object.entries(definition ?? {}).filter(([key]) => keys.includes(key)));
}

describe("a stored offer", () => {
  for (const { name, stored, want } of CASES) {
    test(`${name}: the listing and the registration event agree`, async () => {
      const db = {
        listTriggers: async () => [{ id: "t", offer: stored }],
        listActions: async () => [{ id: "a", offer: stored }],
      };
      const routes = triggersRoutes as unknown as Record<string, () => Promise<object[]>>;
      const [trigger] = await routes.getTriggers.call({ db });
      const [action] = await routes.getActions.call({ db });

      const offer = stored && {
        category: stored.category,
        not_offered: stored.notOffered,
        in_category: stored.inCategory,
        icon: stored.icon,
        label: stored.label,
      };
      const triggers = parseModuleTriggerRegistered({ data: { triggers: [{ id: "t", offer }] } }).event.triggers;
      const actions = parseModuleActionRegistered({ data: { actions: [{ id: "a", offer }] } }).event.actions;

      for (const definition of [trigger, action, triggers[0], actions[0]]) {
        expect(offerOf(definition)).toEqual(want);
      }
    });
  }
});
