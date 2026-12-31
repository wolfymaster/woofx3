import type { WorkflowCatalog } from "@woofx3/api";
import { type ActionDefinition, type TriggerDefinition, WEBHOOK_TRANSPORT } from "@woofx3/api/webhooks";
import type * as module_action from "@woofx3/db/module_action.pb";
import type * as module_trigger from "@woofx3/db/module_trigger.pb";
import { catalogOffer } from "../catalog-offer";
import { routeModule } from "./context";
import { availableFunctions } from "./helpers";
import { moduleProjectionKey } from "./projection-key";

/**
 * A stored trigger as clients see it. `handler` names a module function,
 * which stays inside the engine. An empty `sentence` is the column default,
 * not a declared template.
 */
function triggerDefinition({ handler: _handler, sentence, offer, ...rest }: module_trigger.Trigger): TriggerDefinition {
  const definition = { ...rest, ...(sentence ? { sentence } : {}), ...catalogOffer(offer) };
  const projectionKey = moduleProjectionKey(definition, "trigger");
  return projectionKey ? { ...definition, projectionKey } : definition;
}

/** A stored action as clients see it; as for triggers, an empty `sentence` is the column default. */
function actionDefinition({ sentence, offer, ...rest }: module_action.Action): ActionDefinition {
  const definition = { ...rest, ...(sentence ? { sentence } : {}), ...catalogOffer(offer) };
  const projectionKey = moduleProjectionKey(definition, "action");
  return projectionKey ? { ...definition, projectionKey } : definition;
}

export const triggersRoutes = routeModule({
  async getTriggers(createdByType?: string, createdByRef?: string): Promise<TriggerDefinition[]> {
    return (await this.db.listTriggers(createdByType, createdByRef)).map(triggerDefinition);
  },

  async getActions(createdByType?: string, createdByRef?: string): Promise<ActionDefinition[]> {
    return (await this.db.listActions(createdByType, createdByRef)).map(actionDefinition);
  },

  /**
   * The workflow builder's catalog in one read. A webhook trigger is fired by
   * its module's handler, so nothing binds to it and it is left out.
   */
  async getWorkflowCatalog(): Promise<WorkflowCatalog> {
    const [triggers, actions, modules] = await Promise.all([
      this.db.listTriggers(),
      this.db.listActions(),
      this.db.listModules(),
    ]);
    return {
      triggers: triggers.map(triggerDefinition).filter((trigger) => trigger.transport !== WEBHOOK_TRANSPORT),
      actions: actions.map(actionDefinition),
      functions: availableFunctions(modules),
    };
  },
});
