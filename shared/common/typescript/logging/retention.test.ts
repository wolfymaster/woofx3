import { afterEach, beforeEach, describe, expect, spyOn, test } from "bun:test";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { resolveConfig } from "./logger";
import { pruneLogs } from "./retention";

const DAY_MS = 24 * 60 * 60 * 1000;
const NOW = new Date(2026, 5, 20, 12, 0);

let dir = "";

beforeEach(() => {
  dir = fs.mkdtempSync(path.join(os.tmpdir(), "retention-"));
});

afterEach(() => {
  fs.rmSync(dir, { recursive: true, force: true });
});

function write(name: string, mtime: Date): string {
  const file = path.join(dir, name);
  fs.writeFileSync(file, "x");
  fs.utimesSync(file, mtime, mtime);
  return file;
}

const OLD = new Date(NOW.getTime() - 30 * DAY_MS);
const FRESH = new Date(NOW.getTime() - 1 * DAY_MS);
const OLD_NAME = "api_20260501_0900.log";
const FRESH_NAME = "api_20260619_0900.log";

function prune(overrides: { retentionDays?: number; keep?: string } = {}) {
  return pruneLogs({ dir, now: NOW, retentionDays: 7, keep: "", ...overrides });
}

describe("pruneLogs", () => {
  test("old name and old mtime is deleted", () => {
    const file = write(OLD_NAME, OLD);
    expect(prune()).toEqual({ deleted: 1, errors: [] });
    expect(fs.existsSync(file)).toBe(false);
  });

  test.each([
    ["old name, fresh mtime", OLD_NAME, FRESH],
    ["fresh name, old mtime", FRESH_NAME, OLD],
  ])("%s is kept", (_label, name, mtime) => {
    const file = write(name, mtime);
    expect(prune().deleted).toBe(0);
    expect(fs.existsSync(file)).toBe(true);
  });

  test("names that do not match are left alone", () => {
    const files = ["startup-error.log", "notes.txt", "other.log"].map((name) => write(name, OLD));
    expect(prune().deleted).toBe(0);
    for (const file of files) {
      expect(fs.existsSync(file)).toBe(true);
    }
  });

  test("trace files are pruned like logs", () => {
    const old = write("api_traces_20260501_0900.log", OLD);
    const fresh = write("api_traces_20260619_0900.log", FRESH);
    expect(prune().deleted).toBe(1);
    expect(fs.existsSync(old)).toBe(false);
    expect(fs.existsSync(fresh)).toBe(true);
  });

  test("the keep file survives", () => {
    const file = write(OLD_NAME, OLD);
    expect(prune({ keep: file }).deleted).toBe(0);
    expect(fs.existsSync(file)).toBe(true);
  });

  test("a directory with a matching name is kept", () => {
    const sub = path.join(dir, OLD_NAME);
    fs.mkdirSync(sub);
    fs.utimesSync(sub, OLD, OLD);
    expect(prune()).toEqual({ deleted: 0, errors: [] });
    expect(fs.existsSync(sub)).toBe(true);
  });

  test("a symlink with a matching name is kept", () => {
    const target = write("target.txt", OLD);
    const link = path.join(dir, OLD_NAME);
    fs.symlinkSync(target, link);
    expect(prune().deleted).toBe(0);
    expect(fs.existsSync(target)).toBe(true);
    expect(fs.lstatSync(link).isSymbolicLink()).toBe(true);
  });

  test("retention 0 deletes nothing", () => {
    const file = write(OLD_NAME, OLD);
    expect(prune({ retentionDays: 0 })).toEqual({ deleted: 0, errors: [] });
    expect(fs.existsSync(file)).toBe(true);
  });

  test("a missing directory is not an error", () => {
    fs.rmSync(dir, { recursive: true });
    expect(prune()).toEqual({ deleted: 0, errors: [] });
  });

  test("a file vanishing between listing and delete is not an error", () => {
    const file = write(OLD_NAME, OLD);
    const realUnlink = fs.unlinkSync;
    const spy = spyOn(fs, "unlinkSync").mockImplementation((p) => {
      fs.rmSync(file, { force: true });
      realUnlink(p);
    });
    try {
      expect(prune()).toEqual({ deleted: 0, errors: [] });
    } finally {
      spy.mockRestore();
    }
  });

  test("a delete failure is collected, not thrown", () => {
    write(OLD_NAME, OLD);
    fs.chmodSync(dir, 0o500);
    try {
      const result = prune();
      if (process.getuid?.() !== 0) {
        expect(result.deleted).toBe(0);
        expect(result.errors).toHaveLength(1);
      }
    } finally {
      fs.chmodSync(dir, 0o700);
    }
  });
});

describe("WOOFX3_LOG_RETENTION_DAYS", () => {
  const saved = process.env.WOOFX3_LOG_RETENTION_DAYS;
  afterEach(() => {
    if (saved === undefined) {
      delete process.env.WOOFX3_LOG_RETENTION_DAYS;
    } else {
      process.env.WOOFX3_LOG_RETENTION_DAYS = saved;
    }
  });

  test.each([
    [undefined, 7],
    ["0", 0],
    ["30", 30],
  ])("%p resolves to %p", (value, expected) => {
    if (value === undefined) {
      delete process.env.WOOFX3_LOG_RETENTION_DAYS;
    } else {
      process.env.WOOFX3_LOG_RETENTION_DAYS = value;
    }
    expect(resolveConfig().logRetentionDays).toBe(expected);
  });

  test.each(["-1", "abc", "1.5"])("%p is a config error naming the key", (value) => {
    process.env.WOOFX3_LOG_RETENTION_DAYS = value;
    expect(() => resolveConfig()).toThrow("WOOFX3_LOG_RETENTION_DAYS");
  });
});
