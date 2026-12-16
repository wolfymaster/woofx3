import { EventType } from "@woofx3/common/cloudevents/Twitch/events";
import { type Backoff, type BackoffConfig, createBackoff } from "@woofx3/common/runtime";
import { errorMessage, type Logger, type RandomSource, type Timers } from "../../../../host/deps";
import { ackFrame, HEARTBEAT_PING, HEARTBEAT_PONG, type ProxyEventFrame, parseProxyFrame } from "./proxy-frames";
import type { DesiredSubscriptions, EventTransport, SubscriptionFailure } from "./types";

export interface ProxyTransportOptions {
  /** How long `start` waits for the first connection before reporting not ready. */
  settleTimeoutMs: number;
  /** How long one attempt to open the socket may take. */
  connectTimeoutMs: number;
  /** Wait between attempts: jittered, doubling from base to max, reset by a connection. */
  backoff: BackoffConfig;
  /** How many published event ids are remembered to drop a redelivery whose ack was lost. */
  publishedIdsCapacity: number;
  /**
   * How often the socket is pinged. A socket that has heard nothing, not even a pong, since the previous ping is
   * dead and is closed so the session reconnects: a half-open link raises no close event of its own.
   */
  heartbeatIntervalMs: number;
  /** How long the bus may take to accept one event; past it the event is left unacked, so a hung bus cannot stall the frames behind it. */
  publishTimeoutMs: number;
}

export interface ProxyTransportDeps {
  url: string;
  /** `<engineId>.<secret>`: sent as the bearer token, never logged. */
  token: string;
  logger: Logger;
  timers: Timers;
  random: RandomSource;
  /** Dials the proxy; the engine never accepts a connection for this. */
  openSocket(url: string, token: string): WebSocket;
  /** Resolves once the bus accepted the event and rejects when it did not: the ack depends on it. */
  publish(subject: string, data: Uint8Array, occurredAt: Date): Promise<void>;
  /** Subjects the adapter may publish; an event of any other type is skipped. */
  subjects: ReadonlySet<string>;
  /** Told after a stream.started or stream.ended is published, as the direct path does. */
  onStreamLiveChange?: (live: boolean, startedAt?: string) => void;
  options: ProxyTransportOptions;
}

const encoder = new TextEncoder();
const NORMAL_CLOSE = 1000;

/**
 * Receives events from the PlatformProxy, which holds the Twitch subscriptions
 * and delivers canonical, already stamped envelopes over a socket the engine
 * dials. Delivery is at least once: an event is acked only after the bus
 * accepted it, and the proxy offers it again until then. Envelopes are
 * published as received: restamping `occurredat` here would make a buffered
 * event look fresh.
 *
 * Which subscriptions exist is the proxy's business (maintenance registers them
 * for the engine), so there is nothing to subscribe or resubscribe here.
 */
export class ProxyEventTransport implements EventTransport {
  private readonly backoff: Backoff;
  private readonly published = new Set<string>();
  private requiredCount = 0;
  private started = false;
  private stopped = false;
  private socket: WebSocket | undefined;
  private connected = false;
  private loop: Promise<void> | undefined;
  /** Frames wait here and are handled one at a time, so events publish in the order the proxy sent them. */
  private readonly frames: Array<{ socket: WebSocket; text: string }> = [];
  /** The drain loop while frames are being handled; undefined when idle. */
  private draining: Promise<void> | undefined;
  private endSession: (() => void) | undefined;
  private cancelWait: (() => void) | undefined;
  private readonly firstConnection = Promise.withResolvers<void>();

  constructor(private readonly deps: ProxyTransportDeps) {
    this.backoff = createBackoff(deps.options.backoff, deps.random);
  }

  async start(desired: DesiredSubscriptions, signal: AbortSignal): Promise<void> {
    if (this.started) {
      throw new Error("twitch: the proxy transport is already started");
    }
    this.started = true;
    this.requiredCount = desired.filter((subscription) => !subscription.optional).length;
    this.loop = this.run();
    const settle = Promise.withResolvers<void>();
    const timer = this.deps.timers.setTimeout(settle.resolve, this.deps.options.settleTimeoutMs);
    const onAbort = () => settle.resolve();
    signal.addEventListener("abort", onAbort, { once: true });
    try {
      await Promise.race([this.firstConnection.promise, settle.promise]);
    } finally {
      this.deps.timers.clearTimeout(timer);
      signal.removeEventListener("abort", onAbort);
    }
  }

  async resubscribe(): Promise<void> {
    // The proxy keeps this engine's subscriptions for as long as it is routed to it; a relink changes nothing there.
  }

  isReady(): boolean {
    return this.connected;
  }

  failedSubscriptions(): SubscriptionFailure[] {
    return [];
  }

  /** The proxy does not report per subscription, so a live connection counts as every required one. */
  establishedCount(): number {
    return this.connected ? this.requiredCount : 0;
  }

  async stop(): Promise<void> {
    this.stopped = true;
    this.cancelWait?.();
    this.socket?.close(NORMAL_CLOSE, "engine stopping");
    this.endSession?.();
    await this.loop;
    await this.draining;
  }

  private async run(): Promise<void> {
    while (!this.stopped) {
      await this.session();
      if (this.stopped) {
        return;
      }
      const delayMs = this.backoff.next();
      this.deps.logger.warn("twitch: the proxy connection is down; reconnecting", { delayMs });
      await this.wait(delayMs);
    }
  }

  /** One connection from dial to close. Never rejects: every failure ends in a reconnect. */
  private session(): Promise<void> {
    const { timers, logger, options } = this.deps;
    return new Promise<void>((resolve) => {
      let socket: WebSocket;
      try {
        socket = this.deps.openSocket(this.deps.url, this.deps.token);
      } catch (err) {
        logger.error("twitch: could not dial the proxy", { err: errorMessage(err) });
        resolve();
        return;
      }
      const openTimer = timers.setTimeout(() => {
        logger.error("twitch: the proxy did not accept the connection in time");
        socket.close();
      }, options.connectTimeoutMs);
      let awaitingReply = false;
      const end = () => {
        timers.clearTimeout(openTimer);
        timers.clearInterval(heartbeat);
        this.connected = false;
        if (this.socket === socket) {
          this.socket = undefined;
        }
        this.endSession = undefined;
        resolve();
      };
      const heartbeat = timers.setInterval(() => {
        if (awaitingReply) {
          logger.error("twitch: the proxy stopped answering; closing the connection to reconnect");
          socket.close();
          end();
          return;
        }
        if (socket.readyState === WebSocket.OPEN) {
          awaitingReply = true;
          socket.send(HEARTBEAT_PING);
        }
      }, options.heartbeatIntervalMs);
      this.socket = socket;
      this.endSession = end;
      socket.addEventListener("open", () => {
        timers.clearTimeout(openTimer);
        this.connected = true;
        this.backoff.reset();
        this.firstConnection.resolve();
        logger.info("twitch: connected to the proxy");
      });
      socket.addEventListener("message", (message) => {
        if (typeof message.data !== "string") {
          logger.warn("twitch: ignoring a binary frame from the proxy");
          return;
        }
        awaitingReply = false;
        const text = message.data;
        if (text === HEARTBEAT_PONG) {
          return;
        }
        this.frames.push({ socket, text });
        this.draining ??= this.drain();
      });
      socket.addEventListener("error", () => {
        // The event carries no cause (a refused token and an unreachable host look alike); the close that follows ends the session.
        logger.error("twitch: the proxy connection failed");
      });
      socket.addEventListener("close", (event) => {
        logger.info("twitch: the proxy connection closed", { code: event.code, reason: event.reason });
        end();
      });
    });
  }

  /**
   * Handles queued frames in order until none is left. One frame's failure is logged and the loop moves on: a
   * throw must never leave later frames unhandled while the socket stays open and keeps receiving them. A frame
   * of a socket that has since closed is dropped, since the proxy offers its event again on the next connection.
   */
  private async drain(): Promise<void> {
    try {
      for (let frame = this.frames.shift(); frame !== undefined; frame = this.frames.shift()) {
        if (this.socket !== frame.socket) {
          continue;
        }
        try {
          await this.handle(frame.socket, frame.text);
        } catch (err) {
          this.deps.logger.error("twitch: handling a proxy frame failed", { err: errorMessage(err) });
        }
      }
    } finally {
      this.draining = undefined;
    }
  }

  private async handle(socket: WebSocket, text: string): Promise<void> {
    const parsed = parseProxyFrame(text);
    if (!parsed.ok) {
      this.deps.logger.error("twitch: skipping a malformed proxy frame", { reason: parsed.reason });
      if (parsed.ackId !== undefined) {
        this.ack(socket, parsed.ackId);
      }
      return;
    }
    const { frame } = parsed;
    if (!this.deps.subjects.has(frame.envelope.type)) {
      this.deps.logger.error("twitch: skipping a proxy event of a type this adapter does not publish", {
        id: frame.id,
        type: frame.envelope.type,
      });
      this.ack(socket, frame.id);
      return;
    }
    if (this.published.has(frame.id)) {
      this.ack(socket, frame.id);
      return;
    }
    try {
      await this.publishWithin(
        frame.envelope.type,
        encoder.encode(JSON.stringify(frame.envelope)),
        new Date(frame.envelope.occurredat)
      );
    } catch (err) {
      this.deps.logger.error("twitch: the bus refused a proxy event; it is left unacked for redelivery", {
        id: frame.id,
        attempt: frame.attempt,
        err: errorMessage(err),
      });
      return;
    }
    this.remember(frame.id);
    this.ack(socket, frame.id);
    this.notifyLive(frame);
  }

  private publishWithin(subject: string, data: Uint8Array, occurredAt: Date): Promise<void> {
    const { timers, publish, options } = this.deps;
    return new Promise<void>((resolve, reject) => {
      const timer = timers.setTimeout(
        () => reject(new Error(`the bus took longer than ${options.publishTimeoutMs} ms`)),
        options.publishTimeoutMs
      );
      publish(subject, data, occurredAt).then(
        () => {
          timers.clearTimeout(timer);
          resolve();
        },
        (err) => {
          timers.clearTimeout(timer);
          reject(err);
        }
      );
    });
  }

  private remember(id: string): void {
    this.published.add(id);
    if (this.published.size > this.deps.options.publishedIdsCapacity) {
      const oldest = this.published.values().next().value;
      if (oldest !== undefined) {
        this.published.delete(oldest);
      }
    }
  }

  private ack(socket: WebSocket, id: string): void {
    if (this.socket !== socket || socket.readyState !== WebSocket.OPEN) {
      this.deps.logger.warn(
        "twitch: the proxy connection closed before an event could be acked; it will be offered again",
        {
          id,
        }
      );
      return;
    }
    socket.send(ackFrame([id]));
  }

  private notifyLive(frame: ProxyEventFrame): void {
    const { type, data } = frame.envelope;
    // The event is already published and acked, so a failing listener cannot be retried by redelivery: log it.
    try {
      if (type === EventType.StreamOnline) {
        const startedAt = (data as { startedAt?: unknown } | undefined)?.startedAt;
        this.deps.onStreamLiveChange?.(true, typeof startedAt === "string" ? startedAt : undefined);
      } else if (type === EventType.StreamOffline) {
        this.deps.onStreamLiveChange?.(false);
      }
    } catch (err) {
      this.deps.logger.error("twitch: the stream-live listener failed", { type, err: errorMessage(err) });
    }
  }

  private wait(ms: number): Promise<void> {
    return new Promise<void>((resolve) => {
      const timer = this.deps.timers.setTimeout(() => {
        this.cancelWait = undefined;
        resolve();
      }, ms);
      this.cancelWait = () => {
        this.deps.timers.clearTimeout(timer);
        this.cancelWait = undefined;
        resolve();
      };
    });
  }
}
