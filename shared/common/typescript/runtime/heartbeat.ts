import {
  EventSpecVersion,
  type SchemaHeartbeatData as HeartbeatData,
  type SchemaHeartbeatEvent as HeartbeatEvent,
  HeartbeatEventSubject,
  HeartbeatEventType,
} from "../cloudevents/messages.gen";
import { validateHeartbeatEvent } from "../cloudevents/messages.validate.gen";

/**
 * The heartbeat a service publishes on `service.heartbeat.reported`. Throws when the result does not fit the contract,
 * which can only be an empty application name: the caller is a timer that must not publish a message nobody counts.
 */
export function buildHeartbeat(applicationName: string, ready: boolean, now: Date): HeartbeatEvent {
  const event: HeartbeatEvent = {
    specversion: EventSpecVersion.Value1_0_0,
    id: crypto.randomUUID(),
    type: HeartbeatEventType.service_heartbeat_reported,
    source: applicationName,
    subject: HeartbeatEventSubject.service_heartbeat_reported,
    time: now.toISOString(),
    data: { application: applicationName, ready },
  };
  if (!validateHeartbeatEvent(event)) {
    const [first] = validateHeartbeatEvent.errors ?? [];
    throw new Error(`heartbeat for "${applicationName}" does not fit its contract: ${first?.message ?? "invalid"}`);
  }
  return event;
}

/** What a heartbeat reports, or undefined for anything on the subject that is not a heartbeat. */
export function readHeartbeat(payload: unknown): HeartbeatData | undefined {
  return validateHeartbeatEvent(payload) ? payload.data : undefined;
}

/** The subject of the connectivity ping a monitor's liveness check publishes; it is not a heartbeat. */
export function livenessSubject(applicationName: string): string {
  return `_HEALTH.${applicationName}.ping`;
}
