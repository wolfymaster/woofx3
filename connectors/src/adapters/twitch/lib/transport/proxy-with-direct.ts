import type { DesiredSubscriptions, EventTransport, SubscriptionFailure } from "./types";

/**
 * The PlatformProxy delivers only the events a sleeping engine needs. An
 * awake engine needs the rest too, so this runs the proxy for what it
 * delivers and the engine's own EventSub connection for the subscriptions
 * `directOf` picks from the desired list, with one readiness that needs
 * both. Nothing is registered with the proxy for the direct ones.
 */
// stylegate:ignore TS-NAM-001 reason="Transport files sit in one directory under lowercase names (direct.ts, proxy.ts, registry.ts); this one matches them."
export class ProxyWithDirectTransport implements EventTransport {
  constructor(
    private readonly proxy: EventTransport,
    private readonly direct: EventTransport,
    private readonly directOf: (desired: DesiredSubscriptions) => DesiredSubscriptions
  ) {}

  async start(desired: DesiredSubscriptions, signal: AbortSignal): Promise<void> {
    const directDesired = this.directOf(desired);
    const proxyDesired = desired.filter((subscription) => !directDesired.includes(subscription));
    await Promise.all([this.proxy.start(proxyDesired, signal), this.direct.start(directDesired, signal)]);
  }

  async resubscribe(signal: AbortSignal): Promise<void> {
    await Promise.all([this.proxy.resubscribe(signal), this.direct.resubscribe(signal)]);
  }

  isReady(): boolean {
    return this.proxy.isReady() && this.direct.isReady();
  }

  failedSubscriptions(): SubscriptionFailure[] {
    return [...this.proxy.failedSubscriptions(), ...this.direct.failedSubscriptions()];
  }

  establishedCount(): number {
    return this.proxy.establishedCount() + this.direct.establishedCount();
  }

  /** Stops both even when one refuses, so a failed stop never leaves the other connected. */
  async stop(): Promise<void> {
    const outcomes = await Promise.allSettled([this.proxy.stop(), this.direct.stop()]);
    const failure = outcomes.find((outcome): outcome is PromiseRejectedResult => outcome.status === "rejected");
    if (failure !== undefined) {
      throw failure.reason;
    }
  }
}
