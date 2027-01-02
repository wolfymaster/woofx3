import { afterEach, beforeEach, describe, expect, it } from "bun:test";
import {
  chmodSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  rmSync,
  statSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import {
  assertRegistrationExposure,
  type RegistrationMode,
  readOrCreateTokenFile,
  resolveRegistrationPolicy,
} from "../src/registration";

let dir: string;

beforeEach(() => {
  dir = mkdtempSync(join(tmpdir(), "woofx3-registration-"));
});

afterEach(() => {
  rmSync(dir, { recursive: true, force: true });
});

describe("resolveRegistrationPolicy with no mode set", () => {
  it("is first (trust on first use) without a token, never open", () => {
    expect(resolveRegistrationPolicy({})).toEqual({ mode: "first", token: null });
    expect(resolveRegistrationPolicy({ token: "  ", mode: "" })).toEqual({ mode: "first", token: null });
  });

  it("requires the token when one is set, as managed engines are", () => {
    expect(resolveRegistrationPolicy({ token: "managed-token" })).toEqual({ mode: "token", token: "managed-token" });
  });

  it("requires the token from a token file", () => {
    const path = join(dir, "registration-token");
    writeFileSync(path, "from-file\n");

    expect(resolveRegistrationPolicy({ tokenFile: path })).toEqual({ mode: "token", token: null, tokenFile: path });
  });
});

describe("the default token file", () => {
  const dataDirBefore = process.env.WOOFX3_DATA_DIR;
  let defaultFile: string;

  beforeEach(() => {
    process.env.WOOFX3_DATA_DIR = dir;
    defaultFile = join(dir, "data", "secrets", "registration-token");
  });

  afterEach(() => {
    if (dataDirBefore === undefined) {
      delete process.env.WOOFX3_DATA_DIR;
    } else {
      process.env.WOOFX3_DATA_DIR = dataDirBefore;
    }
  });

  type Source = "env" | "file" | "neither";
  type Expected = { mode: RegistrationMode; source: "env" | "file" | "default" | "none" } | { error: string };
  const open = { error: "WOOFX3_REGISTRATION_MODE=open" };
  const needsToken = { error: "needs WOOFX3_REGISTRATION_TOKEN" };
  const configured: [Source, RegistrationMode | undefined, Expected][] = [
    ["env", undefined, { mode: "token", source: "env" }],
    ["env", "first", { mode: "first", source: "env" }],
    ["env", "token", { mode: "token", source: "env" }],
    ["env", "open", open],
    ["file", undefined, { mode: "token", source: "file" }],
    ["file", "first", { mode: "first", source: "file" }],
    ["file", "token", { mode: "token", source: "file" }],
    ["file", "open", open],
  ];
  const unconfiguredElsewhere: typeof configured = [
    ["neither", undefined, { mode: "first", source: "none" }],
    ["neither", "first", { mode: "first", source: "none" }],
    ["neither", "token", needsToken],
    ["neither", "open", { mode: "open", source: "none" }],
  ];
  const unconfiguredSelf: typeof configured = [
    ["neither", undefined, { mode: "first", source: "default" }],
    ["neither", "first", { mode: "first", source: "default" }],
    ["neither", "token", { mode: "token", source: "default" }],
    ["neither", "open", { mode: "open", source: "none" }],
  ];
  const cases = ([null, "managed", "local", "self"] as const).flatMap((hosting) =>
    [...configured, ...(hosting === "self" ? unconfiguredSelf : unconfiguredElsewhere)].map(
      ([source, mode, expected]) => ({ hosting, source, mode, expected })
    )
  );

  for (const { hosting, source, mode, expected } of cases) {
    it(`hosting ${hosting}, token from ${source}, mode ${mode ?? "unset"}`, () => {
      const chosenFile = join(dir, "chosen");
      const resolvePolicy = () =>
        resolveRegistrationPolicy({
          hosting,
          mode,
          token: source === "env" ? "from-env" : undefined,
          tokenFile: source === "file" ? chosenFile : undefined,
        });

      if ("error" in expected) {
        expect(resolvePolicy).toThrow(expected.error);
        expect(existsSync(defaultFile)).toBe(false);
        return;
      }
      const tokenFile = { env: undefined, file: chosenFile, default: defaultFile, none: undefined }[expected.source];
      expect(resolvePolicy()).toEqual({
        mode: expected.mode,
        token: expected.source === "env" ? "from-env" : null,
        ...(tokenFile !== undefined ? { tokenFile } : {}),
      });
      expect(existsSync(defaultFile)).toBe(expected.source === "default");
    });
  }

  it("is 43 base64url characters and a newline, and survives a restart", () => {
    resolveRegistrationPolicy({ hosting: "self" });
    const written = readFileSync(defaultFile, "utf8");

    resolveRegistrationPolicy({ hosting: "self" });

    expect(written).toMatch(/^[A-Za-z0-9_-]{43}\n$/);
    expect(readFileSync(defaultFile, "utf8")).toBe(written);
  });
});

describe("a default token file that cannot be used", () => {
  const dataDirBefore = process.env.WOOFX3_DATA_DIR;
  let defaultFile: string;

  beforeEach(() => {
    process.env.WOOFX3_DATA_DIR = dir;
    defaultFile = join(dir, "data", "secrets", "registration-token");
  });

  afterEach(() => {
    if (dataDirBefore === undefined) {
      delete process.env.WOOFX3_DATA_DIR;
    } else {
      process.env.WOOFX3_DATA_DIR = dataDirBefore;
    }
  });

  // A file where a directory belongs, and a directory where the file belongs, fail for root too.
  const broken: { name: string; breakPath: (path: string) => void; skip?: boolean }[] = [
    { name: "its directory cannot be made", breakPath: () => writeFileSync(join(dir, "data"), "") },
    { name: "it cannot be read", breakPath: (path) => mkdirSync(path, { recursive: true }) },
    {
      name: "it is empty",
      breakPath: (path) => {
        mkdirSync(dirname(path), { recursive: true });
        writeFileSync(path, "");
      },
    },
    {
      name: "its directory is read-only",
      breakPath: (path) => {
        mkdirSync(dirname(path), { recursive: true });
        chmodSync(dirname(path), 0o500);
      },
      skip: process.platform === "win32" || process.getuid?.() === 0,
    },
  ];

  for (const { name, breakPath, skip } of broken) {
    for (const mode of [undefined, "first"] as const) {
      it.skipIf(skip === true)(`starts with no token in mode ${mode ?? "unset"} when ${name}`, () => {
        breakPath(defaultFile);

        expect(resolveRegistrationPolicy({ hosting: "self", mode })).toEqual({
          mode: "first",
          token: null,
          unusableTokenFile: { path: defaultFile, reason: expect.any(String) },
        });
      });
    }

    it.skipIf(skip === true)(`stops startup in token mode when ${name}`, () => {
      breakPath(defaultFile);

      expect(() => resolveRegistrationPolicy({ hosting: "self", mode: "token" })).toThrow();
    });

    it.skipIf(skip === true)(`stops startup when the file is configured and ${name}`, () => {
      breakPath(defaultFile);

      expect(() => resolveRegistrationPolicy({ hosting: "self", tokenFile: defaultFile })).toThrow();
    });
  }
});

describe("assertRegistrationExposure", () => {
  it("refuses open registration on an engine reachable beyond loopback", () => {
    expect(() => assertRegistrationExposure({ mode: "open", token: null }, "network")).toThrow(
      "WOOFX3_REGISTRATION_MODE=open"
    );
  });

  it("allows open registration on a loopback-only engine", () => {
    expect(() => assertRegistrationExposure({ mode: "open", token: null }, "loopback")).not.toThrow();
  });

  it("allows first and token modes anywhere", () => {
    expect(() => assertRegistrationExposure({ mode: "first", token: null }, "network")).not.toThrow();
    expect(() => assertRegistrationExposure({ mode: "token", token: "t" }, "network")).not.toThrow();
  });
});

describe("resolveRegistrationPolicy with a mode set", () => {
  it("accepts each mode, case-insensitively", () => {
    expect(resolveRegistrationPolicy({ mode: "OPEN" })).toEqual({ mode: "open", token: null });
    expect(resolveRegistrationPolicy({ mode: "token", token: "t" })).toEqual({ mode: "token", token: "t" });
    expect(resolveRegistrationPolicy({ mode: "first" })).toEqual({ mode: "first", token: null });
    expect(resolveRegistrationPolicy({ mode: "first", token: "t" })).toEqual({ mode: "first", token: "t" });
  });

  it("refuses an unknown mode", () => {
    expect(() => resolveRegistrationPolicy({ mode: "closed" })).toThrow("WOOFX3_REGISTRATION_MODE");
  });

  it("refuses token mode without a token", () => {
    expect(() => resolveRegistrationPolicy({ mode: "token" })).toThrow("needs WOOFX3_REGISTRATION_TOKEN");
  });

  it("refuses open mode with a token", () => {
    expect(() => resolveRegistrationPolicy({ mode: "open", token: "t" })).toThrow("WOOFX3_REGISTRATION_MODE=open");
  });

  it("refuses a token and a token file together", () => {
    expect(() => resolveRegistrationPolicy({ token: "t", tokenFile: join(dir, "f") })).toThrow("not both");
  });
});

describe("readOrCreateTokenFile", () => {
  it("generates a strong token, owner-only, when the file is missing", () => {
    const path = join(dir, "nested", "registration-token");

    const token = readOrCreateTokenFile(path);

    expect(token).toMatch(/^[A-Za-z0-9_-]{43}$/);
    expect(readFileSync(path, "utf8").trim()).toBe(token);
    if (process.platform !== "win32") {
      expect(statSync(path).mode & 0o777).toBe(0o600);
    }
    expect(readdirSync(join(dir, "nested"))).toEqual(["registration-token"]);
  });

  it("reads the same token back on the next start", () => {
    const path = join(dir, "registration-token");

    expect(readOrCreateTokenFile(path)).toBe(readOrCreateTokenFile(path));
  });

  it("keeps a file that already exists", () => {
    const path = join(dir, "registration-token");
    writeFileSync(path, "  chosen-by-the-shell \n");

    expect(readOrCreateTokenFile(path)).toBe("chosen-by-the-shell");
    expect(readFileSync(path, "utf8")).toBe("  chosen-by-the-shell \n");
  });

  it("refuses an empty file rather than accept an empty token", () => {
    const path = join(dir, "registration-token");
    writeFileSync(path, "\n");

    expect(() => readOrCreateTokenFile(path)).toThrow("is empty");
  });

  it("generates a different token for each new file", () => {
    expect(readOrCreateTokenFile(join(dir, "a"))).not.toBe(readOrCreateTokenFile(join(dir, "b")));
  });
});
