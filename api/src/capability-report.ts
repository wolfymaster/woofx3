import { ENGINE_CAPABILITIES_SCHEMA, type EngineHosting, supportedEngineCapabilities } from "@woofx3/api";
import { type EngineCapabilitiesReportedEvent, EngineEventType } from "@woofx3/api/webhooks";

/** What `GET /health` advertises, as the event the maintenance service files in its fleet record. */
export function capabilitiesReportedEvent(
  version: string,
  hosting: EngineHosting | null
): EngineCapabilitiesReportedEvent {
  return {
    type: EngineEventType.ENGINE_CAPABILITIES_REPORTED,
    version,
    schema: ENGINE_CAPABILITIES_SCHEMA,
    enabled: [...supportedEngineCapabilities(hosting)].sort(),
  };
}
