import fs from "node:fs";
import path from "node:path";

/** Matches the names made by naming.ts: `<service>_YYYYMMDD_HHMM.log` and `<service>_traces_YYYYMMDD_HHMM.log`. */
const LOG_FILE_NAME = /^(.+)_(traces_)?(\d{8})_(\d{4})\.log$/;

const MS_PER_DAY = 24 * 60 * 60 * 1000;

export type PruneOptions = {
  dir: string;
  now: Date;
  /** 0 disables pruning. */
  retentionDays: number;
  /** The file this process just created; never deleted. */
  keep: string;
};

export type PruneResult = {
  deleted: number;
  errors: Error[];
};

function isMissing(error: unknown): boolean {
  return (error as NodeJS.ErrnoException).code === "ENOENT";
}

function toError(error: unknown): Error {
  return error instanceof Error ? error : new Error(String(error));
}

/** Local time, because naming.ts writes the stamp in local time. */
function parseNameTime(datePart: string, timePart: string): number {
  return new Date(
    Number(datePart.slice(0, 4)),
    Number(datePart.slice(4, 6)) - 1,
    Number(datePart.slice(6, 8)),
    Number(timePart.slice(0, 2)),
    Number(timePart.slice(2, 4))
  ).getTime();
}

/**
 * Deletes log and trace files in `dir` whose name time and mtime are both past the retention window.
 * Requiring both protects a long-running process's still-open file and covers local-time ambiguity.
 * Other processes prune the same directory, so a file already gone is not an error.
 */
export function pruneLogs({ dir, now, retentionDays, keep }: PruneOptions): PruneResult {
  const result: PruneResult = { deleted: 0, errors: [] };
  if (retentionDays === 0) {
    return result;
  }
  const cutoff = now.getTime() - retentionDays * MS_PER_DAY;

  let entries: fs.Dirent[];
  try {
    entries = fs.readdirSync(dir, { withFileTypes: true });
  } catch (error) {
    if (!isMissing(error)) {
      result.errors.push(toError(error));
    }
    return result;
  }

  for (const entry of entries) {
    const match = LOG_FILE_NAME.exec(entry.name);
    if (!(match && entry.isFile())) {
      continue;
    }
    const filePath = path.join(dir, entry.name);
    if (filePath === keep || parseNameTime(match[3], match[4]) >= cutoff) {
      continue;
    }
    try {
      if (fs.statSync(filePath).mtimeMs >= cutoff) {
        continue;
      }
      fs.unlinkSync(filePath);
      result.deleted += 1;
    } catch (error) {
      if (!isMissing(error)) {
        result.errors.push(toError(error));
      }
    }
  }
  return result;
}
