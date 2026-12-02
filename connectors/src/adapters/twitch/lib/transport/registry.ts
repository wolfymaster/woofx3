import { AVAILABLE_TRANSPORT_IDS, type EventTransport, type TransportId } from "./types";

export type TransportFactory = () => EventTransport;

/** Transport factories by id. Built once by the adapter's wiring and passed in, never module state. */
export class TransportRegistry {
  private readonly factories = new Map<TransportId, TransportFactory>();

  register(id: TransportId, factory: TransportFactory): void {
    if (this.factories.has(id)) {
      throw new Error(`twitch: transport ${id} is registered twice`);
    }
    this.factories.set(id, factory);
  }

  create(id: TransportId): EventTransport {
    const factory = this.factories.get(id);
    if (factory === undefined) {
      throw new Error(
        `twitch: no transport registered for ${JSON.stringify(id)}; available: ${AVAILABLE_TRANSPORT_IDS.join(", ")}`
      );
    }
    return factory();
  }
}
