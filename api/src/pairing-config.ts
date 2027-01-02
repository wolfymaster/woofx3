/**
 * The limits on browser pairing and device login (see pairing.ts and docs/services/api/pairing.md).
 * Each one bounds what an unauthenticated caller can make the engine hold or
 * do, so none can be switched off.
 */
export interface PairingConfig {
  /** How long a pairing waits for a decision and a claim, in milliseconds. */
  ttlMs: number;
  /** The interval a caller is told to poll `claimPairing` at, in milliseconds (RFC 8628's default). */
  pollIntervalMs: number;
  /** What a `slow_down` adds to that interval, in milliseconds (RFC 8628). */
  slowDownStepMs: number;
  /** Pairings waiting at once, browsers and devices together: the bound on memory and on approver noise. */
  maxPending: number;
  /** Pairings waiting at once from one origin, so one origin cannot fill `maxPending`. */
  maxPendingPerOrigin: number;
  /**
   * Device logins waiting at once. A device has no origin to be told apart
   * by, so every device shares this and `deviceStartsPerMinute`. Below
   * `maxPending`, so devices never fill the slots a browser needs.
   */
  maxPendingDevices: number;
  /** Pairings one origin may start in a minute. */
  startsPerOriginPerMinute: number;
  /**
   * Device logins that may start in a minute. Below `startsPerAddressPerMinute`,
   * so devices behind the reverse proxy a browser also comes through leave
   * it some of the proxy address's starts.
   */
  deviceStartsPerMinute: number;
  /** Pairings browsers and devices together may start in a minute; a non-browser caller can forge `Origin`. */
  startsPerMinute: number;
  /**
   * Pairings one peer address may start in a minute, whatever `Origin` it
   * sends. The address is the one the server sees: behind a reverse proxy
   * every caller shares the proxy's, and the limit applies to them together.
   */
  startsPerAddressPerMinute: number;
  /** Claims or cancels with a wrong verifier, from the pairing's own origin (none, for a device), that end a pairing. */
  claimFailuresBeforeCancel: number;
  /** Denied pairings remembered so whoever started them learns of the denial; the oldest is forgotten first. */
  maxDeniedRemembered: number;
}

export const DEFAULT_PAIRING_CONFIG: PairingConfig = {
  ttlMs: 10 * 60_000,
  pollIntervalMs: 5_000,
  slowDownStepMs: 5_000,
  maxPending: 5,
  maxPendingPerOrigin: 2,
  maxPendingDevices: 3,
  startsPerOriginPerMinute: 6,
  deviceStartsPerMinute: 6,
  startsPerMinute: 20,
  startsPerAddressPerMinute: 10,
  claimFailuresBeforeCancel: 3,
  maxDeniedRemembered: 20,
};

/** Throws, naming the field, when a limit is not a positive integer or the limits contradict each other. */
export function validatePairingConfig(config: PairingConfig): PairingConfig {
  for (const [name, value] of Object.entries(config)) {
    if (!Number.isInteger(value) || value < 1) {
      throw new Error(`PairingConfig.${name} must be a positive integer, got ${value}`);
    }
  }
  if (config.maxPendingPerOrigin > config.maxPending) {
    throw new Error(
      `PairingConfig.maxPendingPerOrigin (${config.maxPendingPerOrigin}) exceeds maxPending (${config.maxPending})`
    );
  }
  if (config.maxPendingDevices >= config.maxPending) {
    throw new Error(
      `PairingConfig.maxPendingDevices (${config.maxPendingDevices}) must be below maxPending (${config.maxPending})`
    );
  }
  if (config.deviceStartsPerMinute >= config.startsPerAddressPerMinute) {
    throw new Error(
      `PairingConfig.deviceStartsPerMinute (${config.deviceStartsPerMinute}) must be below startsPerAddressPerMinute (${config.startsPerAddressPerMinute})`
    );
  }
  if (config.startsPerAddressPerMinute > config.startsPerMinute) {
    throw new Error(
      `PairingConfig.startsPerAddressPerMinute (${config.startsPerAddressPerMinute}) exceeds startsPerMinute (${config.startsPerMinute})`
    );
  }
  if (config.startsPerOriginPerMinute > config.startsPerMinute) {
    throw new Error(
      `PairingConfig.startsPerOriginPerMinute (${config.startsPerOriginPerMinute}) exceeds startsPerMinute (${config.startsPerMinute})`
    );
  }
  return config;
}
