//! Shared logging and tracing initialization for woofx3 Rust services.
//!
//! One call to [`init`] installs the global `tracing` subscriber with, in order:
//! a pretty console layer, a rolling file layer under `logs/`, and - when the
//! shared `WOOFX3_OTEL_*` configuration asks for it - OpenTelemetry layers that
//! export logs and spans over OTLP.
//!
//! With no configuration at all the behaviour is console plus file logging and
//! no tracing, so a service that never sees a collector pays nothing for this.

mod file_exporter;
pub mod metric_buckets;
pub mod propagation;
pub mod retention;

const LOGS_PATH: &str = "/v1/logs";
const TRACES_PATH: &str = "/v1/traces";
const METRICS_PATH: &str = "/v1/metrics";

use std::collections::HashMap;
use std::io::IsTerminal;
use std::path::{Path, PathBuf};
use std::time::Duration;

use chrono::Local;
use opentelemetry::trace::TracerProvider as _;
use opentelemetry::KeyValue;
use opentelemetry_appender_tracing::layer::OpenTelemetryTracingBridge;
use opentelemetry_otlp::{WithExportConfig, WithHttpConfig};
use opentelemetry_sdk::logs::SdkLoggerProvider;
use opentelemetry_sdk::metrics::{PeriodicReader, SdkMeterProvider};
use opentelemetry_sdk::propagation::TraceContextPropagator;
use opentelemetry_sdk::trace::{Sampler, SdkTracerProvider};
use opentelemetry_sdk::Resource;
use thiserror::Error;
use tracing_appender::non_blocking::WorkerGuard;
use tracing_subscriber::filter::filter_fn;
use tracing_subscriber::layer::SubscriberExt;
use tracing_subscriber::util::SubscriberInitExt;
use tracing_subscriber::{EnvFilter, Layer};
use woofx3_runtime::{Config, ConfigError, OtelConfig};

pub use file_exporter::FileSpanExporter;

const DEFAULT_LOG_DIRECTORY: &str = "logs";
const DEFAULT_LOG_LEVEL: &str = "info";
const LOG_DIRECTORY_ENV: &str = "WOOFX3_LOG_DIR";
const LOG_LEVEL_ENV: &str = "WOOFX3_LOG_LEVEL";
const RUST_LOG_ENV: &str = "RUST_LOG";
const LOG_RETENTION_DAYS_ENV: &str = "WOOFX3_LOG_RETENTION_DAYS";
/// Days of log files kept when `WOOFX3_LOG_RETENTION_DAYS` is unset.
pub const DEFAULT_LOG_RETENTION_DAYS: u64 = 7;
const SERVICE_VERSION_KEY: &str = "service.version";
const FILE_TIMESTAMP_FORMAT: &str = "%Y%m%d_%H%M";

/// The OpenTelemetry exporters emit their own diagnostics through `tracing`.
/// Feeding those back into the OTLP log bridge would loop, so the bridge skips them.
const OTEL_INTERNAL_TARGET_PREFIX: &str = "opentelemetry";

#[derive(Debug, Error)]
pub enum LoggingError {
    #[error("invalid OpenTelemetry configuration: {0}")]
    Config(#[from] ConfigError),
    #[error("failed to create log directory `{path}`: {source}")]
    LogDirectory {
        path: String,
        #[source]
        source: std::io::Error,
    },
    #[error("failed to open trace file `{path}`: {source}")]
    TraceFile {
        path: String,
        #[source]
        source: std::io::Error,
    },
    #[error("invalid {key} `{value}`: expected a whole number of days, 0 or more")]
    LogRetention { key: &'static str, value: String },
    #[error("invalid log filter `{directive}`: {source}")]
    LogFilter {
        directive: String,
        #[source]
        source: tracing_subscriber::filter::ParseError,
    },
    #[error("failed to build OTLP exporter: {0}")]
    Exporter(#[from] opentelemetry_otlp::ExporterBuildError),
    #[error("a global tracing subscriber is already installed: {0}")]
    AlreadyInitialized(#[from] tracing_subscriber::util::TryInitError),
}

/// Keeps the logging pipeline alive. Dropping it flushes the file writer and
/// shuts the OpenTelemetry providers down, so hold it for the process lifetime.
#[must_use = "logging shuts down when this guard is dropped"]
pub struct LoggingGuard {
    _file_writer: WorkerGuard,
    tracer_provider: Option<SdkTracerProvider>,
    logger_provider: Option<SdkLoggerProvider>,
    meter_provider: Option<SdkMeterProvider>,
}

impl LoggingGuard {
    /// Flush every buffered telemetry pipeline without tearing them down.
    pub fn flush(&self) {
        if let Some(provider) = &self.tracer_provider {
            let _ = provider.force_flush();
        }
        if let Some(provider) = &self.logger_provider {
            let _ = provider.force_flush();
        }
        if let Some(provider) = &self.meter_provider {
            let _ = provider.force_flush();
        }
    }
}

impl Drop for LoggingGuard {
    fn drop(&mut self) {
        if let Some(provider) = self.tracer_provider.take() {
            let _ = provider.shutdown();
        }
        if let Some(provider) = self.logger_provider.take() {
            let _ = provider.shutdown();
        }
        if let Some(provider) = self.meter_provider.take() {
            let _ = provider.shutdown();
        }
    }
}

/// Install the global subscriber for `service_name`.
///
/// Call this exactly once, as early in `main` as possible, and keep the returned
/// guard alive for the rest of the process.
pub fn init(service_name: &str) -> Result<LoggingGuard, LoggingError> {
    assert!(!service_name.is_empty(), "service name must not be empty");

    let config = load_config()?;
    let otel = config.otel()?;
    let log_directory = resolve_log_directory(&config, woofx3_runtime::data_dir().as_deref());

    std::fs::create_dir_all(&log_directory).map_err(|source| LoggingError::LogDirectory {
        path: log_directory.display().to_string(),
        source,
    })?;

    let retention_days =
        resolve_retention_days(std::env::var(LOG_RETENTION_DAYS_ENV).ok().as_deref())?;
    let log_file = log_file_name(service_name);
    let (file_writer, file_writer_guard) =
        tracing_appender::non_blocking(tracing_appender::rolling::never(&log_directory, &log_file));

    let console_layer = tracing_subscriber::fmt::layer()
        .with_target(true)
        .with_ansi(std::io::stderr().is_terminal())
        .with_writer(std::io::stderr);

    let file_layer = tracing_subscriber::fmt::layer()
        .with_target(true)
        .with_ansi(false)
        .with_writer(file_writer);

    let tracer_provider = match otel.collects_traces() {
        true => {
            // W3C `traceparent`/`tracestate` is the only wire format every service speaks.
            opentelemetry::global::set_text_map_propagator(TraceContextPropagator::new());
            Some(build_tracer_provider(service_name, &otel, &log_directory)?)
        }
        false => None,
    };
    let logger_provider = match otel.exports_logs() {
        true => Some(build_logger_provider(service_name, &otel)?),
        false => None,
    };

    // Like logs, metrics have no local-file fallback: without a collector the
    // global no-op meter stays in place.
    let meter_provider = match otel.exports_metrics() {
        true => {
            let provider = build_meter_provider(service_name, &otel)?;
            opentelemetry::global::set_meter_provider(provider.clone());
            Some(provider)
        }
        false => None,
    };

    let otel_trace_layer = tracer_provider.as_ref().map(|provider| {
        tracing_opentelemetry::layer().with_tracer(provider.tracer(service_name.to_string()))
    });
    let otel_log_layer = logger_provider.as_ref().map(|provider| {
        OpenTelemetryTracingBridge::new(provider).with_filter(filter_fn(|metadata| {
            !metadata.target().starts_with(OTEL_INTERNAL_TARGET_PREFIX)
        }))
    });

    tracing_subscriber::registry()
        .with(resolve_filter()?)
        .with(console_layer)
        .with(file_layer)
        .with(otel_trace_layer)
        .with(otel_log_layer)
        .try_init()?;

    retention::prune_at_startup(
        &log_directory,
        Local::now(),
        retention_days,
        &log_directory.join(&log_file),
    );

    Ok(LoggingGuard {
        _file_writer: file_writer_guard,
        tracer_provider,
        logger_provider,
        meter_provider,
    })
}

fn load_config() -> Result<Config, LoggingError> {
    match Config::load() {
        Ok(config) => Ok(config),
        // A missing `.woofx3.json` is normal; the environment still drives everything.
        Err(ConfigError::ConfigNotFound) => Ok(Config::default()),
        Err(error) => Err(LoggingError::Config(error)),
    }
}

fn build_tracer_provider(
    service_name: &str,
    otel: &OtelConfig,
    log_directory: &Path,
) -> Result<SdkTracerProvider, LoggingError> {
    let builder = SdkTracerProvider::builder()
        .with_sampler(sampler_for(otel))
        .with_resource(resource_for(service_name, otel));

    match &otel.exporter_endpoint {
        Some(endpoint) => {
            let exporter = opentelemetry_otlp::SpanExporter::builder()
                .with_http()
                .with_endpoint(signal_endpoint(endpoint, TRACES_PATH))
                .with_headers(exporter_headers(otel))
                .build()?;
            Ok(builder.with_batch_exporter(exporter).build())
        }
        None => {
            let path = log_directory.join(trace_file_name(service_name));
            let exporter = FileSpanExporter::create(service_name, &path).map_err(|source| {
                LoggingError::TraceFile {
                    path: path.display().to_string(),
                    source,
                }
            })?;
            Ok(builder.with_batch_exporter(exporter).build())
        }
    }
}

/// Root spans are sampled by ratio; child spans follow their parent's decision.
fn sampler_for(otel: &OtelConfig) -> Sampler {
    Sampler::ParentBased(Box::new(Sampler::TraceIdRatioBased(
        otel.traces_sampler_ratio,
    )))
}

fn build_logger_provider(
    service_name: &str,
    otel: &OtelConfig,
) -> Result<SdkLoggerProvider, LoggingError> {
    let endpoint = otel
        .exporter_endpoint
        .as_ref()
        .expect("exports_logs() guarantees an exporter endpoint");

    let exporter = opentelemetry_otlp::LogExporter::builder()
        .with_http()
        .with_endpoint(signal_endpoint(endpoint, LOGS_PATH))
        .with_headers(exporter_headers(otel))
        .build()?;

    Ok(SdkLoggerProvider::builder()
        .with_resource(resource_for(service_name, otel))
        .with_batch_exporter(exporter)
        .build())
}

fn build_meter_provider(
    service_name: &str,
    otel: &OtelConfig,
) -> Result<SdkMeterProvider, LoggingError> {
    let endpoint = otel
        .exporter_endpoint
        .as_ref()
        .expect("exports_metrics() guarantees an exporter endpoint");

    let exporter = opentelemetry_otlp::MetricExporter::builder()
        .with_http()
        .with_endpoint(signal_endpoint(endpoint, METRICS_PATH))
        .with_headers(exporter_headers(otel))
        .build()?;
    let reader = PeriodicReader::builder(exporter)
        .with_interval(Duration::from_millis(otel.metrics_interval_ms))
        .build();

    Ok(SdkMeterProvider::builder()
        .with_resource(resource_for(service_name, otel))
        .with_reader(reader)
        .build())
}

/// The OTLP exporters use a programmatic endpoint as given, without adding the
/// signal path, so the collector's base URL gets it here: the TypeScript and Go
/// runtimes do the same. A base URL may carry its own path (a hosted gateway
/// serves OTLP under `/otlp`), and the signal path still goes after it. A URL
/// that already ends in the signal path is kept.
fn signal_endpoint(base: &str, signal_path: &str) -> String {
    let trimmed = base.trim_end_matches('/');
    if trimmed.ends_with(signal_path) {
        trimmed.to_string()
    } else {
        format!("{trimmed}{signal_path}")
    }
}

/// Later attributes win on a duplicate key, so `service.name` goes last: the
/// process owns its name and configuration cannot override it.
fn resource_for(service_name: &str, otel: &OtelConfig) -> Resource {
    let version = otel
        .service_version
        .iter()
        .map(|version| KeyValue::new(SERVICE_VERSION_KEY, version.clone()));
    let configured = otel
        .resource_attributes
        .iter()
        .map(|(key, value)| KeyValue::new(key.clone(), value.clone()));
    Resource::builder()
        .with_attributes(configured.chain(version))
        .with_service_name(service_name.to_string())
        .build()
}

fn exporter_headers(otel: &OtelConfig) -> HashMap<String, String> {
    otel.exporter_headers
        .iter()
        .map(|(name, value)| (name.clone(), value.expose().to_string()))
        .collect()
}

fn resolve_filter() -> Result<EnvFilter, LoggingError> {
    let directive = std::env::var(RUST_LOG_ENV)
        .ok()
        .or_else(|| std::env::var(LOG_LEVEL_ENV).ok())
        .map(|value| value.trim().to_string())
        .filter(|value| !value.is_empty())
        .unwrap_or_else(|| DEFAULT_LOG_LEVEL.to_string());

    EnvFilter::try_new(&directive).map_err(|source| LoggingError::LogFilter { directive, source })
}

/// Days of log files to keep; `0` disables pruning. Unset or blank means the default.
fn resolve_retention_days(value: Option<&str>) -> Result<u64, LoggingError> {
    match value.map(str::trim).filter(|value| !value.is_empty()) {
        None => Ok(DEFAULT_LOG_RETENTION_DAYS),
        Some(raw) => raw.parse().map_err(|_| LoggingError::LogRetention {
            key: LOG_RETENTION_DAYS_ENV,
            value: raw.to_string(),
        }),
    }
}

/// `WOOFX3_LOG_DIR`, else `logDir` from the config, else `logs`; a relative
/// result is anchored in the data directory when there is one, so the logs
/// default to `<data dir>/logs` there, as for the Go and TypeScript services.
fn resolve_log_directory(config: &Config, data_dir: Option<&Path>) -> PathBuf {
    let configured = std::env::var(LOG_DIRECTORY_ENV)
        .ok()
        .map(|value| value.trim().to_string())
        .filter(|value| !value.is_empty())
        .or_else(|| config.get_non_empty("logDir"))
        .map(PathBuf::from)
        .unwrap_or_else(|| PathBuf::from(DEFAULT_LOG_DIRECTORY));
    woofx3_runtime::resolve_data_path_in(data_dir, &configured)
}

/// Matches the Go and TypeScript shared loggers: `<service>_YYYYMMDD_HHMM.log`.
fn log_file_name(service_name: &str) -> String {
    format!(
        "{}_{}.log",
        service_name,
        Local::now().format(FILE_TIMESTAMP_FORMAT)
    )
}

fn trace_file_name(service_name: &str) -> String {
    format!(
        "{}_{}.traces.jsonl",
        service_name,
        Local::now().format(FILE_TIMESTAMP_FORMAT)
    )
}

#[cfg(test)]
mod tests {
    use super::*;

    fn otel_from(pairs: &[(&str, &str)]) -> OtelConfig {
        let mut config = Config::default();
        for (key, value) in pairs {
            config
                .values
                .insert((*key).to_string(), serde_json::json!(value));
        }
        config.otel().expect("valid otel config")
    }

    fn resource_value(resource: &Resource, key: &str) -> Option<String> {
        resource
            .iter()
            .find(|(name, _)| name.as_str() == key)
            .map(|(_, value)| value.to_string())
    }

    #[test]
    fn test_sampler_follows_the_parent_and_ratios_new_roots() {
        use opentelemetry::trace::{SpanKind, TraceContextExt, TraceId};
        use opentelemetry_sdk::trace::{SamplingDecision, ShouldSample};

        let sampler = sampler_for(&otel_from(&[("otelTracesSamplerRatio", "0")]));
        let decide = |parent: Option<&opentelemetry::Context>| {
            sampler
                .should_sample(
                    parent,
                    TraceId::from(1u128),
                    "span",
                    &SpanKind::Internal,
                    &[],
                    &[],
                )
                .decision
        };
        assert_eq!(decide(None), SamplingDecision::Drop);

        let sampled = opentelemetry::trace::SpanContext::new(
            TraceId::from(1u128),
            opentelemetry::trace::SpanId::from(1u64),
            opentelemetry::trace::TraceFlags::SAMPLED,
            true,
            Default::default(),
        );
        let parent = opentelemetry::Context::new().with_remote_span_context(sampled);
        assert_eq!(decide(Some(&parent)), SamplingDecision::RecordAndSample);
    }

    #[test]
    fn test_signal_endpoint_adds_the_signal_path_after_any_base_path() {
        for (base, want) in [
            ("http://localhost:4318", "http://localhost:4318/v1/metrics"),
            ("http://localhost:4318/", "http://localhost:4318/v1/metrics"),
            (
                "https://otlp.example.com/otlp",
                "https://otlp.example.com/otlp/v1/metrics",
            ),
            (
                "https://otlp.example.com/otlp/v1/metrics",
                "https://otlp.example.com/otlp/v1/metrics",
            ),
        ] {
            assert_eq!(signal_endpoint(base, METRICS_PATH), want);
        }
    }

    #[test]
    fn test_meter_provider_exports_with_the_engines_resource() {
        use opentelemetry_sdk::metrics::InMemoryMetricExporter;

        let otel = otel_from(&[("otelResourceAttributes", "service.namespace=alpha")]);
        let exporter = InMemoryMetricExporter::default();
        let provider = SdkMeterProvider::builder()
            .with_resource(resource_for("barkloader", &otel))
            .with_reader(PeriodicReader::builder(exporter.clone()).build())
            .build();

        let counter = opentelemetry::metrics::MeterProvider::meter(&provider, "test")
            .u64_counter("woofx3.test")
            .build();
        counter.add(2, &[KeyValue::new("kind", "a")]);
        provider.force_flush().unwrap();

        let exported = exporter.get_finished_metrics().unwrap();
        let resource = exported[0].resource();
        assert_eq!(
            resource_value(resource, "service.namespace").as_deref(),
            Some("alpha")
        );
        assert_eq!(
            resource_value(resource, "service.name").as_deref(),
            Some("barkloader")
        );
        assert_eq!(
            exported[0]
                .scope_metrics()
                .next()
                .unwrap()
                .metrics()
                .count(),
            1
        );
    }

    #[test]
    fn test_resource_for_unset_keys_carry_only_the_service_name() {
        let resource = resource_for("barkloader", &otel_from(&[]));
        assert_eq!(
            resource_value(&resource, "service.name").as_deref(),
            Some("barkloader")
        );
        assert_eq!(resource_value(&resource, "service.version"), None);
    }

    #[test]
    fn test_resource_for_merges_attributes_and_version() {
        let otel = otel_from(&[
            (
                "otelResourceAttributes",
                "service.namespace=eng-1,woofx3.engine.id=7",
            ),
            ("version", "v1.2.3"),
        ]);
        let resource = resource_for("barkloader", &otel);
        assert_eq!(
            resource_value(&resource, "service.namespace").as_deref(),
            Some("eng-1")
        );
        assert_eq!(
            resource_value(&resource, "woofx3.engine.id").as_deref(),
            Some("7")
        );
        assert_eq!(
            resource_value(&resource, "service.version").as_deref(),
            Some("v1.2.3")
        );
    }

    #[test]
    fn test_resource_for_configured_version_beats_attribute_list() {
        let otel = otel_from(&[
            ("otelResourceAttributes", "service.version=from-list"),
            ("version", "v1.2.3"),
        ]);
        let resource = resource_for("barkloader", &otel);
        assert_eq!(
            resource_value(&resource, "service.version").as_deref(),
            Some("v1.2.3")
        );
    }

    #[test]
    fn test_resource_for_service_name_cannot_be_overridden() {
        let otel = otel_from(&[("otelResourceAttributes", "service.name=evil")]);
        let resource = resource_for("barkloader", &otel);
        assert_eq!(
            resource_value(&resource, "service.name").as_deref(),
            Some("barkloader")
        );
    }

    #[test]
    fn test_exporter_headers_expose_values_for_the_wire() {
        let otel = otel_from(&[("otelExporterHeaders", "Authorization=Bearer t")]);
        let headers = exporter_headers(&otel);
        assert_eq!(
            headers.get("Authorization").map(String::as_str),
            Some("Bearer t")
        );
    }

    #[test]
    fn log_file_name_matches_the_shared_convention() {
        let name = log_file_name("barkloader");
        assert!(name.starts_with("barkloader_"), "unexpected name: {}", name);
        assert!(name.ends_with(".log"), "unexpected name: {}", name);
        // <service>_ + YYYYMMDD_HHMM + .log
        assert_eq!(name.len(), "barkloader_".len() + 13 + ".log".len());
    }

    #[test]
    fn trace_file_name_is_json_lines() {
        assert!(trace_file_name("barkloader").ends_with(".traces.jsonl"));
    }

    #[test]
    fn test_resolve_retention_days_valid_values() {
        for (input, want) in [
            (None, DEFAULT_LOG_RETENTION_DAYS),
            (Some(""), DEFAULT_LOG_RETENTION_DAYS),
            (Some(" 3 "), 3),
            (Some("0"), 0),
        ] {
            assert_eq!(resolve_retention_days(input).unwrap(), want);
        }
    }

    #[test]
    fn test_resolve_retention_days_invalid_values_name_the_key() {
        for input in ["-1", "abc", "1.5"] {
            let error = resolve_retention_days(Some(input)).unwrap_err();
            assert!(matches!(
                &error,
                LoggingError::LogRetention { key: LOG_RETENTION_DAYS_ENV, value } if value == input
            ));
            assert!(error.to_string().contains("WOOFX3_LOG_RETENTION_DAYS"));
        }
    }

    #[test]
    fn log_directory_defaults_to_logs() {
        let config = Config::default();
        assert_eq!(
            resolve_log_directory(&config, None),
            PathBuf::from(DEFAULT_LOG_DIRECTORY)
        );
    }

    #[test]
    fn log_directory_defaults_to_logs_in_the_data_dir() {
        let config = Config::default();
        let data_dir = std::env::temp_dir().join("woofx3-data");
        assert_eq!(
            resolve_log_directory(&config, Some(&data_dir)),
            data_dir.join(DEFAULT_LOG_DIRECTORY)
        );
    }

    #[test]
    fn file_span_exporter_creates_its_file() {
        let directory = tempfile::tempdir().expect("tempdir");
        let path = directory.path().join("barkloader.traces.jsonl");
        let exporter = FileSpanExporter::create("barkloader", &path).expect("exporter");
        assert!(path.exists());
        drop(exporter);
    }
}
