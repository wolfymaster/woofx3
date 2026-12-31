//! Module install/delete pipeline, manifest parsing, and db-proxy helpers
//! for barkloader.

pub mod canonical_id;
pub mod command_conflicts;
pub mod contracts;
pub mod cron_schedule;
pub mod db_proxy;
pub mod db_proxy_client;
pub mod engine_version;
pub mod local_endpoint;
pub mod manifest_validate;
pub mod module_delete;
mod module_file;
mod module_install;
pub mod module_layout;
pub mod module_manifest;
pub mod module_removal;
mod module_service;
pub mod registry_loader;
pub mod resource_kind_ref;
pub mod theme;

pub use db_proxy::{InstallOrigin, LicenseKey, MarketplaceOrigin};
pub use engine_version::EngineVersion;
pub use manifest_validate::{InstallProvenance, SystemOnlyActions};
pub use module_file::ModuleFileKind;
pub use module_install::InstallOutcome;
pub use module_service::{
    FinishInstallError, ModuleService, ModuleServiceConfig, manifest_file_rank,
};
pub use registry_loader::{
    ModuleSchedule, RegistryRefresher, SandboxRegistryRefresher, ScheduleRegistrar,
};
