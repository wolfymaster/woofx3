import { type DefaultTheme, defineConfig } from "vitepress";

// Served at docs.woofx3.tv/engine/ behind the docs router, which strips the prefix. A base that does not start and end
// with "/" would emit asset URLs the router cannot map, so it fails the build instead.
const base = process.env.DOCS_BASE ?? "/engine/";
if (!base.startsWith("/") || !base.endsWith("/")) {
  throw new Error(`DOCS_BASE must start and end with "/", got "${base}"`);
}

// VitePress does not add the base to the sitemap hostname, so it is appended here.
const origin = (process.env.DOCS_ORIGIN ?? "https://docs.woofx3.tv").replace(/\/+$/, "");

// One sidebar group per service or section; its header links to the section's index page.
function group(text: string, link: string, items: DefaultTheme.SidebarItem[]): DefaultTheme.SidebarItem[] {
  return [{ text, link, items }];
}

const apiItems: DefaultTheme.SidebarItem[] = [
  { text: "api", link: "/services/api/" },
  { text: "Chat commands & groups: the UI contract", link: "/services/api/chat-commands" },
  { text: "Config bundles", link: "/services/api/config-bundles" },
  { text: "Engine capabilities", link: "/services/api/capabilities" },
  { text: "Engine callbacks: webhooks and the event stream", link: "/services/api/engine-callbacks" },
  { text: "Engine logs", link: "/services/api/engine-logs" },
  { text: "Engine settings the UI configures", link: "/services/api/engine-settings" },
  { text: "Local UI settings", link: "/services/api/local-ui-settings" },
  { text: "Marketplace catalog", link: "/services/api/marketplace-catalog" },
  { text: "Marketplace installs", link: "/services/api/marketplace-install" },
  { text: "Module settings: the UI contract", link: "/services/api/module-settings" },
  { text: "Browser pairing", link: "/services/api/pairing" },
  { text: "User page forms", link: "/services/api/user-page-forms" },
];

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
    // Guide, Developers, woofx3.tv and GitHub are the same links in the UI repo's docs/.vitepress/config.mts; keep those
    // four identical. Engine is a link there and a menu of this site's sections here.
    nav: [
      { text: "Guide", link: "https://docs.woofx3.tv/" },
      { text: "Developers", link: "https://docs.woofx3.tv/developers/" },
      {
        text: "Engine",
        items: [
          { text: "Overview", link: "/" },
          { text: "Services", link: "/services/", activeMatch: "^/services/" },
          { text: "Libraries", link: "/libraries/", activeMatch: "^/libraries/" },
          { text: "Contracts", link: "/contracts/", activeMatch: "^/contracts/" },
          { text: "Operations", link: "/operations/deployment", activeMatch: "^/operations/" },
        ],
      },
      { text: "woofx3.tv", link: "https://woofx3.tv" },
      { text: "GitHub", link: "https://github.com/wolfymaster/woofx3" },
    ],
    socialLinks: [{ icon: "github", link: "https://github.com/wolfymaster/woofx3" }],
    search: { provider: "local" },
    sidebar: {
      "/services/api/": group("API", "/services/api/", apiItems),
      "/services/barkloader/": group("Barkloader", "/services/barkloader/", [
        { text: "Barkloader", link: "/services/barkloader/" },
        { text: "Sandbox & Runtimes", link: "/services/barkloader/sandbox" },
        { text: "API", link: "/services/barkloader/api" },
        { text: "Installing modules", link: "/services/barkloader/installing-modules" },
        { text: "Removing modules", link: "/services/barkloader/removing-modules" },
        { text: "Module resource instances", link: "/services/barkloader/resources" },
        { text: "Writing functions", link: "/services/barkloader/functions" },
        { text: "Module storage and the registry", link: "/services/barkloader/storage-and-registry" },
      ]),
      "/services/connectors/": group("Connectors", "/services/connectors/", [
        { text: "Connectors host", link: "/services/connectors/" },
        { text: "The Twitch adapter", link: "/services/connectors/twitch/adapter" },
        { text: "Twitch channel controls", link: "/services/connectors/twitch/channel-controls" },
        { text: "OBS control", link: "/services/connectors/obs/" },
        { text: "The OBS adapter", link: "/services/connectors/obs/adapter" },
        { text: "Chat command dispatcher", link: "/services/connectors/chat/chat-commands" },
        { text: "Chat moderation", link: "/services/connectors/chat/moderation" },
        { text: "Companion gateway", link: "/services/connectors/companion/gateway" },
        { text: "Local endpoints and the companion bridge", link: "/services/connectors/companion/local-endpoints" },
        { text: "Adding a platform integration", link: "/services/connectors/adding-a-platform" },
      ]),
      "/services/db/": group("Database proxy", "/services/db/", [
        { text: "Overview", link: "/services/db/" },
        { text: "Analytics", link: "/services/db/analytics" },
        { text: "Stream sessions", link: "/services/db/stream-sessions" },
        { text: "Viewer facts", link: "/services/db/viewer-facts" },
      ]),
      "/services/scene-manager/": group("Scene manager", "/services/scene-manager/", [
        { text: "Overview", link: "/services/scene-manager/" },
        { text: "Scene documents", link: "/services/scene-manager/scene-documents" },
        { text: "Composition preview", link: "/services/scene-manager/composition-preview" },
        { text: "Widget status reports", link: "/services/scene-manager/widget-events" },
        { text: "Widget storage", link: "/services/scene-manager/widget-storage" },
        { text: "Asset delivery", link: "/services/scene-manager/asset-delivery" },
      ]),
      "/services/message-bus/": group("Message bus", "/services/message-bus/", [
        { text: "Message bus", link: "/services/message-bus/" },
      ]),
      "/services/edge/": group("Edge", "/services/edge/", [{ text: "Edge", link: "/services/edge/" }]),
      "/services/orchestrator/": group("Orchestrator", "/services/orchestrator/", [
        { text: "Orchestrator", link: "/services/orchestrator/" },
      ]),
      "/services/workflow/": group("Workflow engine", "/services/workflow/", [
        { text: "Workflow Engine", link: "/services/workflow/" },
        { text: "Workflow Schema", link: "/services/workflow/schema" },
        { text: "Execution Model", link: "/services/workflow/execution" },
        { text: "Task Types", link: "/services/workflow/tasks" },
        { text: "Expression Resolution", link: "/services/workflow/expressions" },
        { text: "Workflow API", link: "/services/workflow/api" },
        { text: "Examples", link: "/services/workflow/examples" },
      ]),
      "/libraries/": [
        {
          text: "Libraries",
          link: "/libraries/",
          items: [
            { text: "Overview", link: "/libraries/" },
            { text: "Runtime", link: "/libraries/runtime" },
            { text: "Logging", link: "/libraries/logging" },
            { text: "Configuration", link: "/libraries/configuration" },
            { text: "CloudEvents client", link: "/libraries/cloudevents" },
            { text: "Clients", link: "/libraries/clients" },
            { text: "Module SDK", link: "/libraries/module-sdk" },
            { text: "Widget host", link: "/libraries/widget-host" },
            { text: "Contract runtimes", link: "/libraries/contract-runtimes" },
            { text: "Common utilities", link: "/libraries/common-utilities" },
          ],
        },
      ],
      "/contracts/": [
        {
          text: "Contracts",
          link: "/contracts/",
          items: [
            { text: "Overview", link: "/contracts/" },
            { text: "The contract standard", link: "/contracts/standard" },
            { text: "CloudEvents", link: "/contracts/cloudevents/" },
            { text: "Message contracts", link: "/contracts/cloudevents/message-contracts" },
            { text: "Streaming platform events", link: "/contracts/cloudevents/platform-events" },
            { text: "Command and action execution", link: "/contracts/cloudevents/command-execution" },
            { text: "Twitch API commands", link: "/contracts/cloudevents/twitch-api-commands" },
            { text: "Engine control subjects", link: "/contracts/cloudevents/engine-control" },
            { text: "Engine-internal subjects", link: "/contracts/cloudevents/engine-subjects" },
            { text: "Event rules", link: "/contracts/event-rules" },
            { text: "Categories", link: "/contracts/categories" },
            { text: "Platform gateway contract", link: "/contracts/platform-gateway" },
            { text: "Companion gateway module requests", link: "/contracts/companion-module-requests" },
            { text: "Module Format", link: "/contracts/module-manifest/" },
            { text: "Module manifest: triggers", link: "/contracts/module-manifest/triggers" },
            { text: "Module manifest: trigger fields", link: "/contracts/module-manifest/trigger-fields" },
            { text: "Module manifest: offering an entry", link: "/contracts/module-manifest/offering-entries" },
            { text: "Module manifest: actions and commands", link: "/contracts/module-manifest/actions-and-commands" },
            { text: "Module manifest: widgets and themes", link: "/contracts/module-manifest/widgets-and-themes" },
            {
              text: "Module manifest: resources and settings",
              link: "/contracts/module-manifest/resources-and-settings",
            },
            { text: "Module manifest: tasks and deadlines", link: "/contracts/module-manifest/tasks-and-deadlines" },
            {
              text: "Module manifest: permissions and integrations",
              link: "/contracts/module-manifest/permissions-and-integrations",
            },
            { text: "Engine integrity: modules request, the engine acts", link: "/contracts/engine-integrity" },
          ],
        },
      ],
      "/operations/": [
        {
          text: "Operations",
          items: [
            { text: "Deploying the engine", link: "/operations/deployment" },
            { text: "Releases", link: "/operations/releases" },
            { text: "Event names in stored data", link: "/operations/canonical-event-names" },
            { text: "Docs site", link: "/operations/docs-site" },
          ],
        },
      ],
    },
  },
});
