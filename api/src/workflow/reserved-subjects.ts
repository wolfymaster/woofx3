import { canonicalName, mayPublish } from "@woofx3/contracts/eventrules";

const NOT_A_SUBJECT_PROBLEM = "contains a wildcard, whitespace or a control character, which a subject cannot";

/**
 * Why a workflow's `publish_event` step cannot publish `eventType`, or null
 * when it can, so the api refuses such a workflow when it is saved. The
 * engine refuses it too, on registration and at run time, with the same
 * event rules; this check exists to give the author the error at save time.
 */
export function publishedEventTypeProblem(eventType: string): string | null {
  const verdict = mayPublish("workflow", eventType);
  if (verdict.ok) {
    return null;
  }
  if (verdict.code === "malformed") {
    return NOT_A_SUBJECT_PROBLEM;
  }
  const namespace = JSON.stringify(verdict.namespace);
  if (verdict.code === "platformEvent") {
    return `is reserved for the engine (${namespace}); to test a workflow against a platform event, fire it with simulateTwitchEvent`;
  }
  return `is reserved for the engine (${namespace})`;
}

const EMPTY_TOKEN_PROBLEM = "has an empty token (a leading, trailing or doubled dot), which a subject cannot";

export type TestEventKind = "trigger" | "simulate";

/**
 * Why the api will not publish `eventType` on behalf of a caller testing a
 * workflow, or null when it will. "trigger" is the generic path and refuses
 * every engine-reserved subject; "simulate" is the platform path and accepts
 * only platform events, since it stamps the platform on what it publishes.
 */
export function testEventProblem(kind: TestEventKind, eventType: string): string | null {
  if (eventType === "") {
    return "is empty";
  }
  const verdict = mayPublish("workflow", eventType);
  if (!verdict.ok && verdict.code === "malformed") {
    return NOT_A_SUBJECT_PROBLEM;
  }
  if (/^\.|\.$|\.\./.test(eventType)) {
    return EMPTY_TOKEN_PROBLEM;
  }
  if (kind === "trigger") {
    return publishedEventTypeProblem(eventType);
  }
  if (!verdict.ok && verdict.code === "platformEvent") {
    return null;
  }
  return "is not a platform event, so it cannot be simulated; use triggerEvent for custom events";
}

/**
 * The events a module's handlers may publish out of the eventbus triggers it
 * declares. A trigger on an engine-declared event (channel.cheer) is a
 * subscription, so the event rules' publish check drops it; the module's own
 * `module.<moduleId>.` events stay. The rules name no module publisher, and
 * "workflow" is the one non-engine publisher they know. The set holds canonical
 * names, so a handler may announce either spelling of an event it declares.
 */
export function producibleEventTypes(declared: Iterable<string>, moduleId: string): Set<string> {
  const ownNamespace = `module.${moduleId}.`;
  return new Set(
    [...declared].filter((type) => type.startsWith(ownNamespace) || mayPublish("workflow", type).ok).map(canonicalName)
  );
}
