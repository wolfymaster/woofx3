package logging

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultLogRetentionDays is how long a log file is kept when
	// WOOFX3_LOG_RETENTION_DAYS is unset. 0 disables pruning.
	DefaultLogRetentionDays = 7

	envLogRetentionDays = "WOOFX3_LOG_RETENTION_DAYS"
	hoursPerDay         = 24
)

// logFileName matches <service>_YYYYMMDD_HHMM.log and
// <service>_traces_YYYYMMDD_HHMM.log; the TypeScript and Rust loggers prune
// the same names.
var logFileName = regexp.MustCompile(`^(.+)_(traces_)?(\d{8})_(\d{4})\.log$`)

// PruneResult counts what one prune pass did. Failed counts files that could
// not be examined or removed.
type PruneResult struct {
	Deleted int
	Failed  int
}

// resolveLogRetention reads WOOFX3_LOG_RETENTION_DAYS. A set but unusable
// value is an error: silently keeping or deleting logs for a window nobody
// chose is worse than refusing to start.
func resolveLogRetention() (time.Duration, error) {
	raw := strings.TrimSpace(os.Getenv(envLogRetentionDays))
	if raw == "" {
		return DefaultLogRetentionDays * hoursPerDay * time.Hour, nil
	}
	days, err := strconv.Atoi(raw)
	if err != nil || days < 0 {
		return 0, fmt.Errorf("invalid %s: must be a non-negative integer, got %q", envLogRetentionDays, raw)
	}
	return time.Duration(days) * hoursPerDay * time.Hour, nil
}

// pruneLogs deletes log files in dir whose name time and modification time
// are both older than now-retention. The mtime check protects the open file of
// a long-running process and covers the local-time reading of names. keep is
// never deleted. Other processes prune the same directory, so files that
// vanish are not failures. The returned error is the first one met.
func pruneLogs(dir string, now time.Time, retention time.Duration, keep string) (PruneResult, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return PruneResult{Failed: 1}, fmt.Errorf("list log directory: %w", err)
	}
	return pruneEntries(dir, entries, now, retention, keep)
}

func pruneEntries(dir string, entries []fs.DirEntry, now time.Time, retention time.Duration, keep string) (PruneResult, error) {
	cutoff := now.Add(-retention)
	var result PruneResult
	var first error
	fail := func(err error) {
		result.Failed++
		if first == nil {
			first = err
		}
	}

	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		match := logFileName.FindStringSubmatch(entry.Name())
		if match == nil {
			continue
		}
		named, err := time.ParseInLocation("20060102 1504", match[3]+" "+match[4], time.Local)
		if err != nil || !named.Before(cutoff) {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		if path == keep {
			continue
		}
		info, err := entry.Info()
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			fail(fmt.Errorf("stat %s: %w", path, err))
			continue
		}
		if !info.ModTime().Before(cutoff) {
			continue
		}
		err = os.Remove(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			fail(fmt.Errorf("remove %s: %w", path, err))
			continue
		}
		result.Deleted++
	}
	return result, first
}
