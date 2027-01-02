import { afterEach, describe, expect, test } from "bun:test";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { RequestGuard } from "@woofx3/common/http/request-guard";
import { DEFAULT_COMPANION_REQUEST_TIMEOUT_MS, loadConfig, resolveCompanionRequestTimeoutMs } from "../src/config";

/** The minimum loadConfig requires; each test adds what it is about. */
const REQUIRED: Record<string, string> = {
  WOOFX3_API_PORT: "8080",
  WOOFX3_MESSAGEBUS_URL: "nats://127.0.0.1:4222",
  WOOFX3_BARKLOADER_URL: "http://127.0.0.1:3005",
  WOOFX3_DATABASE_PROXY_URL: "http://127.0.0.1:5555",
  WOOFX3_SCENE_MANAGER_URL: "http://127.0.0.1:9101",
  WOOFX3_BARKLOADER_WS_URL: "ws://127.0.0.1:9653/ws",
  WOOFX3_BARKLOADER_KEY: "test-barkloader-key-0123456789abcdef",
  WOOFX3_DB_PROXY_TOKEN: "test-db-proxy-token-0123456789abcdef",
};

// loadConfig writes the resolved config back into process.env, so every
// variable is snapshotted and restored, not only the ones a test sets.
const snapshot = { ...process.env };

afterEach(() => {
  for (const name of Object.keys(process.env)) {
    if (!(name in snapshot)) {
      delete process.env[name];
    }
  }
  Object.assign(process.env, snapshot);
});

function withEnv(vars: Record<string, string>): void {
  delete process.env.WOOFX3_API_HOST;
  delete process.env.API_HOST;
  delete process.env.PORT;
  delete process.env.API_PORT;
  delete process.env.MESSAGEBUS_URL;
  delete process.env.BARKLOADER_URL;
  delete process.env.STREAMWARE_URL;
  delete process.env.WOOFX3_BEHIND_EDGE;
  delete process.env.WOOFX3_REGISTRATION_MODE;
  delete process.env.WOOFX3_REGISTRATION_TOKEN;
  delete process.env.WOOFX3_ALLOWED_HOSTS;
  delete process.env.WOOFX3_ALLOWED_ORIGINS;
  delete process.env.WOOFX3_UI_URL;
  Object.assign(process.env, REQUIRED, vars);
}

/**
 * Points the loader at a .woofx3.json holding `config`, as a release package
 * ships one, runs `check`, and removes the file.
 */
function withConfigFile(config: Record<string, string>, check: () => void): void {
  const dir = mkdtempSync(join(tmpdir(), "woofx3-config-"));
  try {
    const configPath = join(dir, ".woofx3.json");
    writeFileSync(configPath, JSON.stringify(config));
    process.env.WOOFX3_CONFIG = configPath;
    check();
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

describe("keys without a default", () => {
  for (const key of ["WOOFX3_API_PORT", "WOOFX3_MESSAGEBUS_URL", "WOOFX3_BARKLOADER_URL"]) {
    test(`${key} stops startup naming the key when unset`, () => {
      withEnv({});
      delete process.env[key];

      expect(() => loadConfig()).toThrow(`${key} is required`);
    });
  }

  test("the configured port and bus URL are the ones loaded", () => {
    withEnv({ WOOFX3_API_PORT: "20101", WOOFX3_MESSAGEBUS_URL: "nats://127.0.0.1:20102" });

    const config = loadConfig();
    expect(config.port).toBe(20101);
    expect(config.nats.url).toBe("nats://127.0.0.1:20102");
  });
});

describe("streamware URL", () => {
  test("follows the scene manager's URL when it is not set", () => {
    withEnv({ WOOFX3_SCENE_MANAGER_URL: "http://127.0.0.1:20103" });
    delete process.env.WOOFX3_STREAMWARE_URL;

    expect(loadConfig().streamwareUrl).toBe("http://127.0.0.1:20103");
  });

  test("is the one set when it is set", () => {
    withEnv({ WOOFX3_STREAMWARE_URL: "http://127.0.0.1:20104" });

    expect(loadConfig().streamwareUrl).toBe("http://127.0.0.1:20104");
  });
});

describe("api listener", () => {
  test("binds loopback unless told otherwise", () => {
    withEnv({});

    expect(loadConfig().host).toBe("127.0.0.1");
  });

  test("binds the host WOOFX3_API_HOST names", () => {
    withEnv({ WOOFX3_API_HOST: "0.0.0.0" });

    expect(loadConfig().host).toBe("0.0.0.0");
  });
});

describe("secure defaults", () => {
  test("registration is first when neither a mode nor a token is set", () => {
    withEnv({});

    expect(loadConfig().registration).toEqual({ mode: "first", token: null });
  });

  test("open registration stops startup behind the edge", () => {
    withEnv({ WOOFX3_REGISTRATION_MODE: "open", WOOFX3_BEHIND_EDGE: "true" });

    expect(() => loadConfig()).toThrow("WOOFX3_REGISTRATION_MODE=open");
  });

  test("open registration stops startup on a non-loopback bind", () => {
    withEnv({ WOOFX3_REGISTRATION_MODE: "open", WOOFX3_API_HOST: "0.0.0.0" });

    expect(() => loadConfig()).toThrow("WOOFX3_REGISTRATION_MODE=open");
  });

  test("open registration is allowed on a loopback-only engine", () => {
    withEnv({ WOOFX3_REGISTRATION_MODE: "open" });

    expect(loadConfig().registration.mode).toBe("open");
  });

  test("a PORT exported by the parent shell does not change the exposure", () => {
    withEnv({ WOOFX3_REGISTRATION_MODE: "open", PORT: "3000" });

    expect(loadConfig().registration.mode).toBe("open");
  });

  test("a WOOFX3_BEHIND_EDGE that is not true or false stops startup", () => {
    withEnv({ WOOFX3_BEHIND_EDGE: "yes" });

    expect(() => loadConfig()).toThrow();
  });

  test("an unset request guard checks Origin, and Host on a loopback-only engine", () => {
    withEnv({});

    const { requestGuard } = loadConfig();
    expect(requestGuard.allowedOrigins).not.toBeNull();
    expect(requestGuard.allowedHosts).not.toBeNull();
  });

  test("behind the edge an unset request guard still checks Origin but not Host", () => {
    withEnv({ WOOFX3_BEHIND_EDGE: "true" });

    const { requestGuard } = loadConfig();
    expect(requestGuard.allowedOrigins).not.toBeNull();
    expect(requestGuard.allowedHosts).toBeNull();
  });
});

describe("dashboard origin", () => {
  /** A managed engine as maintenance configures it: behind the edge, at its own public URL. */
  const HOSTED: Record<string, string> = {
    WOOFX3_BEHIND_EDGE: "true",
    WOOFX3_SCENE_MANAGER_URL: "https://streamer.woofx3.tv",
  };

  /** The dashboard's live WebSocket upgrade to /api, as the browser sends it through the edge. */
  function liveSocketUpgrade(origin: string): Request {
    return new Request("http://127.0.0.1:5050/api", {
      headers: {
        host: "wx3-prod-iad-eng-b84872e1.fly.dev",
        origin,
        upgrade: "websocket",
        connection: "Upgrade",
        "sec-websocket-key": "dGhlIHNhbXBsZSBub25jZQ==",
        "sec-websocket-version": "13",
      },
    });
  }

  test("a hosted engine admits the dashboard WOOFX3_UI_URL names and still refuses others", () => {
    withEnv({ ...HOSTED, WOOFX3_UI_URL: "https://woofx3.tv" });

    const guard = new RequestGuard(loadConfig().requestGuard);
    expect(guard.reject(liveSocketUpgrade("https://woofx3.tv"))).toBeNull();
    expect(guard.reject(liveSocketUpgrade("https://streamer.woofx3.tv"))).toBeNull();
    expect(guard.reject(liveSocketUpgrade("https://evil.example"))?.status).toBe(403);
  });

  test("a hosted engine admits every preview dashboard a subdomain wildcard names", () => {
    withEnv({ ...HOSTED, WOOFX3_UI_URL: "https://woofx3.tv,https://*.woofx3.com" });

    const guard = new RequestGuard(loadConfig().requestGuard);
    expect(guard.reject(liveSocketUpgrade("https://pr-12-woofx3-ui.woofx3.com"))).toBeNull();
    expect(guard.reject(liveSocketUpgrade("https://woofx3.com"))?.status).toBe(403);
  });

  test("unset or blank, only the defaults apply", () => {
    for (const vars of [HOSTED, { ...HOSTED, WOOFX3_UI_URL: "" }]) {
      withEnv(vars);

      const guard = new RequestGuard(loadConfig().requestGuard);
      expect(guard.reject(liveSocketUpgrade("https://woofx3.tv"))?.status).toBe(403);
      expect(guard.reject(liveSocketUpgrade("http://localhost:5173"))).toBeNull();
    }
  });

  test("an explicit WOOFX3_ALLOWED_ORIGINS still replaces the defaults, the dashboard included", () => {
    withEnv({ ...HOSTED, WOOFX3_UI_URL: "https://woofx3.tv", WOOFX3_ALLOWED_ORIGINS: "https://app.example" });

    const guard = new RequestGuard(loadConfig().requestGuard);
    expect(guard.reject(liveSocketUpgrade("https://app.example"))).toBeNull();
    expect(guard.reject(liveSocketUpgrade("https://woofx3.tv"))?.status).toBe(403);
  });

  test("a malformed WOOFX3_UI_URL stops startup", () => {
    withEnv({ ...HOSTED, WOOFX3_UI_URL: "woofx3.tv" });

    expect(() => loadConfig()).toThrow("WOOFX3_UI_URL");
  });
});

describe("release version", () => {
  test("is the version WOOFX3_VERSION gives", () => {
    withEnv({ WOOFX3_VERSION: "v1.2.3" });

    expect(loadConfig().version).toBe("v1.2.3");
  });

  test("is the version a release package's config carries", () => {
    delete process.env.WOOFX3_VERSION;
    withEnv({});

    withConfigFile({ version: "v1.2.3" }, () => {
      expect(loadConfig().version).toBe("v1.2.3");
    });
  });

  test("is WOOFX3_VERSION over the packaged config's", () => {
    withEnv({ WOOFX3_VERSION: "v2.0.0" });

    withConfigFile({ version: "v1.2.3" }, () => {
      expect(loadConfig().version).toBe("v2.0.0");
    });
  });

  test("is dev when nothing stamps one", () => {
    delete process.env.WOOFX3_VERSION;
    withEnv({});

    withConfigFile({}, () => {
      expect(loadConfig().version).toBe("dev");
    });
  });
});

describe("engine name", () => {
  test("is the name WOOFX3_ENGINE_NAME gives", () => {
    withEnv({ WOOFX3_ENGINE_NAME: "eng-0a1b2c3d" });

    expect(loadConfig().engineName).toBe("eng-0a1b2c3d");
  });

  test("is null when unset", () => {
    delete process.env.WOOFX3_ENGINE_NAME;
    withEnv({});

    expect(loadConfig().engineName).toBeNull();
  });
});

describe("engine region", () => {
  test("is the region WOOFX3_ENGINE_REGION gives", () => {
    withEnv({ WOOFX3_ENGINE_REGION: "iad" });

    expect(loadConfig().engineRegion).toBe("iad");
  });

  test("is null when unset or blank", () => {
    delete process.env.WOOFX3_ENGINE_REGION;
    withEnv({});
    expect(loadConfig().engineRegion).toBeNull();

    withEnv({ WOOFX3_ENGINE_REGION: "  " });
    expect(loadConfig().engineRegion).toBeNull();
    delete process.env.WOOFX3_ENGINE_REGION;
  });
});

describe("engine hosting", () => {
  test("is null when WOOFX3_HOSTING is unset or blank", () => {
    withEnv({});
    delete process.env.WOOFX3_HOSTING;
    expect(loadConfig().hosting).toBeNull();

    withEnv({ WOOFX3_HOSTING: " " });
    expect(loadConfig().hosting).toBeNull();
  });

  test("is the hosting WOOFX3_HOSTING names", () => {
    const dir = mkdtempSync(join(tmpdir(), "woofx3-config-"));
    try {
      for (const hosting of ["managed", "self", "local"]) {
        // A self-hosted engine writes its token file under the data directory.
        withEnv({ WOOFX3_HOSTING: hosting, WOOFX3_DATA_DIR: dir });
        const config = loadConfig();
        expect(config.hosting).toBe(hosting as never);
        const tokenFile = hosting === "self" ? join(dir, "data", "secrets", "registration-token") : undefined;
        expect(config.registration.tokenFile).toBe(tokenFile as never);
      }
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  });

  test("refuses any other value", () => {
    withEnv({ WOOFX3_HOSTING: "cloud" });
    expect(() => loadConfig()).toThrow("WOOFX3_HOSTING");
  });
});

describe("message bus token", () => {
  test("is the token WOOFX3_MESSAGEBUS_TOKEN gives", () => {
    withEnv({ WOOFX3_MESSAGEBUS_TOKEN: "s3cret" });

    expect(loadConfig().nats.token).toBe("s3cret");
  });

  test("keeps a numeric token as text", () => {
    withEnv({ WOOFX3_MESSAGEBUS_TOKEN: "12345" });

    expect(loadConfig().nats.token).toBe("12345");
  });

  test("is unset when nothing sets it", () => {
    delete process.env.WOOFX3_MESSAGEBUS_TOKEN;
    withEnv({});

    expect(loadConfig().nats.token).toBeUndefined();
  });
});

describe("public Twitch app", () => {
  test("is the client id WOOFX3_TWITCH_PUBLIC_CLIENT_ID gives, apart from the confidential app's", () => {
    withEnv({ WOOFX3_TWITCH_PUBLIC_CLIENT_ID: "abc123publicapp", WOOFX3_TWITCH_CLIENT_ID: "confidential" });

    expect(loadConfig().twitchPublicClientId).toBe("abc123publicapp");
  });

  test("is the client id a release package's config carries", () => {
    delete process.env.WOOFX3_TWITCH_PUBLIC_CLIENT_ID;
    withEnv({});

    withConfigFile({ twitchPublicClientId: "abc123publicapp" }, () => {
      expect(loadConfig().twitchPublicClientId).toBe("abc123publicapp");
    });
  });

  test("keeps an all-digit client id as text", () => {
    withEnv({ WOOFX3_TWITCH_PUBLIC_CLIENT_ID: "12345" });

    expect(loadConfig().twitchPublicClientId).toBe("12345");
  });

  test("is null when unset or blank", () => {
    delete process.env.WOOFX3_TWITCH_PUBLIC_CLIENT_ID;
    withEnv({});
    expect(loadConfig().twitchPublicClientId).toBeNull();

    withEnv({ WOOFX3_TWITCH_PUBLIC_CLIENT_ID: " " });
    expect(loadConfig().twitchPublicClientId).toBeNull();
  });

  test("refuses a value that is not a client id", () => {
    withEnv({ WOOFX3_TWITCH_PUBLIC_CLIENT_ID: "abc&client_secret=x" });
    expect(() => loadConfig()).toThrow("WOOFX3_TWITCH_PUBLIC_CLIENT_ID");
  });
});

describe("confidential Twitch app", () => {
  test("is the client id WOOFX3_TWITCH_CLIENT_ID gives", () => {
    withEnv({ WOOFX3_TWITCH_CLIENT_ID: "confidential", WOOFX3_TWITCH_PUBLIC_CLIENT_ID: "abc123publicapp" });

    expect(loadConfig().twitchClientId).toBe("confidential");
  });

  test("is null when unset or blank", () => {
    delete process.env.WOOFX3_TWITCH_CLIENT_ID;
    withEnv({});
    expect(loadConfig().twitchClientId).toBeNull();

    withEnv({ WOOFX3_TWITCH_CLIENT_ID: " " });
    expect(loadConfig().twitchClientId).toBeNull();
  });

  test("refuses a value that is not a client id", () => {
    withEnv({ WOOFX3_TWITCH_CLIENT_ID: "abc def" });
    expect(() => loadConfig()).toThrow("WOOFX3_TWITCH_CLIENT_ID");
  });
});

describe("origin allowlist", () => {
  test("is the list WOOFX3_ALLOWED_ORIGINS gives", () => {
    withEnv({ WOOFX3_ALLOWED_ORIGINS: "http://localhost:*,tauri://localhost" });

    expect(loadConfig().requestGuard.allowedOrigins).toEqual([
      { kind: "anyPort", protocol: "http:", hostname: "localhost" },
      { kind: "exact", origin: "tauri://localhost" },
    ]);
  });

  test("refuses null, which no caller of the api sends", () => {
    withEnv({ WOOFX3_ALLOWED_ORIGINS: "http://localhost:*,null" });

    expect(() => loadConfig()).toThrow('WOOFX3_ALLOWED_ORIGINS: "null" is not allowed');
  });

  test("ignores sceneManager's own list, null and all", () => {
    delete process.env.WOOFX3_ALLOWED_ORIGINS;
    withEnv({ WOOFX3_SCENE_MANAGER_ALLOWED_ORIGINS: "http://localhost:*,null" });

    const { requestGuard } = loadConfig();
    expect(requestGuard.listedOrigins).toBeNull();
    expect(requestGuard.allowedOrigins).not.toContainEqual({ kind: "opaque" });
  });
});

describe("barkloader key", () => {
  for (const value of ["", "CHANGE_ME", "short-key"]) {
    test(`refuses "${value}"`, () => {
      withEnv({ WOOFX3_BARKLOADER_KEY: value });

      expect(() => loadConfig()).toThrow("barkloaderKey (WOOFX3_BARKLOADER_KEY)");
    });
  }
});

describe("db proxy token", () => {
  for (const value of ["", "CHANGE_ME", "short-token"]) {
    test(`refuses "${value}"`, () => {
      withEnv({ WOOFX3_DB_PROXY_TOKEN: value });

      expect(() => loadConfig()).toThrow("dbProxyToken (WOOFX3_DB_PROXY_TOKEN)");
    });
  }

  test("keeps a usable token", () => {
    withEnv({});

    expect(loadConfig().dbProxyToken).toBe(REQUIRED.WOOFX3_DB_PROXY_TOKEN);
  });
});

describe("companion request timeout", () => {
  test("defaults when unset and reads WOOFX3_COMPANION_REQUEST_TIMEOUT_MS when set", () => {
    withEnv({});
    expect(loadConfig().companionRequestTimeoutMs).toBe(DEFAULT_COMPANION_REQUEST_TIMEOUT_MS);
    withEnv({ WOOFX3_COMPANION_REQUEST_TIMEOUT_MS: "7000" });
    expect(loadConfig().companionRequestTimeoutMs).toBe(7_000);
  });

  const valid: [unknown, number][] = [
    [undefined, DEFAULT_COMPANION_REQUEST_TIMEOUT_MS],
    ["", DEFAULT_COMPANION_REQUEST_TIMEOUT_MS],
    ["  ", DEFAULT_COMPANION_REQUEST_TIMEOUT_MS],
    [6_000, 6_000],
    ["4501", 4_501],
  ];
  for (const [value, expected] of valid) {
    test(`${JSON.stringify(value)} resolves to ${expected}`, () => {
      expect(resolveCompanionRequestTimeoutMs(value)).toBe(expected);
    });
  }

  for (const value of ["0", "-5", "1.5", "soon", 0, "250", "4500", 4_500]) {
    test(`${JSON.stringify(value)} stops startup`, () => {
      expect(() => resolveCompanionRequestTimeoutMs(value)).toThrow("WOOFX3_COMPANION_REQUEST_TIMEOUT_MS");
    });
  }
});
