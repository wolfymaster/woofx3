import type {
  ModuleItemType,
  ModuleItemVersion,
  ModuleRemovalAnswers,
  ModuleRemovalPlan,
  WaitingModule,
} from "@woofx3/api";
import type * as pb from "@woofx3/db/module_removal.pb";

const TYPE_FROM_WIRE: Partial<Record<pb.ModuleItemType, ModuleItemType>> = {
  MODULE_ITEM_TYPE_WORKFLOW: "workflow",
  MODULE_ITEM_TYPE_COMMAND: "command",
};

export const ITEM_TYPE_TO_WIRE: Record<ModuleItemType, pb.ModuleItemType> = {
  workflow: "MODULE_ITEM_TYPE_WORKFLOW",
  command: "MODULE_ITEM_TYPE_COMMAND",
};

const ACTIONS: readonly unknown[] = ["keep", "keep_without_steps", "remove"];

function itemType(wire: pb.ModuleItemType): ModuleItemType {
  const type = TYPE_FROM_WIRE[wire];
  if (type === undefined) {
    throw new Error(`Unknown kind of module item: ${wire}`);
  }
  return type;
}

/** Barkloader's `RemovalPlan`, which has the field names of `module_removal.proto`. */
export interface RemovalPlanBody {
  items: {
    type: pb.ModuleItemType;
    id: string;
    name: string;
    from_module: boolean;
    uses_trigger: boolean;
    module_steps: number;
    total_steps: number;
    module_widgets: number;
    can_keep_without_steps: boolean;
  }[];
  untouched: number;
  overlays: { id: string; name: string }[];
  instances: { kind: string; name: string }[];
  has_saved_values: boolean;
  used_by_modules: string[];
}

export function toRemovalPlan(body: RemovalPlanBody): ModuleRemovalPlan {
  return {
    items: body.items.map((item) => ({
      type: itemType(item.type),
      id: item.id,
      name: item.name,
      fromModule: item.from_module,
      usesTrigger: item.uses_trigger,
      moduleSteps: item.module_steps,
      totalSteps: item.total_steps,
      moduleWidgets: item.module_widgets,
      canKeepWithoutSteps: item.can_keep_without_steps,
    })),
    untouched: body.untouched,
    overlays: body.overlays,
    instances: body.instances,
    hasSavedValues: body.has_saved_values,
    usedByModules: body.used_by_modules,
  };
}

/** The body barkloader reads the answers from. Throws on an answer it would not understand. */
export function toRemovalBody(answers: ModuleRemovalAnswers): string {
  for (const { type, id, action } of answers.decisions) {
    if (!Object.hasOwn(ITEM_TYPE_TO_WIRE, type) || typeof id !== "string" || id === "" || !ACTIONS.includes(action)) {
      throw new Error(`Not a removal decision: ${JSON.stringify({ type, id, action })}`);
    }
  }
  return JSON.stringify({
    decisions: answers.decisions.map(({ type, id, action }) => ({ type, id, action })),
    delete_saved_data: answers.deleteSavedData === true,
  });
}

export function toItemVersion(version: pb.ModuleVersion): ModuleItemVersion {
  return {
    type: itemType(version.type),
    id: version.id,
    name: version.name,
    manifestId: version.manifestId,
    canSwap: version.canSwap,
  };
}

/** `waiting_for` of an outbox event: what the item waits for, or nothing from a db-proxy without it. */
export function readWaitingFor(value: unknown): WaitingModule[] {
  if (!Array.isArray(value)) {
    return [];
  }
  return value.map((module: { module_id?: unknown; name?: unknown } | null) => ({
    moduleId: typeof module?.module_id === "string" ? module.module_id : "",
    name: typeof module?.name === "string" ? module.name : "",
  }));
}
