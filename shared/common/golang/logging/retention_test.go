package logging

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testRetention = 7 * hoursPerDay * time.Hour

func testNow() time.Time {
	return time.Date(2026, 6, 20, 12, 0, 0, 0, time.Local)
}

func nameFor(service string, at time.Time) string {
	return service + "_" + at.Format("20060102_1504") + ".log"
}

func writeAged(t *testing.T, dir, name string, mtime time.Time) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	return path
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func TestPruneLogs(t *testing.T) {
	now := testNow()
	old := now.Add(-testRetention - 48*time.Hour)
	fresh := now.Add(-time.Hour)

	tests := []struct {
		name        string
		file        string
		mtime       time.Time
		wantDeleted bool
	}{
		{"old name old mtime", nameFor("svc", old), old, true},
		{"old name fresh mtime", nameFor("svc", old), fresh, false},
		{"fresh name old mtime", nameFor("svc", fresh), old, false},
		{"old trace file", "svc_traces_" + old.Format("20060102_1504") + ".log", old, true},
		{"fresh trace file", "svc_traces_" + fresh.Format("20060102_1504") + ".log", old, false},
		{"startup-error.log", "startup-error.log", old, false},
		{"notes.txt", "notes.txt", old, false},
		{"other.log", "other.log", old, false},
		{"impossible date", "svc_99999999_9999.log", old, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := writeAged(t, dir, tt.file, tt.mtime)
			result, err := pruneLogs(dir, now, testRetention, "")
			if err != nil {
				t.Fatal(err)
			}
			if exists(path) == tt.wantDeleted {
				t.Fatalf("deleted=%v, want %v", !exists(path), tt.wantDeleted)
			}
			if (result.Deleted == 1) != tt.wantDeleted {
				t.Fatalf("Deleted = %d, want deleted=%v", result.Deleted, tt.wantDeleted)
			}
		})
	}
}

func TestPruneLogsKeepsOwnFileAndDirectories(t *testing.T) {
	now := testNow()
	old := now.Add(-testRetention - 48*time.Hour)
	dir := t.TempDir()

	own := writeAged(t, dir, nameFor("svc", old), old)
	subdir := filepath.Join(dir, nameFor("dir", old))
	if err := os.Mkdir(subdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(subdir, old, old); err != nil {
		t.Fatal(err)
	}
	target := writeAged(t, t.TempDir(), "target.txt", old)
	link := filepath.Join(dir, nameFor("link", old))
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	result, err := pruneLogs(dir, now, testRetention, own)
	if err != nil {
		t.Fatal(err)
	}
	if result.Deleted != 0 {
		t.Fatalf("Deleted = %d, want 0", result.Deleted)
	}
	for _, path := range []string{own, subdir, link, target} {
		if !exists(path) {
			t.Errorf("%s was removed", path)
		}
	}
}

func TestPruneEntriesFileRemovedAfterListing(t *testing.T) {
	now := testNow()
	old := now.Add(-testRetention - 48*time.Hour)
	dir := t.TempDir()
	path := writeAged(t, dir, nameFor("svc", old), old)

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	result, err := pruneEntries(dir, entries, now, testRetention, "")
	if err != nil {
		t.Fatalf("race with another pruner is not an error: %v", err)
	}
	if result.Failed != 0 {
		t.Fatalf("Failed = %d, want 0", result.Failed)
	}
}

func TestPruneLogsMissingDirectory(t *testing.T) {
	result, err := pruneLogs(filepath.Join(t.TempDir(), "absent"), testNow(), testRetention, "")
	if err == nil || result.Failed != 1 {
		t.Fatalf("got result %+v, err %v; want one failure", result, err)
	}
}

func TestResolveLogRetention(t *testing.T) {
	tests := []struct {
		name    string
		value   string
		want    time.Duration
		wantErr bool
	}{
		{"unset", "", DefaultLogRetentionDays * hoursPerDay * time.Hour, false},
		{"days", "3", 3 * hoursPerDay * time.Hour, false},
		{"zero disables", "0", 0, false},
		{"negative", "-1", 0, true},
		{"non-numeric", "week", 0, true},
		{"fractional", "1.5", 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(envLogRetentionDays, tt.value)
			got, err := resolveLogRetention()
			if tt.wantErr {
				if err == nil || !strings.Contains(err.Error(), "WOOFX3_LOG_RETENTION_DAYS") {
					t.Fatalf("err = %v, want one naming the key", err)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("got %v, %v; want %v", got, err, tt.want)
			}
		})
	}
}

func TestResolveConfigRejectsInvalidRetention(t *testing.T) {
	t.Setenv(envLogRetentionDays, "-3")
	_, err := resolveConfig(Config{ServiceName: "svc"})
	if err == nil || !strings.Contains(err.Error(), "WOOFX3_LOG_RETENTION_DAYS") {
		t.Fatalf("err = %v, want one naming the key", err)
	}
}

func TestFileLineTransportBuildPrunes(t *testing.T) {
	old := time.Now().Add(-testRetention - 48*time.Hour)

	tests := []struct {
		name      string
		retention time.Duration
		wantGone  bool
	}{
		{"enabled", testRetention, true},
		{"zero disables pruning", 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			stale := writeAged(t, dir, nameFor("svc", old), old)
			resolved := resolvedConfig{
				ServiceName:         "svc",
				LogDirectory:        dir,
				LogRetention:        tt.retention,
				EnableFileTransport: true,
				RedactKeys:          map[string]struct{}{},
			}
			_, closer, err := NewFileLineTransport().Build(resolved, &slog.LevelVar{})
			if err != nil {
				t.Fatal(err)
			}
			defer closer.Close()
			if exists(stale) == tt.wantGone {
				t.Fatalf("stale file removed=%v, want %v", !exists(stale), tt.wantGone)
			}
			own := filepath.Join(dir, makeLogFileName("svc", time.Now()))
			if !exists(own) {
				t.Fatal("this process's own log file is missing")
			}
		})
	}
}
