//! Startup pruning of old log files.
//!
//! Every process start writes a fresh `<service>_YYYYMMDD_HHMM.log` (and a
//! trace file next to it), so without pruning a restart loop grows the log
//! directory without bound. Several processes share one directory and prune it
//! concurrently, so a file that vanishes mid-pass is not a failure.

use std::fs;
use std::io;
use std::path::Path;
use std::time::Duration;

use chrono::{DateTime, Local, NaiveDate, NaiveDateTime, NaiveTime};

const SECONDS_PER_DAY: u64 = 24 * 60 * 60;
const LOG_SUFFIX: &str = ".log";
// The file span exporter writes `<service>_YYYYMMDD_HHMM.traces.jsonl`.
const TRACE_JSONL_SUFFIX: &str = ".traces.jsonl";
const DATE_DIGITS: usize = 8;
const TIME_DIGITS: usize = 4;

/// Outcome of one prune pass.
#[derive(Debug, Default)]
pub struct PruneReport {
    pub deleted: usize,
    /// Listing and deletion failures, other than a file already being gone.
    pub errors: Vec<io::Error>,
}

/// Retention window for `days`, or `None` when pruning is disabled (`0`).
pub fn retention_window(days: u64) -> Option<Duration> {
    match days {
        0 => None,
        days => Some(Duration::from_secs(days * SECONDS_PER_DAY)),
    }
}

/// Run one prune pass and report it through `tracing`: one info line when
/// something was deleted, one warning when anything failed. Never fails the caller.
pub fn prune_at_startup(dir: &Path, now: DateTime<Local>, retention_days: u64, keep: &Path) {
    let Some(retention) = retention_window(retention_days) else {
        return;
    };
    let report = prune_logs(dir, now, retention, keep);
    if report.deleted > 0 {
        tracing::info!(deleted = report.deleted, dir = %dir.display(), "pruned old log files");
    }
    if let Some(first) = report.errors.first() {
        tracing::warn!(
            failures = report.errors.len(),
            first_error = %first,
            dir = %dir.display(),
            "failed to prune some log files"
        );
    }
}

/// Delete log files in `dir` whose name time and modified time are both older
/// than `now - retention`. Only regular files named like the shared loggers'
/// output are considered, and `keep` is never touched. Requiring both times to
/// be old protects a long-running process's still-open file and covers the
/// ambiguity of local time in names.
pub fn prune_logs(
    dir: &Path,
    now: DateTime<Local>,
    retention: Duration,
    keep: &Path,
) -> PruneReport {
    prune_with(dir, now, retention, keep, &|path| fs::remove_file(path))
}

fn prune_with(
    dir: &Path,
    now: DateTime<Local>,
    retention: Duration,
    keep: &Path,
    remove: &dyn Fn(&Path) -> io::Result<()>,
) -> PruneReport {
    let mut report = PruneReport::default();
    let Ok(cutoff) = chrono::Duration::from_std(retention).map(|window| now - window) else {
        return report;
    };

    let entries = match fs::read_dir(dir) {
        Ok(entries) => entries,
        Err(error) => {
            report.errors.push(error);
            return report;
        }
    };

    for entry in entries {
        let entry = match entry {
            Ok(entry) => entry,
            Err(error) => {
                report.errors.push(error);
                continue;
            }
        };
        let path = entry.path();
        if path == keep {
            continue;
        }
        // `DirEntry::file_type` does not follow symlinks, so links are skipped.
        match entry.file_type() {
            Ok(kind) if kind.is_file() => {}
            Ok(_) => continue,
            Err(error) => {
                if error.kind() != io::ErrorKind::NotFound {
                    report.errors.push(error);
                }
                continue;
            }
        }
        let Some(name_time) = entry.file_name().to_str().and_then(parse_log_time) else {
            continue;
        };
        if name_time >= cutoff {
            continue;
        }
        let modified = match entry.metadata().and_then(|metadata| metadata.modified()) {
            Ok(modified) => DateTime::<Local>::from(modified),
            Err(error) => {
                if error.kind() != io::ErrorKind::NotFound {
                    report.errors.push(error);
                }
                continue;
            }
        };
        if modified >= cutoff {
            continue;
        }
        match remove(&path) {
            Ok(()) => report.deleted += 1,
            Err(error) if error.kind() == io::ErrorKind::NotFound => {}
            Err(error) => report.errors.push(error),
        }
    }
    report
}

/// Local time encoded in `<service>_YYYYMMDD_HHMM.log` (the service part may end in `_traces`), or `None`
/// for any other name.
fn parse_log_time(name: &str) -> Option<DateTime<Local>> {
    let stem = name
        .strip_suffix(LOG_SUFFIX)
        .or_else(|| name.strip_suffix(TRACE_JSONL_SUFFIX))?;
    let (rest, time_digits) = stem.rsplit_once('_')?;
    let (service, date_digits) = rest.rsplit_once('_')?;
    // A file with no service prefix has no identifiable owner.
    if service.is_empty()
        || !all_digits(date_digits, DATE_DIGITS)
        || !all_digits(time_digits, TIME_DIGITS)
    {
        return None;
    }
    let date = NaiveDate::parse_from_str(date_digits, "%Y%m%d").ok()?;
    let time = NaiveTime::parse_from_str(time_digits, "%H%M").ok()?;
    NaiveDateTime::new(date, time)
        .and_local_timezone(Local)
        .earliest()
}

fn all_digits(text: &str, len: usize) -> bool {
    text.len() == len && text.bytes().all(|byte| byte.is_ascii_digit())
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::FILE_TIMESTAMP_FORMAT;
    use std::fs::File;
    use std::path::PathBuf;
    use std::time::SystemTime;

    const RETENTION: Duration = Duration::from_secs(7 * SECONDS_PER_DAY);

    struct Dir(PathBuf);

    impl Dir {
        fn new(label: &str) -> Dir {
            let path = std::env::temp_dir().join(format!(
                "woofx3-retention-{label}-{}-{}",
                std::process::id(),
                Local::now().timestamp_nanos_opt().unwrap_or_default()
            ));
            fs::create_dir_all(&path).expect("create temp dir");
            Dir(path)
        }

        fn file(&self, name: &str, age: Duration) -> PathBuf {
            let path = self.0.join(name);
            let file = File::create(&path).expect("create file");
            file.set_modified(SystemTime::now() - age)
                .expect("set mtime");
            path
        }
    }

    impl Drop for Dir {
        fn drop(&mut self) {
            let _ = fs::remove_dir_all(&self.0);
        }
    }

    fn days(count: u64) -> Duration {
        Duration::from_secs(count * SECONDS_PER_DAY)
    }

    fn name_for_age(service: &str, age: Duration) -> String {
        let stamp =
            (Local::now() - chrono::Duration::from_std(age).unwrap()).format(FILE_TIMESTAMP_FORMAT);
        format!("{service}_{stamp}.log")
    }

    fn prune(dir: &Dir, keep: &Path) -> PruneReport {
        prune_logs(&dir.0, Local::now(), RETENTION, keep)
    }

    #[test]
    fn test_prune_logs_old_name_and_old_mtime_is_deleted() {
        let dir = Dir::new("old");
        let path = dir.file(&name_for_age("svc", days(30)), days(30));
        let report = prune(&dir, Path::new("none"));
        assert_eq!(report.deleted, 1);
        assert!(report.errors.is_empty());
        assert!(!path.exists());
    }

    #[test]
    fn test_prune_logs_old_name_and_fresh_mtime_is_kept() {
        let dir = Dir::new("fresh-mtime");
        let path = dir.file(&name_for_age("svc", days(30)), Duration::ZERO);
        assert_eq!(prune(&dir, Path::new("none")).deleted, 0);
        assert!(path.exists());
    }

    #[test]
    fn test_prune_logs_fresh_name_and_old_mtime_is_kept() {
        let dir = Dir::new("fresh-name");
        let path = dir.file(&name_for_age("svc", Duration::ZERO), days(30));
        assert_eq!(prune(&dir, Path::new("none")).deleted, 0);
        assert!(path.exists());
    }

    #[test]
    fn test_prune_logs_non_matching_names_are_kept() {
        let dir = Dir::new("names");
        let kept: Vec<PathBuf> = [
            "startup-error.log",
            "notes.txt",
            "other.log",
            "svc_2020010_1200.log",
            "svc_20200101_120.log",
            "svc_2020010a_1200.log",
            "_20200101_1200.log",
            "svc_20201301_1200.log",
        ]
        .iter()
        .map(|name| dir.file(name, days(400)))
        .collect();
        assert_eq!(prune(&dir, Path::new("none")).deleted, 0);
        assert!(kept.iter().all(|path| path.exists()));
    }

    #[test]
    fn test_prune_logs_trace_files_are_treated_like_logs() {
        let dir = Dir::new("traces");
        let traces_log = dir.file("svc_traces_20200101_1200.log", days(400));
        let traces_jsonl = dir.file("svc_20200101_1200.traces.jsonl", days(400));
        let report = prune(&dir, Path::new("none"));
        assert_eq!(report.deleted, 2);
        assert!(!traces_log.exists());
        assert!(!traces_jsonl.exists());
    }

    #[test]
    fn test_prune_logs_keep_path_is_kept() {
        let dir = Dir::new("keep");
        let keep = dir.file("svc_20200101_1200.log", days(400));
        let other = dir.file("svc_20200101_1201.log", days(400));
        assert_eq!(prune(&dir, &keep).deleted, 1);
        assert!(keep.exists());
        assert!(!other.exists());
    }

    #[test]
    fn test_prune_logs_directory_with_matching_name_is_kept() {
        let dir = Dir::new("subdir");
        let sub = dir.0.join("svc_20200101_1200.log");
        fs::create_dir(&sub).expect("mkdir");
        assert_eq!(prune(&dir, Path::new("none")).deleted, 0);
        assert!(sub.is_dir());
    }

    #[cfg(unix)]
    #[test]
    fn test_prune_logs_symlink_with_matching_name_is_kept() {
        let dir = Dir::new("symlink");
        let target = dir.file("target.txt", days(400));
        let link = dir.0.join("svc_20200101_1200.log");
        std::os::unix::fs::symlink(&target, &link).expect("symlink");
        assert_eq!(prune(&dir, Path::new("none")).deleted, 0);
        assert!(link.symlink_metadata().is_ok());
    }

    #[test]
    fn test_prune_at_startup_zero_days_deletes_nothing() {
        let dir = Dir::new("disabled");
        let path = dir.file("svc_20200101_1200.log", days(400));
        prune_at_startup(&dir.0, Local::now(), 0, Path::new("none"));
        assert!(path.exists());
    }

    #[test]
    fn test_prune_at_startup_positive_days_deletes_old_files() {
        let dir = Dir::new("enabled");
        let path = dir.file("svc_20200101_1200.log", days(400));
        prune_at_startup(&dir.0, Local::now(), 7, Path::new("none"));
        assert!(!path.exists());
    }

    #[test]
    fn test_prune_logs_file_removed_before_deletion_is_not_an_error() {
        let dir = Dir::new("race");
        let path = dir.file("svc_20200101_1200.log", days(400));
        let report = prune_with(
            &dir.0,
            Local::now(),
            RETENTION,
            Path::new("none"),
            &|target| {
                fs::remove_file(target)?;
                fs::remove_file(target)
            },
        );
        assert!(report.errors.is_empty());
        assert!(!path.exists());
    }

    #[test]
    fn test_prune_logs_other_removal_errors_are_reported() {
        let dir = Dir::new("denied");
        let path = dir.file("svc_20200101_1200.log", days(400));
        let report = prune_with(&dir.0, Local::now(), RETENTION, Path::new("none"), &|_| {
            Err(io::Error::from(io::ErrorKind::PermissionDenied))
        });
        assert_eq!(report.deleted, 0);
        assert_eq!(report.errors.len(), 1);
        assert!(path.exists());
    }

    #[test]
    fn test_prune_logs_missing_directory_is_reported_not_fatal() {
        let dir = Dir::new("missing");
        let report = prune_logs(
            &dir.0.join("nope"),
            Local::now(),
            RETENTION,
            Path::new("none"),
        );
        assert_eq!(report.errors.len(), 1);
    }

    #[test]
    fn test_retention_window_zero_disables_pruning() {
        assert_eq!(retention_window(0), None);
        assert_eq!(retention_window(2), Some(days(2)));
    }
}
