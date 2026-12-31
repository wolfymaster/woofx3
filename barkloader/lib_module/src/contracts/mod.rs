//! Contracts this crate shares with code in other languages, generated from
//! `shared/common/contracts` by `scripts/gen-contracts.sh`.
//!
//! The generated files are pulled in with `include!` so that rustfmt and
//! format checks never touch them; the generator already writes them in
//! rustfmt's layout.

/// What a manifest's `category` can name. Where a category is shown is left out on
/// purpose: the engine never decides that.
pub mod categories {
    include!("categories.gen.rs");
}
