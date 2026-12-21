import { defineConfig } from "vitepress";

// Served at docs.woofx3.tv/engine/ behind the docs router, which strips the prefix. A base that does not start and end
// with "/" would emit asset URLs the router cannot map, so it fails the build instead.
const base = process.env.DOCS_BASE ?? "/engine/";
if (!base.startsWith("/") || !base.endsWith("/")) {
  throw new Error(`DOCS_BASE must start and end with "/", got "${base}"`);
}

// VitePress does not add the base to the sitemap hostname, so it is appended here.
const origin = (process.env.DOCS_ORIGIN ?? "https://docs.woofx3.tv").replace(/\/+$/, "");

export default defineConfig({
  title: "WoofX3 Engine",
  description: "Engine services, the workflow engine, barkloader and operations",
  base,
  cleanUrls: true,
  appearance: "force-dark",
  srcExclude: ["GUIDELINES.md", "**/superpowers/**"],
  sitemap: { hostname: `${origin}${base}` },
  themeConfig: {
    // The wordmark in the theme's nav title slot replaces the text title.
    siteTitle: false,
    // The same nav lives in the UI repo's docs/.vitepress/config.mts; keep the two identical.
    nav: [
      { text: "Guide", link: "https://docs.woofx3.tv/" },
      { text: "Developers", link: "https://docs.woofx3.tv/developers/" },
      { text: "Engine", link: "/" },
      { text: "woofx3.tv", link: "https://woofx3.tv" },
      { text: "GitHub", link: "https://github.com/wolfymaster/woofx3" },
    ],
    socialLinks: [{ icon: "github", link: "https://github.com/wolfymaster/woofx3" }],
    search: { provider: "local" },
    sidebar: {
      "/services/": [
        {
          text: "Running the engine",
          items: [
            { text: "Deploying the engine", link: "/services/deployment" },
            { text: "Runtime", link: "/services/runtime" },
            { text: "Engine logs", link: "/services/engine-logs" },
            { text: "Browser pairing", link: "/services/pairing" },
          ],
        },
        {
          text: "Cross-cutting",
          items: [
            { text: "Engine integrity", link: "/services/engine-integrity" },
            { text: "Engine capabilities", link: "/services/engine-capabilities" },
            { text: "Engine callbacks", link: "/services/engine-callbacks" },
            { text: "CloudEvents", link: "/services/cloudevents" },
            { text: "Widget status reports", link: "/services/widget-events" },
            { text: "Widget storage", link: "/services/widget-storage" },
            { text: "Asset delivery", link: "/services/asset-delivery" },
            { text: "Engine settings the UI configures", link: "/services/engine-settings-ui" },
            { text: "Chat commands & groups: the UI contract", link: "/services/commands-ui" },
            { text: "Contracts", link: "/services/contracts" },
            { text: "Adding a platform integration", link: "/services/platform-integrations" },
            { text: "Platform gateway contract", link: "/services/platform-gateway" },
            { text: "Chat moderation", link: "/services/moderation" },
            { text: "Twitch channel controls", link: "/services/twitch-channel" },
            { text: "Module settings: the UI contract", link: "/services/module-settings-ui" },
            { text: "Config bundles", link: "/services/config-bundles" },
            { text: "Scene documents", link: "/services/scene-documents" },
            { text: "Composition preview", link: "/services/composition-preview" },
            { text: "Stream sessions", link: "/services/stream-sessions" },
            { text: "Marketplace installs", link: "/services/marketplace-install" },
            { text: "Marketplace catalog", link: "/services/marketplace-catalog" },
            { text: "Connectors host", link: "/services/connectors" },
            { text: "Companion gateway", link: "/services/companion-gateway" },
            { text: "Companion gateway module requests", link: "/services/companion-module-requests" },
            { text: "Local endpoints and the companion bridge", link: "/services/local-endpoints" },
            { text: "OBS control", link: "/services/obs" },
            { text: "Analytics", link: "/services/analytics" },
            { text: "User page forms", link: "/services/user-page-forms" },
            { text: "Viewer facts", link: "/services/viewer-facts" },
            { text: "Local UI settings", link: "/services/local-ui-settings" },
          ],
        },
      ],
      "/workflow/": [
        {
          text: "Workflow engine",
          items: [
            { text: "Overview", link: "/workflow/" },
            { text: "Workflow schema", link: "/workflow/schema" },
            { text: "Task types", link: "/workflow/tasks" },
            { text: "Expression resolution", link: "/workflow/expressions" },
            { text: "Execution model", link: "/workflow/execution" },
            { text: "Workflow API", link: "/workflow/api" },
            { text: "Examples", link: "/workflow/examples" },
          ],
        },
      ],
      "/barkloader/": [
        {
          text: "Barkloader",
          items: [
            { text: "Overview", link: "/barkloader/" },
            { text: "Module format", link: "/barkloader/modules" },
            { text: "Sandbox & runtimes", link: "/barkloader/sandbox" },
            { text: "Module SDK", link: "/barkloader/sdk" },
            { text: "API", link: "/barkloader/api" },
          ],
        },
      ],
      "/operations/": [
        {
          text: "Operations",
          items: [
            { text: "Releases", link: "/operations/releases" },
            { text: "Event names in stored data", link: "/operations/canonical-event-names" },
            { text: "Docs site", link: "/operations/docs-site" },
          ],
        },
      ],
    },
  },
});
