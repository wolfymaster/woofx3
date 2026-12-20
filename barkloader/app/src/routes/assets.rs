use std::time::Duration;

use actix_web::web::{Data, Path, ServiceConfig};
use actix_web::{HttpResponse, HttpResponseBuilder, get};
use lib_repository::{ReadEndpoint, Repository, RepositoryImpl};
use tracing::warn;

use crate::routes::resources::CUSTOM_MODULE_PREFIX;
use crate::types::SharedRepository;

/// Sized for an overlay holding one URL for a whole stream, not for
/// secrecy: assets are public by design, only the bucket is private.
const PRESIGNED_READ_TTL: Duration = Duration::from_secs(12 * 60 * 60);

/// Must stay well below `PRESIGNED_READ_TTL` so a cached redirect never
/// points at an expired URL.
const REDIRECT_CACHE_CONTROL: &str = "public, max-age=3600";

/// Top-level repository key prefixes this route will ever serve.
/// `modules/` holds files unpacked from an installed module bundle;
/// `user/` holds generic user uploads written through
/// `routes::resources` (`user/{resource_id}/...`),
/// including the thumbnails derived from them, except the module archives
/// under `CUSTOM_MODULE_PREFIX`, which are never served.
const ALLOWED_TOP_LEVEL_PREFIXES: &[&str] = &["modules/", "user/"];

/// Directories of an installed module (`modules/{module_key}/{version_dir}/`)
/// that a browser renders. Everything else in a module, notably the
/// server-side function sources, is never served. The scene manager relays
/// all of `/assets/modules/` and relies on this list for the refusal.
const PUBLIC_MODULE_DIRECTORIES: &[&str] = &["widgets", "themes", "assets"];

/// Sent with every html, svg and xml asset: `sandbox` gives the document an
/// opaque origin with scripts, forms and navigation off, and `default-src
/// 'none'` blocks anything it would load.
const INERT_DOCUMENT_CSP: &str = "sandbox; default-src 'none'";

/// Content types a browser renders as a document that can run script.
const DOCUMENT_CONTENT_TYPES: &[&str] =
    &["text/html", "image/svg+xml", "application/xml", "text/xml"];

/// The only content types this route emits, keyed by lowercase extension.
/// Anything absent is served as an opaque download, so a new extension is a
/// deliberate addition here rather than a guess.
const SERVABLE_CONTENT_TYPES: &[(&str, &str)] = &[
    ("html", "text/html; charset=utf-8"),
    ("js", "application/javascript; charset=utf-8"),
    ("mjs", "application/javascript; charset=utf-8"),
    ("css", "text/css; charset=utf-8"),
    ("json", "application/json"),
    ("xml", "application/xml"),
    ("txt", "text/plain; charset=utf-8"),
    ("png", "image/png"),
    ("jpg", "image/jpeg"),
    ("jpeg", "image/jpeg"),
    ("gif", "image/gif"),
    ("svg", "image/svg+xml"),
    ("webp", "image/webp"),
    ("avif", "image/avif"),
    ("ico", "image/x-icon"),
    ("mp3", "audio/mpeg"),
    ("ogg", "audio/ogg"),
    ("wav", "audio/wav"),
    ("mp4", "video/mp4"),
    ("webm", "video/webm"),
    ("woff", "font/woff"),
    ("woff2", "font/woff2"),
    ("ttf", "font/ttf"),
    ("otf", "font/otf"),
    ("wasm", "application/wasm"),
];

const FALLBACK_CONTENT_TYPE: &str = "application/octet-stream";

/// Every rejection — traversal attempt, bad prefix, missing file — is a
/// uniform 404 with no detail, so callers cannot probe the key space.
#[get("/assets/{key:.*}")]
#[tracing::instrument(name = "GET /assets/{key}", skip_all, fields(asset_key = %path.as_str()))]
async fn assets_handler(repository: Data<SharedRepository>, path: Path<String>) -> HttpResponse {
    let raw = path.into_inner();
    let Some(key) = sanitize_asset_key(&raw) else {
        return not_found();
    };
    let repository = repository.current();
    if !is_widget_bundle_key(&key) {
        match repository.presign_read(&key, PRESIGNED_READ_TTL).await {
            Ok(ReadEndpoint::Presigned { url }) => {
                return redirect_if_present(&repository, &key, url).await;
            }
            Ok(ReadEndpoint::Unsupported) => {}
            Err(e) => {
                warn!("assets: presign_read failed for {}: {}", key, e);
                return not_found();
            }
        }
    }
    match repository.read_file(&key).await {
        Ok(bytes) => {
            let content_type = content_type_for_key(&key);
            let mut response = HttpResponse::Ok();
            response
                .content_type(content_type)
                .insert_header(("Cache-Control", cache_control_for_key(&key)));
            apply_inert_headers(&mut response, &key, content_type);
            response.body(bytes)
        }
        Err(_) => not_found(),
    }
}

/// Decorates a served asset so a stored document can never run as a page on
/// this origin: types are never sniffed, and anything a browser would treat
/// as a document (html, svg, xml) is sandboxed with nothing allowed. User
/// uploads of those types are additionally forced to download, since their
/// content is untrusted; module bundles are the module's own code and are
/// only sandboxed.
fn apply_inert_headers(response: &mut HttpResponseBuilder, key: &str, content_type: &str) {
    response.insert_header(("X-Content-Type-Options", "nosniff"));
    if !is_document_type(content_type) {
        return;
    }
    response.insert_header(("Content-Security-Policy", INERT_DOCUMENT_CSP));
    if key.starts_with("user/") {
        response.insert_header(("Content-Disposition", "attachment"));
    }
}

fn is_document_type(content_type: &str) -> bool {
    DOCUMENT_CONTENT_TYPES
        .iter()
        .any(|document| content_type.starts_with(document))
}

/// Checked first so a missing key stays a uniform 404 rather than a
/// redirect to a storage error.
async fn redirect_if_present(repository: &RepositoryImpl, key: &str, url: String) -> HttpResponse {
    match repository.exists(key).await {
        Ok(true) => HttpResponse::Found()
            .insert_header(("Location", url))
            .insert_header(("Cache-Control", REDIRECT_CACHE_CONTROL))
            .insert_header(("X-Content-Type-Options", "nosniff"))
            .finish(),
        Ok(false) => not_found(),
        Err(e) => {
            warn!("assets: exists check failed for {}: {}", key, e);
            not_found()
        }
    }
}

/// Served inline on every backend: a browser resolves a stylesheet's
/// `url(...)` or a module's relative `import` against the post-redirect
/// URL, which on a private bucket would arrive unsigned. Theme files are
/// served the same way for a second reason: a widget frame's CSP allows
/// styles from the engine only, and a redirect to the bucket would leave it.
fn is_widget_bundle_key(key: &str) -> bool {
    let mut segments = key.split('/');
    segments.next() == Some("modules") && matches!(segments.nth(2), Some("widgets" | "themes"))
}

/// Only `modules/{module_key}/{version_dir}/...` keys are safe to cache
/// as immutable: `version_dir` is a content hash, so the same key never
/// serves different bytes over time (see `run_install`'s content-
/// addressed write). `user/` keys are not content-addressed — a
/// resource can be re-uploaded, and a thumbnail is written after the
/// original — so they get a short, revalidatable cache instead.
fn cache_control_for_key(key: &str) -> &'static str {
    if key.starts_with("modules/") {
        "public, max-age=31536000, immutable"
    } else {
        "public, max-age=60, must-revalidate"
    }
}

fn not_found() -> HttpResponse {
    HttpResponse::NotFound().finish()
}

/// Traversal pipeline (design 5.2.9 — order is load-bearing):
/// percent-decode, then canonicalize path segments, then reject any
/// `.`/`..` segment or backslash, then require an allowlisted top-level
/// prefix. Returns the canonical repository key, or `None` to reject.
fn sanitize_asset_key(raw: &str) -> Option<String> {
    let decoded = percent_decode(raw)?;
    if decoded.contains('\\') {
        return None;
    }
    // Canonicalize: drop empty segments (collapses duplicate slashes and
    // leading/trailing slashes). `..` is rejected, never resolved.
    let segments: Vec<&str> = decoded.split('/').filter(|s| !s.is_empty()).collect();
    if segments.is_empty() {
        return None;
    }
    for segment in &segments {
        if *segment == "." || *segment == ".." {
            return None;
        }
    }
    let key = segments.join("/");
    if !ALLOWED_TOP_LEVEL_PREFIXES
        .iter()
        .any(|p| key.starts_with(p))
    {
        return None;
    }
    if is_custom_module_key(&key) || !is_public_module_key(&key) {
        return None;
    }
    Some(key)
}

/// Non-`modules/` keys pass; a `modules/` key must be a file inside one of
/// `PUBLIC_MODULE_DIRECTORIES` beneath its version directory.
fn is_public_module_key(key: &str) -> bool {
    let Some(rest) = key.strip_prefix("modules/") else {
        return true;
    };
    let mut segments = rest.split('/');
    let directory = segments.nth(2);
    directory.is_some_and(|d| PUBLIC_MODULE_DIRECTORIES.contains(&d)) && segments.next().is_some()
}

/// Whether a canonical key names something in the module archive directory.
/// Compared the way a Windows filesystem resolves a name -- ignoring case and
/// trailing dots and spaces -- so a local store there cannot be reached
/// through a spelling of the directory that differs only in those.
fn is_custom_module_key(key: &str) -> bool {
    let mut segments = key.split('/');
    let (Some(top), Some(directory)) = (segments.next(), segments.next()) else {
        return false;
    };
    let archive_top = CUSTOM_MODULE_PREFIX.split('/').next().unwrap_or_default();
    let archive_directory = CUSTOM_MODULE_PREFIX.split('/').nth(1).unwrap_or_default();
    top == archive_top
        && directory
            .trim_end_matches(['.', ' '])
            .eq_ignore_ascii_case(archive_directory)
}

/// Strict percent-decoding: `%` must be followed by exactly two hex
/// digits and the decoded bytes must form valid UTF-8 — anything else
/// rejects the whole key. Done here regardless of what the framework
/// already decoded; double-decoding only ever makes rejection stricter.
fn percent_decode(input: &str) -> Option<String> {
    let bytes = input.as_bytes();
    let mut out: Vec<u8> = Vec::with_capacity(bytes.len());
    let mut i = 0;
    while i < bytes.len() {
        if bytes[i] == b'%' {
            let hi = hex_value(*bytes.get(i + 1)?)?;
            let lo = hex_value(*bytes.get(i + 2)?)?;
            out.push(hi * 16 + lo);
            i += 3;
        } else {
            out.push(bytes[i]);
            i += 1;
        }
    }
    String::from_utf8(out).ok()
}

fn hex_value(b: u8) -> Option<u8> {
    match b {
        b'0'..=b'9' => Some(b - b'0'),
        b'a'..=b'f' => Some(b - b'a' + 10),
        b'A'..=b'F' => Some(b - b'A' + 10),
        _ => None,
    }
}

fn content_type_for_key(key: &str) -> &'static str {
    let extension = std::path::Path::new(key)
        .extension()
        .and_then(|e| e.to_str())
        .map(|e| e.to_ascii_lowercase())
        .unwrap_or_default();
    SERVABLE_CONTENT_TYPES
        .iter()
        .find(|(servable, _)| *servable == extension)
        .map_or(FALLBACK_CONTENT_TYPE, |(_, content_type)| content_type)
}

pub fn configure(cfg: &mut ServiceConfig) {
    cfg.service(assets_handler);
}

#[cfg(test)]
mod tests {
    use super::*;
    // Aliased so `#[test]` keeps resolving to the built-in attribute
    // for the sync tests below.
    use actix_web::App;
    use actix_web::test as actix_test;
    use lib_repository::{CreateFileRequest, FileRepository, FileRepositoryConfig, RepositoryImpl};

    #[test]
    fn sanitize_rejects_traversal_and_bad_prefixes() {
        // Plain traversal and current-dir segments.
        assert_eq!(sanitize_asset_key("modules/../etc/passwd"), None);
        assert_eq!(sanitize_asset_key("modules/./x.js"), None);
        assert_eq!(sanitize_asset_key("../modules/x.js"), None);
        // Encoded traversal: %2e%2e, %2e%2e%2f, and backslash %5c forms.
        assert_eq!(sanitize_asset_key("modules/%2e%2e/secret"), None);
        assert_eq!(sanitize_asset_key("%2e%2e%2fmodules/x.js"), None);
        assert_eq!(sanitize_asset_key("modules/..%5cx.js"), None);
        assert_eq!(sanitize_asset_key("modules\\x.js"), None);
        // Double-encoded sequences decode exactly one level here; the
        // result is a literal (nonexistent) filename, never a traversal
        // segment — `..` can only emerge from a single decode, which is
        // rejected above.
        assert_eq!(
            sanitize_asset_key("modules/m1/v1/assets/%252e%252e/x").as_deref(),
            Some("modules/m1/v1/assets/%2e%2e/x")
        );
        // Malformed percent sequences reject outright.
        assert_eq!(sanitize_asset_key("modules/%zz/x"), None);
        assert_eq!(sanitize_asset_key("modules/x%2"), None);
        // Prefix enforcement: only allowlisted top-level keys are servable.
        assert_eq!(sanitize_asset_key("archives/m.zip"), None);
        assert_eq!(sanitize_asset_key("modules"), None);
        assert_eq!(sanitize_asset_key(""), None);
        assert_eq!(sanitize_asset_key("widgets/media_alert/index.html"), None);
        assert_eq!(sanitize_asset_key("widgets/../etc/passwd"), None);
    }

    #[test]
    fn sanitize_allows_user_uploads_and_their_thumbnails() {
        // `user/` is live: routes::resources writes uploads under
        // user/{resource_id}/{filename} and their
        // thumbnails beside them. Both shapes must sanitize through.
        assert_eq!(
            sanitize_asset_key("user/res-1/photo.png").as_deref(),
            Some("user/res-1/photo.png")
        );
        assert_eq!(
            sanitize_asset_key("user/res-1/thumbnail.png").as_deref(),
            Some("user/res-1/thumbnail.png")
        );
        // Traversal is rejected under user/ exactly as under modules/.
        assert_eq!(sanitize_asset_key("user/../../etc/passwd"), None);
        assert_eq!(sanitize_asset_key("user/%2e%2e/secret"), None);
    }

    #[test]
    fn sanitize_refuses_custom_modules() {
        for key in [
            "user/custom-modules/res-1/shoutout.zip",
            "user//custom-modules/res-1/shoutout.zip",
            "user/custom-modules%2Fres-1/shoutout.zip",
            "user/%63ustom-modules/res-1/shoutout.zip",
            "user/CUSTOM-MODULES/res-1/shoutout.zip",
            "user/custom-modules./res-1/shoutout.zip",
            "user/custom-modules /res-1/shoutout.zip",
        ] {
            assert_eq!(sanitize_asset_key(key), None, "{key:?} should be refused");
        }
        // Only the directory itself is held back.
        assert_eq!(
            sanitize_asset_key("user/custom-modules-of-mine/photo.png").as_deref(),
            Some("user/custom-modules-of-mine/photo.png")
        );
    }

    #[test]
    fn sanitize_serves_only_browser_rendered_module_directories() {
        let cases = [
            ("modules/m1/v1/widgets/w1/index.html", true),
            ("modules/m1/v1/themes/neon/themes/neon.css", true),
            ("modules/m1/v1/assets/bell.mp3", true),
            ("modules/m1/v1/functions/poll.js", false),
            ("modules/m1/v1/functions/nested/poll.lua", false),
            ("modules/m1/v1/%66unctions/poll.js", false),
            ("modules/m1/v1/Functions/poll.js", false),
            ("modules/m1/v1/manifest.json", false),
            ("modules/m1/v1/poll.js", false),
            ("modules/m1/v1/src/poll.js", false),
            ("modules/m1/v1/assets", false),
            ("modules/m1/v1/assets/", false),
            ("modules/m1/v1/widgets", false),
            ("modules/m1/v1", false),
            ("modules/m1", false),
            ("modules/functions/v1/functions/poll.js", false),
        ];
        for (key, served) in cases {
            assert_eq!(sanitize_asset_key(key).is_some(), served, "{key:?}");
        }
    }

    #[test]
    fn sanitize_canonicalizes_valid_keys() {
        assert_eq!(
            sanitize_asset_key("modules/m1/v1/widgets/w1/index.html").as_deref(),
            Some("modules/m1/v1/widgets/w1/index.html")
        );
        // Duplicate and leading slashes collapse to the canonical key.
        assert_eq!(
            sanitize_asset_key("/modules//m1//v1/assets/app.js").as_deref(),
            Some("modules/m1/v1/assets/app.js")
        );
        // Percent-encoded benign characters decode normally.
        assert_eq!(
            sanitize_asset_key("modules/m1/v1/assets/my%20file.png").as_deref(),
            Some("modules/m1/v1/assets/my file.png")
        );
    }

    #[test]
    fn only_widget_bundle_files_stay_off_the_redirect_path() {
        assert!(is_widget_bundle_key(
            "modules/m1/abc123/widgets/w1/style.css"
        ));
        assert!(is_widget_bundle_key(
            "modules/m1/abc123/widgets/w1/nested/app.js"
        ));
        assert!(is_widget_bundle_key(
            "modules/pack/abc123/themes/neon/assets/grid.webm"
        ));
        assert!(!is_widget_bundle_key("modules/m1/abc123/assets/bell.mp3"));
        assert!(!is_widget_bundle_key("user/res-1/photo.png"));
        // A module whose id is literally "widgets" does not make its
        // assets bundle files.
        assert!(!is_widget_bundle_key("modules/widgets/abc123/assets/x.png"));
    }

    #[test]
    fn cache_control_is_immutable_for_modules_only() {
        assert_eq!(
            cache_control_for_key("modules/m1/abc123/widgets/w1/index.html"),
            "public, max-age=31536000, immutable"
        );
        assert_eq!(
            cache_control_for_key("user/res-1/photo.png"),
            "public, max-age=60, must-revalidate"
        );
    }

    #[test]
    fn content_type_covers_known_extensions() {
        let cases = [
            ("a.html", "text/html; charset=utf-8"),
            ("a.js", "application/javascript; charset=utf-8"),
            ("a.mjs", "application/javascript; charset=utf-8"),
            ("a.css", "text/css; charset=utf-8"),
            ("a.json", "application/json"),
            ("a.png", "image/png"),
            ("a.jpg", "image/jpeg"),
            ("a.JPEG", "image/jpeg"),
            ("a.gif", "image/gif"),
            ("a.svg", "image/svg+xml"),
            ("a.xml", "application/xml"),
            ("a.webm", "video/webm"),
            ("a.exe", "application/octet-stream"),
            ("a.webp", "image/webp"),
            ("a.mp3", "audio/mpeg"),
            ("a.mp4", "video/mp4"),
            ("a.woff", "font/woff"),
            ("a.woff2", "font/woff2"),
            ("a.wasm", "application/wasm"),
            ("a.bin", "application/octet-stream"),
            ("noext", "application/octet-stream"),
        ];
        for (name, expected) in cases {
            assert_eq!(content_type_for_key(name), expected, "extension of {name}");
        }
    }

    async fn get_asset(repo: RepositoryImpl, uri: &str) -> actix_web::dev::ServiceResponse {
        let app = actix_test::init_service(
            App::new()
                .app_data(Data::new(SharedRepository::new(repo)))
                .configure(configure),
        )
        .await;
        let req = actix_test::TestRequest::get().uri(uri).to_request();
        actix_test::call_service(&app, req).await
    }

    #[actix_web::test]
    async fn html_assets_are_sandboxed_and_never_sniffed() {
        let dir = tempfile::tempdir().expect("tempdir");
        let repo = file_backed_repo(dir.path()).await;
        seed(&repo, "user/res-1/page.html", b"<script>1</script>").await;

        let resp = get_asset(repo, "/assets/user/res-1/page.html").await;
        assert_eq!(resp.status(), 200);
        assert_eq!(
            resp.headers().get("content-security-policy").unwrap(),
            "sandbox; default-src 'none'"
        );
        assert_eq!(
            resp.headers().get("x-content-type-options").unwrap(),
            "nosniff"
        );
        assert_eq!(
            resp.headers().get("content-disposition").unwrap(),
            "attachment"
        );
    }

    #[actix_web::test]
    async fn user_svg_is_an_attachment_but_module_html_is_not() {
        let dir = tempfile::tempdir().expect("tempdir");
        let repo = file_backed_repo(dir.path()).await;
        seed(&repo, "user/res-1/pic.svg", b"<svg onload=\"1\"/>").await;
        seed(&repo, "modules/m1/abc/assets/doc.html", b"<p>hi</p>").await;
        seed(&repo, "user/res-1/photo.png", b"\x89PNG").await;

        let svg = get_asset(repo.clone(), "/assets/user/res-1/pic.svg").await;
        assert_eq!(
            svg.headers().get("content-disposition").unwrap(),
            "attachment"
        );
        assert!(svg.headers().contains_key("content-security-policy"));

        let module_html = get_asset(repo.clone(), "/assets/modules/m1/abc/assets/doc.html").await;
        assert!(
            module_html
                .headers()
                .contains_key("content-security-policy")
        );
        assert!(!module_html.headers().contains_key("content-disposition"));

        let png = get_asset(repo, "/assets/user/res-1/photo.png").await;
        assert_eq!(
            png.headers().get("x-content-type-options").unwrap(),
            "nosniff"
        );
        assert!(!png.headers().contains_key("content-security-policy"));
        assert!(!png.headers().contains_key("content-disposition"));
    }

    async fn file_backed_repo(dir: &std::path::Path) -> RepositoryImpl {
        let repo = FileRepository::new(FileRepositoryConfig {
            destination: dir.to_path_buf(),
        });
        repo.setup().expect("repo setup");
        RepositoryImpl::File(repo)
    }

    async fn seed(repo: &RepositoryImpl, key: &str, contents: &[u8]) {
        let ext = std::path::Path::new(key)
            .extension()
            .and_then(|e| e.to_str())
            .unwrap_or("bin")
            .to_string();
        let mut failed = Vec::new();
        repo.create(
            [CreateFileRequest {
                content: Some(contents.to_vec()),
                extension: Some(ext),
                file_name: key.to_string(),
            }],
            &mut failed,
        )
        .await
        .expect("seed file");
        assert!(failed.is_empty(), "seed write failed for {key}");
    }

    #[actix_web::test]
    async fn get_round_trips_file_from_repository() {
        let dir = tempfile::tempdir().expect("tempdir");
        let repo = file_backed_repo(dir.path()).await;
        seed(
            &repo,
            "modules/m1/v1/widgets/w1/index.html",
            b"<!doctype html>",
        )
        .await;

        let app = actix_test::init_service(
            App::new()
                .app_data(Data::new(SharedRepository::new(repo)))
                .configure(configure),
        )
        .await;

        let req = actix_test::TestRequest::get()
            .uri("/assets/modules/m1/v1/widgets/w1/index.html")
            .to_request();
        let resp = actix_test::call_service(&app, req).await;
        assert_eq!(resp.status(), 200);
        assert_eq!(
            resp.headers().get("content-type").unwrap(),
            "text/html; charset=utf-8"
        );
        let body = actix_test::read_body(resp).await;
        assert_eq!(&body[..], b"<!doctype html>");
    }

    #[actix_web::test]
    async fn get_returns_404_uniformly() {
        let dir = tempfile::tempdir().expect("tempdir");
        let repo = file_backed_repo(dir.path()).await;
        seed(&repo, "modules/m1/v1/functions/secret.js", b"let x = 1;").await;
        seed(&repo, "modules/m1/v1/manifest.json", b"{}").await;
        // A file outside modules/ exists in the store but must never be
        // reachable through this route.
        seed(&repo, "archives/m1.zip", b"zipbytes").await;

        let app = actix_test::init_service(
            App::new()
                .app_data(Data::new(SharedRepository::new(repo)))
                .configure(configure),
        )
        .await;

        let cases = [
            // Encoded traversal attempts.
            "/assets/modules/%2e%2e/secret.js",
            "/assets/%2e%2e%2fmodules/secret.js",
            "/assets/modules/..%5csecret.js",
            "/assets/modules/%2e%2e%2f%2e%2e%2fetc/passwd",
            // Prefix enforcement: non-modules/ keys 404 even when present.
            "/assets/archives/m1.zip",
            "/assets/widgets/media_alert/index.html",
            // Module files a browser never renders exist but are refused.
            "/assets/modules/m1/v1/functions/secret.js",
            "/assets/modules/m1/v1/manifest.json",
            // Plain miss.
            "/assets/modules/m1/v1/assets/nope.js",
        ];
        for uri in cases {
            let req = actix_test::TestRequest::get().uri(uri).to_request();
            let resp = actix_test::call_service(&app, req).await;
            assert_eq!(resp.status(), 404, "expected uniform 404 for {uri}");
            let body = actix_test::read_body(resp).await;
            assert!(body.is_empty(), "404 body must not leak detail for {uri}");
        }
    }

    #[actix_web::test]
    async fn get_serves_user_uploads_and_their_thumbnails() {
        let dir = tempfile::tempdir().expect("tempdir");
        let repo = file_backed_repo(dir.path()).await;
        seed(&repo, "user/res-1/photo.png", b"\x89PNG-original").await;
        seed(&repo, "user/res-1/thumbnail.png", b"\x89PNG-thumb").await;

        let app = actix_test::init_service(
            App::new()
                .app_data(Data::new(SharedRepository::new(repo)))
                .configure(configure),
        )
        .await;

        for (uri, expected) in [
            ("/assets/user/res-1/photo.png", &b"\x89PNG-original"[..]),
            ("/assets/user/res-1/thumbnail.png", &b"\x89PNG-thumb"[..]),
        ] {
            let req = actix_test::TestRequest::get().uri(uri).to_request();
            let resp = actix_test::call_service(&app, req).await;
            assert_eq!(resp.status(), 200, "expected {uri} to be served");
            assert_eq!(resp.headers().get("content-type").unwrap(), "image/png");
            // User content is mutable, so it must never be marked immutable.
            assert_eq!(
                resp.headers().get("cache-control").unwrap(),
                "public, max-age=60, must-revalidate"
            );
            let body = actix_test::read_body(resp).await;
            assert_eq!(&body[..], expected);
        }
    }

    #[actix_web::test]
    async fn get_absent_user_key_404s_cleanly() {
        let dir = tempfile::tempdir().expect("tempdir");
        let repo = file_backed_repo(dir.path()).await;

        let app = actix_test::init_service(
            App::new()
                .app_data(Data::new(SharedRepository::new(repo)))
                .configure(configure),
        )
        .await;

        let req = actix_test::TestRequest::get()
            .uri("/assets/user/res-1/missing.png")
            .to_request();
        let resp = actix_test::call_service(&app, req).await;
        assert_eq!(resp.status(), 404);
        let body = actix_test::read_body(resp).await;
        assert!(body.is_empty());
    }

    #[actix_web::test]
    async fn get_maps_content_type_by_extension() {
        let dir = tempfile::tempdir().expect("tempdir");
        let repo = file_backed_repo(dir.path()).await;
        seed(&repo, "modules/m1/v1/assets/style.css", b"body{}").await;
        seed(&repo, "modules/m1/v1/assets/blob.dat", b"\x00\x01").await;

        let app = actix_test::init_service(
            App::new()
                .app_data(Data::new(SharedRepository::new(repo)))
                .configure(configure),
        )
        .await;

        let req = actix_test::TestRequest::get()
            .uri("/assets/modules/m1/v1/assets/style.css")
            .to_request();
        let resp = actix_test::call_service(&app, req).await;
        assert_eq!(resp.status(), 200);
        assert_eq!(
            resp.headers().get("content-type").unwrap(),
            "text/css; charset=utf-8"
        );

        let req = actix_test::TestRequest::get()
            .uri("/assets/modules/m1/v1/assets/blob.dat")
            .to_request();
        let resp = actix_test::call_service(&app, req).await;
        assert_eq!(resp.status(), 200);
        assert_eq!(
            resp.headers().get("content-type").unwrap(),
            "application/octet-stream"
        );
    }
}
