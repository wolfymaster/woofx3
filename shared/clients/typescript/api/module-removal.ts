/**
 * Removing a module (engine capability `modules.removal`): what the streamer
 * is asked before it, their answers, and the items that outlive it.
 */

export type ModuleItemType = "workflow" | "command";

/**
 * - `keep`: stays, whole. When it cannot run without the module it is switched
 *   off and waits (`waitingFor`); installing the module again switches it back
 *   on if it was on.
 * - `keep_without_steps`: stays on, without the module's steps. Only where
 *   `canKeepWithoutSteps` is set.
 * - `remove`: is deleted.
 */
export type ModuleRemovalAction = "keep" | "keep_without_steps" | "remove";

/** A workflow or command the streamer changed, or built on the module. */
export interface ModuleRemovalItem {
  type: ModuleItemType;
  id: string;
  /** A command's name starts with "!". */
  name: string;
  /** The module added it and the streamer changed it. False: they made it. */
  fromModule: boolean;
  /** What starts it is the module's. */
  usesTrigger: boolean;
  /** How many of its steps are the module's, of how many. */
  moduleSteps: number;
  totalSteps: number;
  /**
   * How many of the module's widgets its alerts show. An alert plays without a
   * widget that is gone, so these alone do not switch it off.
   */
  moduleWidgets: number;
  canKeepWithoutSteps: boolean;
}

export interface ModuleRemovalPlan {
  /** Each needs a decision. */
  items: ModuleRemovalItem[];
  /** How many things the module added go with it, unasked. */
  untouched: number;
  /** Overlays that stay and lose a widget or a look. */
  overlays: { id: string; name: string }[];
  /** What the streamer made with the module, such as counters. */
  instances: { kind: string; name: string }[];
  /** The module has settings or saved values of its own. */
  hasSavedValues: boolean;
  /** Ids of installed modules that need this one. Not empty: it cannot be removed. */
  usedByModules: string[];
}

export interface ModuleRemovalAnswers {
  decisions: { type: ModuleItemType; id: string; action: ModuleRemovalAction }[];
  /**
   * Also deletes `instances`, settings and saved values. Otherwise they are
   * there again when the module is.
   */
  deleteSavedData: boolean;
}

/** An item of an installed module of which the streamer's version is used. */
export interface ModuleItemVersion {
  type: ModuleItemType;
  id: string;
  name: string;
  manifestId: string;
  /** False when the item also holds something else, which the module's version would drop. */
  canSwap: boolean;
}

/** A removed module an item waits for, switched off. `name` is what it was called. */
export interface WaitingModule {
  moduleId: string;
  name: string;
}
