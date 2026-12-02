import type { ConditionConfig, ConditionOperator, TaskDefinition, WorkflowDefinition } from "@woofx3/api";
// The modules themselves rather than the package index: the index also loads
// the RPC client and its dependencies, which a value import would pull in.
import { functionCallProblem } from "@woofx3/api/expression";
import {
  TRIGGER_TYPE_COMMAND,
  WAIT_DELAY_MAX_MS,
  WAIT_DELAY_MIN_MS,
  WAIT_TIMEOUT_MIN_MS,
} from "@woofx3/api/workflow-definition";
import { parseMaxEventAge } from "@woofx3/common/max-event-age";
import { canonicalPattern } from "@woofx3/contracts/eventrules";
import { publishedEventTypeProblem } from "./reserved-subjects";

export interface ValidationError {
  path: string;
  message: string;
}

export type ValidationResult = { ok: true; value: WorkflowDefinition } | { ok: false; errors: ValidationError[] };

const OPERATORS: ReadonlySet<ConditionOperator> = new Set([
  "eq",
  "ne",
  "gt",
  "gte",
  "lt",
  "lte",
  "contains",
  "starts_with",
  "ends_with",
  "in",
  "not_in",
  "exists",
  "not_exists",
  "regex",
  "between",
]);

const TASK_TYPES = new Set(["action", "log", "wait", "condition", "workflow"]);

// Shape check for a 5-field cron expression (robfig/cron/v3 style, no seconds).
// Accepts numbers, ranges, steps, lists, wildcards, or a single "?".
function isValidCronExpression(expr: string): boolean {
  const fields = expr.trim().split(/\s+/);
  if (fields.length !== 5) {
    return false;
  }
  const fieldRe = /^(\*|\?|(\*|\d+)(\/\d+)?|(\d+(-\d+)?)(,\d+(-\d+)?)*)$/;
  return fields.every((f) => fieldRe.test(f));
}

function validateConditions(cs: ConditionConfig[] | undefined, prefix: string, errors: ValidationError[]): void {
  if (!cs) {
    return;
  }
  cs.forEach((c, i) => {
    const base = `${prefix}[${i}]`;
    if (typeof c.field !== "string" || c.field.length === 0) {
      errors.push({ path: `${base}.field`, message: "required string" });
    }
    if (!OPERATORS.has(c.operator)) {
      errors.push({ path: `${base}.operator`, message: `unknown operator: ${String(c.operator)}` });
    }
  });
}

const GO_DURATION_UNIT_MS: Record<string, number> = {
  ns: 1e-6,
  us: 1e-3,
  "\u00b5s": 1e-3,
  "\u03bcs": 1e-3,
  ms: 1,
  s: 1000,
  m: 60_000,
  h: 3_600_000,
};
const GO_DURATION_RE = /^[-+]?(?:(?:\d+(?:\.\d*)?|\.\d+)(?:ns|us|\u00b5s|\u03bcs|ms|s|m|h))+$/;
const GO_DURATION_PART_RE = /(\d+(?:\.\d*)?|\.\d+)(ns|us|\u00b5s|\u03bcs|ms|s|m|h)/g;

// Parses a duration in the grammar of Go's time.ParseDuration, which is what
// the engine decodes a string duration with, and returns it in milliseconds.
// Null when the engine would refuse to decode it.
export function parseGoDurationMs(value: string): number | null {
  if (value === "0" || value === "+0" || value === "-0") {
    return 0;
  }
  if (!GO_DURATION_RE.test(value)) {
    return null;
  }
  let total = 0;
  for (const [, amount, unit] of value.matchAll(GO_DURATION_PART_RE)) {
    total += Number(amount) * GO_DURATION_UNIT_MS[unit];
  }
  return value.startsWith("-") ? -total : total;
}

// A retired spelling of an event name or pattern would be stored and then
// never match once the rename map is gone, so it is refused with the name to
// use. A name the rules do not know (a module's own event) is left alone.
function retiredEventProblem(event: string, path: string, errors: ValidationError[]): void {
  const canonical = canonicalPattern(event);
  if (!canonical.includes(event)) {
    errors.push({
      path,
      message: `${JSON.stringify(event)} is a retired event name; use ${canonical.map((c) => JSON.stringify(c)).join(" or ")}`,
    });
  }
}

// Empty values count as absent, as they do in the engine, so a field an editor
// cleared rather than removed is not refused.
function isEmpty(value: unknown): boolean {
  return (
    value === undefined || value === null || value === "" || value === 0 || (Array.isArray(value) && value.length === 0)
  );
}

// Returns the timeout in milliseconds, 0 when the wait names none, or null
// after recording why it is refused.
function validateTimeout(timeout: unknown, path: string, errors: ValidationError[]): number | null {
  if (timeout === undefined || timeout === null) {
    return 0;
  }
  if (typeof timeout !== "string") {
    errors.push({ path, message: 'must be a duration string such as "30s"; a number is read as nanoseconds' });
    return null;
  }
  const ms = parseGoDurationMs(timeout);
  if (ms === null) {
    errors.push({ path, message: 'must be a duration such as "30s", "2m" or "1h30m"' });
    return null;
  }
  if (ms !== 0 && ms < WAIT_TIMEOUT_MIN_MS) {
    errors.push({ path, message: `must be at least ${WAIT_TIMEOUT_MIN_MS / 1000}s` });
    return null;
  }
  return ms;
}

// Mirrors ValidateWaitConfig in workflow/internal/tasks/wait.go, so a wait the
// engine would refuse to register is refused here with a path the editor can
// point at. A missing or empty `type` reads as "event", as it does in the
// engine.
function validateWait(wait: unknown, prefix: string, errors: ValidationError[]): void {
  if (!wait || typeof wait !== "object") {
    errors.push({ path: prefix, message: "required object for wait tasks" });
    return;
  }
  const w = wait as Record<string, unknown>;
  const type = isEmpty(w.type) ? "event" : w.type;

  if (type === "delay") {
    const ms = w.durationMs;
    if (typeof ms !== "number" || !Number.isInteger(ms) || ms < WAIT_DELAY_MIN_MS || ms > WAIT_DELAY_MAX_MS) {
      errors.push({
        path: `${prefix}.durationMs`,
        message: `required integer between ${WAIT_DELAY_MIN_MS} and ${WAIT_DELAY_MAX_MS}`,
      });
    }
    for (const field of ["event", "conditions", "aggregation", "onTimeout"]) {
      if (!isEmpty(w[field])) {
        errors.push({ path: `${prefix}.${field}`, message: "not allowed on a delay wait" });
      }
    }
    const timeoutMs = validateTimeout(w.timeout, `${prefix}.timeout`, errors);
    if (timeoutMs !== null && timeoutMs !== 0) {
      errors.push({ path: `${prefix}.timeout`, message: "not allowed on a delay wait" });
    }
    return;
  }

  if (type !== "event" && type !== "aggregation") {
    errors.push({ path: `${prefix}.type`, message: 'must be "event", "aggregation" or "delay"' });
    return;
  }
  if (typeof w.event !== "string" || w.event.length === 0) {
    errors.push({ path: `${prefix}.event`, message: "required string" });
  } else {
    retiredEventProblem(w.event, `${prefix}.event`, errors);
  }
  if (type === "aggregation" && (!w.aggregation || typeof w.aggregation !== "object")) {
    errors.push({ path: `${prefix}.aggregation`, message: "required object for aggregation waits" });
  }
  if (!isEmpty(w.durationMs)) {
    errors.push({ path: `${prefix}.durationMs`, message: "only allowed on a delay wait" });
  }
  validateTimeout(w.timeout, `${prefix}.timeout`, errors);
  if (!isEmpty(w.onTimeout) && w.onTimeout !== "continue" && w.onTimeout !== "fail") {
    errors.push({ path: `${prefix}.onTimeout`, message: 'must be "continue" or "fail"' });
  }
  validateConditions(w.conditions as ConditionConfig[] | undefined, `${prefix}.conditions`, errors);
}

const ENV_REFERENCE_MARKER = "${env.";
// Must match ErrEnvReference in workflow/internal/engine/env_refusal.go.
export const ENV_REFERENCE_MESSAGE = "${env.*} is not available to workflows: use module settings or secrets";

// Returns the path of the first string in the definition that references the
// `env` source, which the engine refuses: workflows never read its
// environment. Keys are visited in sorted order, as the engine does, so both
// report the same path.
function findEnvReference(value: unknown, path: string): string | null {
  if (typeof value === "string") {
    return value.includes(ENV_REFERENCE_MARKER) ? path : null;
  }
  if (Array.isArray(value)) {
    for (let i = 0; i < value.length; i++) {
      const found = findEnvReference(value[i], `${path}[${i}]`);
      if (found !== null) {
        return found;
      }
    }
    return null;
  }
  if (value && typeof value === "object") {
    const record = value as Record<string, unknown>;
    for (const key of Object.keys(record).sort()) {
      const found = findEnvReference(record[key], path === "" ? key : `${path}.${key}`);
      if (found !== null) {
        return found;
      }
    }
  }
  return null;
}

// Returns the first bad function call in the definition, which the engine also
// refuses (refuseInvalidFunctionCalls in env_refusal.go), in the same walk order.
function findFunctionCallProblem(value: unknown, path: string): ValidationError | null {
  if (typeof value === "string") {
    const message = functionCallProblem(value);
    return message === null ? null : { path, message };
  }
  if (Array.isArray(value)) {
    for (let i = 0; i < value.length; i++) {
      const found = findFunctionCallProblem(value[i], `${path}[${i}]`);
      if (found !== null) {
        return found;
      }
    }
    return null;
  }
  if (value && typeof value === "object") {
    const record = value as Record<string, unknown>;
    for (const key of Object.keys(record).sort()) {
      const found = findFunctionCallProblem(record[key], path === "" ? key : `${path}.${key}`);
      if (found !== null) {
        return found;
      }
    }
  }
  return null;
}

function validateMaxEventAge(value: unknown, errors: ValidationError[]): void {
  if (value === undefined || value === "") {
    return;
  }
  if (typeof value !== "string") {
    errors.push({ path: "trigger.maxEventAge", message: "must be a string" });
    return;
  }
  const parsed = parseMaxEventAge(value);
  if (!parsed.ok) {
    errors.push({ path: "trigger.maxEventAge", message: parsed.error });
  }
}

export interface ValidationOptions {
  /**
   * Accept a trigger of type "command". Only the command path sets it: such a
   * workflow belongs to a chat command, which writes it with its steps, and
   * one saved as a workflow of its own would run for no command.
   */
  allowCommandTrigger?: boolean;
}

export function validateWorkflowDefinition(input: unknown, options: ValidationOptions = {}): ValidationResult {
  const errors: ValidationError[] = [];

  if (!input || typeof input !== "object") {
    return { ok: false, errors: [{ path: "", message: "definition must be an object" }] };
  }
  const def = input as Partial<WorkflowDefinition>;

  if (typeof def.id !== "string" || def.id.length === 0) {
    errors.push({ path: "id", message: "required string" });
  }
  if (typeof def.name !== "string" || def.name.length === 0) {
    errors.push({ path: "name", message: "required string" });
  }

  if (!def.trigger || typeof def.trigger !== "object") {
    errors.push({ path: "trigger", message: "required object" });
  } else if (def.trigger.type === TRIGGER_TYPE_COMMAND && !options.allowCommandTrigger) {
    errors.push({
      path: "trigger.type",
      message: "a command trigger belongs to a chat command; save the command's steps instead",
    });
  } else if (def.trigger.type === "event" || def.trigger.type === TRIGGER_TYPE_COMMAND) {
    if (typeof def.trigger.event !== "string" || def.trigger.event.length === 0) {
      errors.push({ path: "trigger.event", message: "required string" });
    } else {
      retiredEventProblem(def.trigger.event, "trigger.event", errors);
    }
    validateConditions(def.trigger.conditions, "trigger.conditions", errors);
    if (def.trigger.type === "event") {
      validateMaxEventAge(def.trigger.maxEventAge, errors);
    }
  } else if (def.trigger.type === "schedule") {
    const schedule = def.trigger.schedule;
    if (typeof schedule !== "string" || schedule.length === 0) {
      errors.push({ path: "trigger.schedule", message: "required: cron expression cannot be empty" });
    } else if (!isValidCronExpression(schedule)) {
      errors.push({
        path: "trigger.schedule",
        message: "invalid cron expression (expected 5 whitespace-separated fields)",
      });
    }
    validateConditions(def.trigger.conditions, "trigger.conditions", errors);
  } else {
    errors.push({ path: "trigger.type", message: 'must be "event", "schedule" or "command"' });
  }

  if (!Array.isArray(def.tasks) || def.tasks.length === 0) {
    errors.push({ path: "tasks", message: "required non-empty array" });
  } else {
    const ids = new Set<string>();
    for (const t of def.tasks) {
      if (typeof t.id !== "string" || t.id.length === 0) {
        continue;
      }
      if (ids.has(t.id)) {
        errors.push({ path: `tasks.${t.id}`, message: "duplicate task id" });
      }
      ids.add(t.id);
    }

    def.tasks.forEach((t: TaskDefinition, i: number) => {
      const p = `tasks[${i}]`;
      if (typeof t.id !== "string" || t.id.length === 0) {
        errors.push({ path: `${p}.id`, message: "required string" });
      }
      if (!TASK_TYPES.has(t.type)) {
        errors.push({ path: `${p}.type`, message: `unknown task type: ${String(t.type)}` });
      }
      if (t.type === "action" && (typeof t.action !== "string" || t.action.length === 0)) {
        errors.push({ path: `${p}.action`, message: "required non-empty string for action tasks" });
      }
      if (t.type === "wait") {
        validateWait(t.wait, `${p}.wait`, errors);
      }
      if (t.type === "action" && t.action === "publish_event") {
        const eventType = (t.parameters as Record<string, unknown> | undefined)?.eventType;
        // One built from an expression is checked by the engine once it resolves.
        if (typeof eventType === "string" && !eventType.includes("${")) {
          const problem = publishedEventTypeProblem(eventType);
          if (problem) {
            errors.push({ path: `${p}.parameters.eventType`, message: `${JSON.stringify(eventType)} ${problem}` });
          }
        }
      }
      validateConditions(t.conditions, `${p}.conditions`, errors);
      if (t.condition) {
        validateConditions([t.condition], `${p}.condition`, errors);
      }

      (t.dependsOn ?? []).forEach((d, j) => {
        if (!ids.has(d)) {
          errors.push({ path: `${p}.dependsOn[${j}]`, message: `unknown task id: ${d}` });
        }
      });
      (t.onTrue ?? []).forEach((r, j) => {
        if (!ids.has(r)) {
          errors.push({ path: `${p}.onTrue[${j}]`, message: `unknown task id: ${r}` });
        }
      });
      (t.onFalse ?? []).forEach((r, j) => {
        if (!ids.has(r)) {
          errors.push({ path: `${p}.onFalse[${j}]`, message: `unknown task id: ${r}` });
        }
      });
    });
  }

  const envPath = findEnvReference(input, "");
  if (envPath !== null) {
    errors.push({ path: envPath, message: ENV_REFERENCE_MESSAGE });
  }

  const functionCallError = findFunctionCallProblem(input, "");
  if (functionCallError !== null) {
    errors.push(functionCallError);
  }

  if (errors.length > 0) {
    return { ok: false, errors };
  }
  return { ok: true, value: input as WorkflowDefinition };
}

/**
 * Throws when the definition fails validation, with every error in the
 * message as `path: message`. The message is all a capnweb caller receives,
 * so it carries each reason rather than a count or the first failure.
 *
 * These rules are the ones the api can check on its own. Refusals that need
 * the engine -- a step naming an action no installed module provides, say --
 * reach the client as workflow health instead, once the engine tries to load
 * the saved workflow.
 */
export function assertValidWorkflowDefinition(input: unknown, options: ValidationOptions = {}): WorkflowDefinition {
  const result = validateWorkflowDefinition(input, options);
  if (!result.ok) {
    throw new Error(`Invalid workflow definition: ${result.errors.map((e) => `${e.path}: ${e.message}`).join("; ")}`);
  }
  return result.value;
}
