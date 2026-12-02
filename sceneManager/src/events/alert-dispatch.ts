import { parseMaxEventAge } from "@woofx3/common/max-event-age";
import type { Logger } from "@woofx3/common/runtime";
import { Catalog, classify, isFresh } from "@woofx3/contracts/eventrules";
import { alertStepTarget } from "@woofx3/scene/model";
import type { AlertDelivery } from "../../contract/alert-delivery";
import { ALERT_EVENT_TYPE, alertWidgetsNamed, hasVisibleWidget, parseAlertLayout } from "../scene/alert-layout";
import { AlertFrameUnavailableError, type AlertFraming } from "../scene/frame-catalog";
import type { MediaProxy } from "../scene/media-proxy";
import type { OverlayHost } from "../scene/scene-host";
import { StageTimings } from "../stage-timings";
import type { AlertMetrics, AlertOutcome, DispatchStage } from "./alert-metrics";
import type { DeliveryStore, PresentDelivery } from "./delivery-store";

const MS_PER_SECOND = 1000;

/** The `engine.alert.enqueue` envelope the workflow engine publishes and records. */
export interface AlertEnvelope {
  id?: unknown;
  /**
   * The alert log row the engine recorded for this play; see withAlertRowID in
   * workflow/actions.go. Published only, never part of the recorded envelope.
   */
  rowId?: unknown;
  parameters?: unknown;
  event?: {
    type?: unknown;
    source?: unknown;
    platform?: unknown;
    time?: unknown;
    /** When the event happened at its source; `time` when absent. */
    occurredAt?: unknown;
    data?: unknown;
  };
  /**
   * The triggering workflow's `maxEventAge` override: an ISO 8601 duration or
   * `never`. Absent means the rules' default window.
   */
  maxEventAge?: unknown;
}

/**
 * The alert row a lifecycle report concerns: `rowId` names it, and
 * `envelopeId` is the envelope it must carry. A report without a row id, from
 * a delivery that never learned it, moves the envelope's newest row instead,
 * which is a different play when an envelope's plays overlap.
 */
export interface AlertReportTarget {
  rowId: string;
  envelopeId: string;
}

/**
 * The slice of the db client alert bookkeeping needs. Declared structurally so
 * a caller — or a test — does not have to stand up the rest of the client. The
 * real `DbClient` satisfies it.
 */
export interface AlertLifecycleWriter {
  updateAlertLifecycle(req: { id: string; envelopeId: string; status: string; error: string }): Promise<unknown>;
}

/**
 * Deliveries as pages are sent them: an alert's external media signed as it
 * goes out (see `MediaProxy.alertDelivery`), every other delivery as recorded.
 */
export function presentAlertDeliveries(media: Pick<MediaProxy, "alertDelivery">): PresentDelivery {
  return (frame) => (frame.type === ALERT_EVENT_TYPE ? { ...frame, value: media.alertDelivery(frame.value) } : frame);
}

/** Report `status` for an alert, against its row when the target names one. */
export function updateAlertLifecycle(
  db: AlertLifecycleWriter,
  target: AlertReportTarget,
  status: string,
  error: string
): Promise<unknown> {
  return db.updateAlertLifecycle({ id: target.rowId, envelopeId: target.envelopeId, status, error });
}

/**
 * The alerts a set of deliveries concerns, one target per play: an alert fans
 * out to every widget answering to its target, and each of those deliveries
 * names the same row. Deliveries of other event types are left out.
 */
export function alertReportTargets(
  deliveries: ReadonlyArray<{ type: string; key: string; value: unknown }>
): AlertReportTarget[] {
  const byRow = new Map<string, AlertReportTarget>();
  const byEnvelope = new Map<string, AlertReportTarget>();
  for (const delivery of deliveries) {
    if (delivery.type !== ALERT_EVENT_TYPE) {
      continue;
    }
    const rowId = alertRowIdOf(delivery.value);
    if (rowId) {
      byRow.set(rowId, { rowId, envelopeId: delivery.key });
    } else {
      byEnvelope.set(delivery.key, { rowId: "", envelopeId: delivery.key });
    }
  }
  return [...byRow.values(), ...byEnvelope.values()];
}

/** The row id an alert delivery carries, or "" when it carries none. */
function alertRowIdOf(value: unknown): string {
  if (typeof value !== "object" || value === null) {
    return "";
  }
  const rowId = (value as { rowId?: unknown }).rowId;
  return typeof rowId === "string" ? rowId : "";
}

export interface AlertDispatchDeps {
  db: AlertLifecycleWriter;
  host: Pick<OverlayHost, "loadWidgetCatalog" | "loadSceneById">;
  deliveryStore: Pick<DeliveryStore, "connectedSceneIds" | "recordEvent">;
  /** Where each layout widget's frame loads from, recorded with the alert. */
  framing: AlertFraming;
  logger: Logger;
  metrics: AlertMetrics;
  /** Milliseconds on a monotonic clock, for the dispatch's stage timings; `performance.now` when absent. */
  now?: () => number;
  /** Epoch milliseconds, for judging an alert's age; `Date.now` when absent. Not the monotonic `now`. */
  wallClock?: () => number;
}

/** How a dispatch was asked for: a replay plays an alert the operator chose, however old it is. */
export interface AlertDispatchOptions {
  replay?: boolean;
}

// DispatchStage names the stages an alert's dispatch is timed by: reading its
// layout against the widget catalog, framing its widgets, finding the alert
// widgets of each running scene, and recording (then pushing) each delivery.

/**
 * Why an alert did not play: it was unusable or could not be framed (`refused`), or it was fine and no running
 * scene had an alert widget to receive it (`no_scene`).
 */
export type AlertRefusal = "refused" | "no_scene" | "stale";

/** Where an alert went: queued on `scenes` running scenes, or not played, with a reason and its cause. */
export type AlertDispatchOutcome = { ok: true; scenes: number } | { ok: false; reason: string; cause: AlertRefusal };

/**
 * Validate an alert envelope and queue it on every running scene with an
 * alert widget of the name it targets. Both a workflow's alert and an
 * operator's replay arrive here, so a replay plays exactly as the original
 * would have. A refusal is recorded against the alert's row as well as
 * returned.
 *
 * An alert that was already too old when it arrived is refused unless it is a
 * replay. The age is judged here, once: an alert that then waits in the queue
 * is never judged again. A replay is told apart by its caller, not by a field
 * of the envelope, so a publisher on the bus cannot claim it.
 */
export async function dispatchAlert(
  raw: AlertEnvelope,
  deps: AlertDispatchDeps,
  options: AlertDispatchOptions = {}
): Promise<AlertDispatchOutcome> {
  const timings = new StageTimings<DispatchStage>(deps.now ?? (() => performance.now()));
  let outcome: AlertDispatchOutcome | undefined;
  try {
    outcome = await runDispatch(raw, deps, timings, options);
    return outcome;
  } finally {
    deps.metrics.count(alertOutcomeOf(outcome));
    deps.metrics.stages(timings.stageDurations());
  }
}

/** The metric outcome of a dispatch; one that threw (no outcome) is a failure. */
function alertOutcomeOf(outcome: AlertDispatchOutcome | undefined): AlertOutcome {
  if (outcome?.ok) {
    return "queued";
  }
  switch (outcome?.cause) {
    case "no_scene":
      return "undelivered";
    case "stale":
      return "stale";
    default:
      return "failed";
  }
}

async function runDispatch(
  raw: AlertEnvelope,
  deps: AlertDispatchDeps,
  timings: StageTimings<DispatchStage>,
  options: AlertDispatchOptions
): Promise<AlertDispatchOutcome> {
  const { db, host, logger } = deps;
  const alertId = typeof raw.id === "string" ? raw.id : "";
  if (!alertId) {
    logger.warn("engine.alert.enqueue: missing id; dropping");
    return { ok: false, reason: "the alert has no id", cause: "refused" };
  }
  const target: AlertReportTarget = { rowId: typeof raw.rowId === "string" ? raw.rowId : "", envelopeId: alertId };
  if (!options.replay) {
    const tooOld = staleReason(raw, deps.wallClock ?? Date.now, logger);
    if (tooOld !== null) {
      logger.info("engine.alert.enqueue: event too old; dropping", { alertId, reason: tooOld });
      await reportAlertNotPlayed(db, logger, { target, reason: tooOld });
      return { ok: false, reason: tooOld, cause: "stale" };
    }
  }
  const parameters =
    typeof raw.parameters === "object" && raw.parameters !== null ? (raw.parameters as Record<string, unknown>) : {};
  const parsed = await timings.time("layout", async () =>
    parseAlertLayout(parameters.layout, await host.loadWidgetCatalog())
  );
  if (!parsed.ok) {
    logger.warn("engine.alert.enqueue: unusable parameters.layout; dropping", { alertId, reason: parsed.reason });
    await reportAlertNotPlayed(db, logger, { target, reason: parsed.reason });
    return { ok: false, reason: parsed.reason, cause: "refused" };
  }
  if (parsed.rejected.length > 0) {
    logger.warn("engine.alert.enqueue: dropped layout widgets that cannot play in an alert", {
      alertId,
      rejected: parsed.rejected,
    });
  }
  if (parsed.rejectedBehaviors.length > 0) {
    logger.warn("engine.alert.enqueue: dropped layout behaviors the engine cannot play", {
      alertId,
      rejected: parsed.rejectedBehaviors,
    });
  }
  if (Object.keys(parsed.layout.widgets).length === 0) {
    // An empty layout is nearly always the consequence of the rejections
    // above, so the reason carries them: "the layout contains no widgets" on
    // its own sends the operator back to look for what it already knows.
    const reason =
      parsed.rejected.length > 0
        ? `no widget in the layout can play in an alert: ${parsed.rejected.map((r) => r.reason).join("; ")}`
        : "the layout contains no widgets";
    logger.warn("engine.alert.enqueue: layout has no widgets to play; dropping", { alertId, reason });
    await reportAlertNotPlayed(db, logger, { target, reason });
    return { ok: false, reason, cause: "refused" };
  }
  if (!hasVisibleWidget(parsed.layout)) {
    // A hidden widget does not play, so this alert would be an empty
    // stretch of the queue.
    const reason = "every widget in the layout is hidden";
    logger.warn("engine.alert.enqueue: layout has no visible widget; dropping", { alertId });
    await reportAlertNotPlayed(db, logger, { target, reason });
    return { ok: false, reason, cause: "refused" };
  }
  const eventType = typeof raw.event?.type === "string" ? raw.event.type : "";
  const delivery: Omit<AlertDelivery, "frames"> = {
    alertId,
    ...(target.rowId ? { rowId: target.rowId } : {}),
    layout: parsed.layout,
    event: eventType ? { type: eventType, data: raw.event?.data ?? null } : null,
  };
  const outcome = await fanOutAlert({ target: alertStepTarget(parameters), report: target, delivery }, deps, timings);
  if (outcome.ok) {
    // One line per alert, so where an alert's time went before any page
    // heard of it can be read off the log. Alert volume is low.
    logger.info("engine.alert.enqueue: dispatched", { alertId, scenes: outcome.scenes, ...timings.logFields() });
  }
  return outcome;
}

const rulesCatalog = Catalog.static();

/**
 * The reason an alert's event was too old to alert on when it arrived, or null
 * when it is fresh, carries no time to judge, or its kind is not judged. The
 * window is the workflow's `maxEventAge` when the envelope carries one and
 * the rules' default otherwise. An envelope that cannot be judged is let
 * through and logged: the alert's layout checks that follow still apply.
 */
function staleReason(raw: AlertEnvelope, wallClock: () => number, logger: Logger): string | null {
  const event = raw.event;
  if (typeof event !== "object" || event === null || typeof event.type !== "string") {
    return null;
  }
  const maxEventAge = parseEnvelopeMaxEventAge(raw.maxEventAge, logger);
  if (maxEventAge === "never") {
    return null;
  }
  const time = typeof event.occurredAt === "string" ? event.occurredAt : event.time;
  const facts = classify(rulesCatalog, {
    type: event.type,
    source: typeof event.source === "string" ? event.source : "",
    platform: typeof event.platform === "string" ? event.platform : "",
    time: typeof time === "string" ? time : "",
  });
  if (!facts.ok) {
    logger.warn("engine.alert.enqueue: event cannot be judged for freshness", { reason: facts.error.message });
    return null;
  }
  const now = wallClock();
  if (isFresh(facts.value, now, maxEventAge ?? undefined) || facts.value.timeMs === null) {
    return null;
  }
  return `event too old (${Math.round((now - facts.value.timeMs) / MS_PER_SECOND)} s)`;
}

/** The envelope's override in milliseconds, "never", or null for the default window. */
function parseEnvelopeMaxEventAge(value: unknown, logger: Logger): number | "never" | null {
  if (typeof value !== "string" || value === "") {
    return null;
  }
  const parsed = parseMaxEventAge(value);
  if (!parsed.ok) {
    logger.warn("engine.alert.enqueue: unusable maxEventAge; using the default window", { maxEventAge: value });
    return null;
  }
  return parsed.value.kind === "never" ? "never" : parsed.value.ms;
}

/**
 * Record that an alert will not play, against the row the engine wrote as it
 * published.
 *
 * Reported rather than only logged because the operator who fired the alert is
 * not reading this service's log — and from the browser an alert that was
 * refused is indistinguishable from one that was never sent.
 *
 * Swallows its own failure at debug. The engine's row is best-effort, so an
 * alert published without one answers NOT_FOUND, which is the expected case and
 * not worth a warning; the refusal itself has already been logged by the
 * caller. Throwing here would kill the subscription over a bookkeeping miss.
 */
export async function reportAlertNotPlayed(
  db: AlertLifecycleWriter,
  logger: Logger,
  alert: { target: AlertReportTarget; reason: string }
): Promise<void> {
  try {
    await updateAlertLifecycle(db, alert.target, "failed", alert.reason);
  } catch (err) {
    logger.debug("engine.alert.enqueue: refusal not recorded", {
      alertId: alert.target.envelopeId,
      rowId: alert.target.rowId,
      error: err instanceof Error ? err.message : String(err),
    });
  }
}

/**
 * Fan-out targeting: for every scene currently holding an open SSE
 * connection, deliver the alert to each alert widget answering to the
 * step's target name. Only running scenes are considered, which is what
 * makes a scene nobody has open behave as disabled. A scene with no alert
 * widget of that name gets no DB write.
 */
async function fanOutAlert(
  alert: { target: string; report: AlertReportTarget; delivery: Omit<AlertDelivery, "frames"> },
  deps: AlertDispatchDeps,
  timings: StageTimings<DispatchStage>
): Promise<AlertDispatchOutcome> {
  const { db, host, deliveryStore, logger } = deps;
  const connectedSceneIds = deliveryStore.connectedSceneIds();
  // Framed on the first scene that will record the alert, so an alert that
  // reaches nobody costs no barkloader round trip.
  let framed: Promise<AlertDelivery["frames"]> | undefined;
  let recorded = 0;
  for (const sceneId of connectedSceneIds) {
    const state = await timings.time("scenes", () => host.loadSceneById(sceneId));
    // An alert composition is played by steps, never delivered to: only a
    // scene's alert widgets receive alerts, even if a page were open on one.
    if (!state || state.kind !== "scene") {
      continue;
    }
    const targetInstanceIds = alertWidgetsNamed(state.instances, alert.target).map((instance) => instance.id);
    if (targetInstanceIds.length === 0) {
      continue;
    }
    framed ??= timings.time("frames", () => deps.framing.frameAlert(alert.delivery.layout));
    let frames: AlertDelivery["frames"];
    try {
      frames = await framed;
    } catch (err) {
      if (!(err instanceof AlertFrameUnavailableError)) {
        throw err;
      }
      logger.warn("engine.alert.enqueue: a widget's frame is unavailable; dropping", {
        alertId: alert.delivery.alertId,
        reason: err.message,
      });
      await reportAlertNotPlayed(db, logger, { target: alert.report, reason: err.message });
      return { ok: false, reason: err.message, cause: "refused" };
    }
    const delivery: AlertDelivery = { ...alert.delivery, frames };
    const eventId = await timings.time("record", () =>
      deliveryStore.recordEvent({
        sceneId,
        type: ALERT_EVENT_TYPE,
        key: delivery.alertId,
        value: delivery,
        targetInstanceIds,
      })
    );
    if (!eventId) {
      logger.warn("fanOutAlert: recordEvent failed", { sceneId, alertId: alert.delivery.alertId });
      continue;
    }
    recorded += 1;
  }

  // An alert that reaches nothing looks, from the browser, identical to
  // one that was never published, and every step before this one
  // succeeded. Say so once, naming the target so a misspelled alert
  // widget name is easy to spot. Alert volume is low enough that one
  // line per undelivered alert is not spam.
  if (recorded === 0) {
    const reason = `no alert widget named ${JSON.stringify(alert.target)} on a running scene`;
    logger.warn("alert matched no alert widget on a running scene; nothing delivered", {
      target: alert.target,
      alertId: alert.delivery.alertId,
      connectedScenes: connectedSceneIds.length,
    });
    // Nothing was wrong with this alert — it was correct and nobody was
    // listening. Reported all the same, because "it didn't appear" is the
    // question being asked, and a misspelled target name looks identical to a
    // scene nobody opened.
    await reportAlertNotPlayed(db, logger, { target: alert.report, reason });
    return { ok: false, reason, cause: "no_scene" };
  }
  return { ok: true, scenes: recorded };
}
