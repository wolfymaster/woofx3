import { HEALTH_CHECK_INTERVAL_MS } from "@woofx3/common/runtime";
import { z } from "zod";
import type { ChatEnv } from "./chat";

/**
 * Defaults for the host's tunables. Each served subject declares its own reply
 * budget next to its adapter, so there is no host-wide one here.
 */
export const HOST_DEFAULTS = {
  /** Backstop: links are re-read this often even when no settings event arrives. */
  reconcileIntervalMs: 60_000,
  backoffBaseMs: 1_000,
  backoffMaxMs: 300_000,
  /** This many failed starts or faults within the window parks an adapter until its settings change. */
  parkAfterFailures: 5,
  parkWindowMs: 600_000,
  /** How long one adapter's stop may take before it is marked stopped anyway. */
  stopDeadlineMs: 10_000,
  /**
   * Every db-proxy call (the startup ping and each link read) is aborted after
   * this long. Below the backstop interval, so a hung db-proxy costs one pass
   * a warning instead of stalling every pass after it, and below the
   * runtime's health check interval, so one health ping ends before the next.
   */
  dbProxyTimeoutMs: 2_000,
  /**
   * The runtime's health check counts db-proxy unhealthy only after this many
   * failed pings in a row. A failed check reconnects every service, so one
   * dropped ping must not restart the host.
   */
  dbProxyHealthFailures: 3,
  /** Handlers one subscription runs at once, and messages it queues behind them before dropping. */
  adapterConcurrency: 16,
  adapterQueueCap: 256,
  /**
   * Whole-process shutdown, after which the process exits 1. Must exceed
   * dbProxyTimeoutMs plus the chat drain plus the larger of stopDeadlineMs and
   * the longest served budget (Host checks the budgets once the adapters are loaded). Under the
   * orchestrator, connectors depends on the bus and db-proxy, which are asked
   * to stop once dependentStopPeriod (8s,
   * build/orchestrator/internal/supervisor/stop.go) has passed; a drain that
   * runs longer loses them. The bus and db-proxy going away during that final
   * drain only costs the last unflushed replies.
   */
  shutdownDeadlineMs: 15_000,
} as const;

/**
 * The runtime's heartbeat and liveness publishes. Not configurable: they match
 * the other Bun services, which every bus consumer already expects.
 */
export const RUNTIME_HEARTBEAT_INTERVAL_MS = 250_000;
export const RUNTIME_LIVENESS_INTERVAL_MS = 300_000;

const positiveMs = z.number().int().positive();

// loadRuntimeEnv coerces all-digit values to numbers before the schema sees them.
export const HostEnvSchema = z.object({
  woofx3ConnectorsPort: z
    .number({ error: (issue) => (issue.input === undefined ? "WOOFX3_CONNECTORS_PORT is required" : undefined) })
    .int()
    .min(1)
    .max(65_535),
  woofx3ConnectorsReconcileIntervalMs: positiveMs.default(HOST_DEFAULTS.reconcileIntervalMs),
  woofx3ConnectorsBackoffBaseMs: positiveMs.default(HOST_DEFAULTS.backoffBaseMs),
  woofx3ConnectorsBackoffMaxMs: positiveMs.default(HOST_DEFAULTS.backoffMaxMs),
  woofx3ConnectorsParkAfterFailures: z.number().int().positive().default(HOST_DEFAULTS.parkAfterFailures),
  woofx3ConnectorsParkWindowMs: positiveMs.default(HOST_DEFAULTS.parkWindowMs),
  woofx3ConnectorsStopDeadlineMs: positiveMs.default(HOST_DEFAULTS.stopDeadlineMs),
  woofx3ConnectorsDbProxyTimeoutMs: positiveMs.default(HOST_DEFAULTS.dbProxyTimeoutMs),
  woofx3ConnectorsDbProxyHealthFailures: z.number().int().positive().default(HOST_DEFAULTS.dbProxyHealthFailures),
  woofx3ConnectorsAdapterConcurrency: z.number().int().positive().default(HOST_DEFAULTS.adapterConcurrency),
  woofx3ConnectorsAdapterQueueCap: z.number().int().nonnegative().default(HOST_DEFAULTS.adapterQueueCap),
  woofx3ConnectorsShutdownDeadlineMs: positiveMs.default(HOST_DEFAULTS.shutdownDeadlineMs),
});

export type HostEnv = z.infer<typeof HostEnvSchema>;

export interface HostConfig {
  port: number;
  reconcileIntervalMs: number;
  backoff: { baseMs: number; maxMs: number };
  park: { afterFailures: number; windowMs: number };
  stopDeadlineMs: number;
  dbProxyTimeoutMs: number;
  dbProxyHealthFailures: number;
  subscriptionLimits: { concurrency: number; queueCap: number };
  shutdownDeadlineMs: number;
}

/** Cross-field rules the per-key schema cannot express. Returns one message per broken rule. */
export function hostConfigProblems(env: HostEnv & Pick<ChatEnv, "woofx3ConnectorsDispatcherDrainMs">): string[] {
  const problems: string[] = [];
  if (env.woofx3ConnectorsBackoffBaseMs > env.woofx3ConnectorsBackoffMaxMs) {
    problems.push(
      `woofx3ConnectorsBackoffBaseMs (${env.woofx3ConnectorsBackoffBaseMs}) must not exceed woofx3ConnectorsBackoffMaxMs (${env.woofx3ConnectorsBackoffMaxMs})`
    );
  }
  // The runtime pings db-proxy on every health check without waiting for the
  // last one, so a ping that may outlast the interval lets pings pile up.
  if (env.woofx3ConnectorsDbProxyTimeoutMs >= HEALTH_CHECK_INTERVAL_MS) {
    problems.push(
      `woofx3ConnectorsDbProxyTimeoutMs (${env.woofx3ConnectorsDbProxyTimeoutMs}) must be below the runtime health check interval (${HEALTH_CHECK_INTERVAL_MS}ms)`
    );
  }
  const shutdownProblem = shutdownDeadlineProblem(
    {
      shutdownDeadlineMs: env.woofx3ConnectorsShutdownDeadlineMs,
      dbProxyTimeoutMs: env.woofx3ConnectorsDbProxyTimeoutMs,
      stopDeadlineMs: env.woofx3ConnectorsStopDeadlineMs,
    },
    env.woofx3ConnectorsDispatcherDrainMs,
    []
  );
  if (shutdownProblem !== undefined) {
    problems.push(shutdownProblem);
  }
  return problems;
}

/**
 * Shutdown first waits out a link read in flight, then drains chat lines in
 * flight, then stops every adapter in parallel under the longer of the stop
 * deadline and the served budgets, so a shutdown deadline at or below the
 * sum would cut off a stop still in its allowance. The served budgets are not
 * known until the adapters are loaded, so config validation passes none and
 * the host checks again with them.
 */
export function shutdownDeadlineProblem(
  config: Pick<HostConfig, "shutdownDeadlineMs" | "dbProxyTimeoutMs" | "stopDeadlineMs">,
  chatDrainMs: number,
  servedBudgetsMs: readonly number[]
): string | undefined {
  const drainMs = Math.max(config.stopDeadlineMs, ...servedBudgetsMs);
  const stopWorstCaseMs = config.dbProxyTimeoutMs + chatDrainMs + drainMs;
  if (config.shutdownDeadlineMs <= stopWorstCaseMs) {
    return `the shutdown deadline (${config.shutdownDeadlineMs}ms) must exceed the db-proxy timeout plus the chat drain plus the longest of the stop deadline and the served budgets (${stopWorstCaseMs}ms)`;
  }
  return undefined;
}

export function hostConfig(env: HostEnv): HostConfig {
  return {
    port: env.woofx3ConnectorsPort,
    reconcileIntervalMs: env.woofx3ConnectorsReconcileIntervalMs,
    backoff: { baseMs: env.woofx3ConnectorsBackoffBaseMs, maxMs: env.woofx3ConnectorsBackoffMaxMs },
    park: { afterFailures: env.woofx3ConnectorsParkAfterFailures, windowMs: env.woofx3ConnectorsParkWindowMs },
    stopDeadlineMs: env.woofx3ConnectorsStopDeadlineMs,
    dbProxyTimeoutMs: env.woofx3ConnectorsDbProxyTimeoutMs,
    dbProxyHealthFailures: env.woofx3ConnectorsDbProxyHealthFailures,
    subscriptionLimits: {
      concurrency: env.woofx3ConnectorsAdapterConcurrency,
      queueCap: env.woofx3ConnectorsAdapterQueueCap,
    },
    shutdownDeadlineMs: env.woofx3ConnectorsShutdownDeadlineMs,
  };
}
