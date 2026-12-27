import { themes as prismThemes } from "prism-react-renderer";
import type { AllContent, Config, PluginContentLoadedActions } from "@docusaurus/types";
import type { LoadedContent } from "@docusaurus/plugin-content-docs";
import type * as Preset from "@docusaurus/preset-classic";
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";

// Read-only git, returning "" outside a checkout so every caller below has a
// plain string to work with.
const git = (args: string[]): string => {
  try {
    return execFileSync("git", args, { stdio: ["ignore", "pipe", "ignore"] })
      .toString()
      .trim();
  } catch {
    return "";
  }
};

// Build freshness stamp ("<YYYY-MM-DD HH:MM> UTC · <short-sha>"), appended to
// the footer copyright so the deployed docs reveal when/from-what they built.
const buildStamp = (() => {
  const sha =
    git(["rev-parse", "--short", "HEAD"]) ||
    process.env.GITHUB_SHA?.slice(0, 9) ||
    "dev";
  return `${new Date().toISOString().slice(0, 16).replace("T", " ")} UTC · ${sha}`;
})();

const siteUrl = "https://bowrain.cloud";

// URL of the kapi/neokapi docs site, used for cross-site links.
// Defaults to the GitHub Pages production URL; override via env var locally
// to point at a localhost build of the kapi site.
const KAPI_WEB_SITE = process.env.KAPI_WEB_SITE || "https://neokapi.github.io/";

// URL of the Bowrain marketing landing page (the bowrain-web Vite app that sits
// at the apex root, with these docs one level deeper at /docs/). The top-left
// navbar logo links here so it navigates back out to the product landing page;
// override via env var locally to point at a localhost build of the bowrain site.
const BOWRAIN_WEB_SITE =
  process.env.BOWRAIN_WEB_SITE || "https://bowrain.cloud/";

// PR previews are served from /web/prs/<N>/bowrain/docs/ (see baseUrl below);
// production sits at /docs/ on the apex (https://bowrain.cloud/docs/).
const docsBaseUrl = process.env.DOCS_BASE_URL ?? "/docs/";

// The site ships on two channels. Production is built from the `docs/stable`
// branch, which a GA release moves to its tag, and serves at /docs/; every push
// to main builds the same site at /docs/next/. $DOCS_CHANNEL names which build
// this is and defaults to "next", so a local build and a PR preview both carry
// the banner and the switch.
const channel = process.env.DOCS_CHANNEL === "stable" ? "stable" : "next";

// Versions come from this checkout's tags: the nearest bowrain tag describes
// what the tree contains, the newest GA tag names the stable channel. The env
// overrides cover a build with no tags to read (a fork, a shallow clone), and
// with neither a tag nor an override the channel control stays off the page
// rather than naming a blank version.
const channelVersion = (
  process.env.DOCS_CHANNEL_VERSION ||
  git(["describe", "--tags", "--abbrev=0", "--match", "bowrain-v[0-9]*"])
).replace(/^bowrain-v/, "");
// After a GA release, main's nearest tag is that GA tag, so the next channel
// describes the following minor until its first release candidate is tagged.
// A prerelease tag names the channel version as it is.
const describedVersion = channelVersion;
const channelIsPrerelease = /-/.test(describedVersion);
const nextMinor = (v: string): string => {
  const m = /^(\d+)\.(\d+)\.\d+$/.exec(v);
  return m ? `${m[1]}.${Number(m[2]) + 1}.0` : v;
};
const channelVersionShown =
  channel === "next" && describedVersion && !channelIsPrerelease
    ? nextMinor(describedVersion)
    : describedVersion;

const stableVersion = (
  process.env.DOCS_STABLE_VERSION ||
  git(["tag", "--list", "bowrain-v[0-9]*", "--sort=-v:refname"])
    .split("\n")
    .map((tag) => tag.trim())
    .find((tag) => /^bowrain-v\d+\.\d+\.\d+$/.test(tag)) ||
  ""
).replace(/^bowrain-v/, "");

const docsChannel =
  channelVersionShown && stableVersion
    ? {
        channel,
        version: channelVersionShown,
        prerelease: channelIsPrerelease,
        stableVersion,
        stableUrl: `${siteUrl}/docs/`,
        nextUrl: `${siteUrl}/docs/next/`,
        installTo: "/installation",
      }
    : undefined;

// Cookieless analytics (pageviews + app CTA clicks; see
// src/clientModules/analytics.ts and @neokapi/docs-shared). Key-gated: with no
// POSTHOG_KEY at build time — local dev, fork builds, PR previews — the client
// module never initializes and no analytics code loads. The host defaults to
// the PostHog EU ingestion endpoint. PR previews are keyless in CI; the /prs/
// base-path marker additionally tags any keyed preview build as "preview".
const posthogKey = process.env.POSTHOG_KEY ?? "";
const posthogHost = process.env.POSTHOG_HOST ?? "https://eu.i.posthog.com";
const analyticsEnvironment = docsBaseUrl.includes("/prs/") ? "preview" : "prod";

// The approved sentences live in packaging/product-lines.json, which kapi reads
// and checks on every PR. It has no reader for this file.
const productLines = JSON.parse(
  fs.readFileSync(path.join(__dirname, "../../../packaging/product-lines.json"), "utf8"),
) as { bowrain: { line: string } };

const config: Config = {
  title: "Bowrain",
  tagline: productLines.bowrain.line,
  favicon: "img/favicon.png",

  url: siteUrl,
  // The bowrain-web Vite app sits at the apex root (https://bowrain.cloud/);
  // this Docusaurus instance lives one level deeper at /docs/. PR previews are
  // served from /web/prs/<N>/bowrain/docs/ instead, so the deploy workflow
  // overrides the base path via DOCS_BASE_URL — without it, a preview build
  // would bake the production prefix and 404 every asset.
  baseUrl: docsBaseUrl,

  // The stable channel is the canonical copy of every page, so the next channel
  // carries `noindex, nofollow` and a search engine ranks one of the two. The
  // qps pseudo-locale is kept out of the index the same way, for the same
  // reason. A PR preview is a next build and is covered by this as well.
  noIndex: channel === "next",

  organizationName: "neokapi",
  projectName: "neokapi",
  trailingSlash: false,

  // Source-locale links are strict. Generated target locales warn about broken
  // links and fall back to English for missing pages, so translation drift cannot
  // block a source change (CLAUDE.md). The root recipe generates i18n/nb/;
  // never hand-edit it.
  //
  // Docusaurus sets DOCUSAURUS_CURRENT_LOCALE for each build. Markdown link and
  // image checks use the same policy below.
  onBrokenLinks:
    (process.env.DOCUSAURUS_CURRENT_LOCALE ?? "en") === "en" ? "throw" : "warn",

  i18n: {
    defaultLocale: "en",
    // nb is NOT listed. Docusaurus builds every locale in `locales` and, with no
    // Norwegian content, would emit the English pages at /docs/nb/ while the
    // switcher advertised them as Norwegian. That is the defect the apex router
    // had on the landing side, reintroduced one level down. nb returns here in
    // the change that starts producing Norwegian docs.
    locales: ["en", "qps", "qpa"],
    localeConfigs: {
      en: { label: "English" },
      // The pseudo-locale probe. Its own label is written in the pseudo
      // alphabet, so the switcher demonstrates the transformation it selects:
      // a reader who cannot parse this entry has learned what the build does
      // before clicking it. htmlLang stays "en" because the text IS English,
      // mangled — telling a screen reader or a translator otherwise would be a
      // lie, and qps is noindex so no crawler acts on it.
      qps: { label: "Ṕšéüḋö Éñĝĺîšĥ", htmlLang: "en" },
      // The pseudo-ai locale the dogfood loop drafts, labelled the way qpa
      // writes text: marks below the letter, and "(AI)" to tell it from qps.
      // It is a probe like qps, so the nb argument above does not hold: until
      // i18n/qpa/ has content its pages show the English source.
      qpa: { label: "P̣ṣẹụḍọ Ẹṇg̣ḷịṣḥ (AI)", htmlLang: "en" },
    },
  },

  customFields: {
    docsChannel,
    // The commit the evidence links on the connector maturity page point at.
    sourceRevision: git(["rev-parse", "HEAD"]) || process.env.GITHUB_SHA || "main",
    kapiWebSite: KAPI_WEB_SITE,
    // Offload walkthrough videos to the shared CDN (Cloudflare R2) when
    // configured — empty DOCS_CDN_URL keeps them same-origin (the default). This
    // site has no wasm/models; only ThemedVideo reads these. See the kapi config
    // and web/docs/contribute/implementation/repo/cdn-assets.md.
    cdnBaseUrl: process.env.DOCS_CDN_URL ?? "",
    cdnSitePrefix: "bowrain",
    cdnWasmVersion: process.env.DOCS_CDN_VERSION ?? "dev",
    posthogKey,
    posthogHost,
    analyticsEnvironment,
  },

  // Cookieless analytics: pageviews + app CTA clicks (key-gated no-op without
  // POSTHOG_KEY).
  clientModules: ["./src/clientModules/analytics.ts"],

  markdown: {
    mermaid: true,
    hooks: {
      onBrokenMarkdownLinks: "warn",
      onBrokenMarkdownImages: "warn",
    },
  },

  themes: ["@docusaurus/theme-mermaid"],

  presets: [
    [
      "classic",
      {
        docs: {
          path: "docs",
          routeBasePath: "/",
          sidebarPath: "./sidebars.ts",
          editUrl:
            "https://github.com/neokapi/neokapi/tree/main/bowrain/web/docs/",
        },
        blog: false,
        theme: {
          customCss: "./src/css/custom.css",
        },
      } satisfies Preset.Options,
    ],
  ],

  plugins: [
    // The index of the search in the menu (src/theme/SearchBar.tsx).
    [
      "@neokapi/docs-shared/search/plugin.mjs",
      { internals: { paths: ["developer"], label: "Developers" } },
    ],
    // This site publishes user-facing documentation only: getting started, the
    // product, the CLI, walkthroughs and developer setup. The engineering
    // architecture set that used to live at /architecture-decisions/* and
    // /notes/* is no longer published. Those routes were indexed, so each one
    // redirects to the user-facing page that covers the same ground rather
    // than 404ing.
    [
      "@docusaurus/plugin-client-redirects",
      {
        redirects: [
          { from: "/server/project-map", to: "/server/documents" },
          { from: "/server/project-overview", to: "/server/documents" },
          { from: "/server/collaboration", to: "/server/documents" },
          { from: "/server/web-overview", to: "/finding-your-way" },
          { from: "/server/getting-started", to: "/quickstart" },
          { from: "/server/installation", to: "/server/overview" },
          { from: "/server/walkthroughs", to: "/quickstart" },
          { from: "/server/publish-on-brand", to: "/quickstart" },
          { from: "/developer/release", to: "/developer/local-development" },
          { from: "/architecture-decisions/index", to: "/developer/server" },
          { from: "/architecture-decisions/001-vision-and-modules", to: "/developer/server" },
          {
            from: "/architecture-decisions/002-authentication-and-workspaces",
            to: "/server/workspaces",
          },
          { from: "/architecture-decisions/003-permissions", to: "/server/permissions" },
          { from: "/architecture-decisions/004-content-store", to: "/developer/content-store" },
          { from: "/architecture-decisions/005-streams", to: "/developer/content-store" },
          {
            from: "/architecture-decisions/006-graph-concept-storage",
            to: "/getting-started/the-context-graph",
          },
          {
            from: "/architecture-decisions/007-media-and-blob-storage",
            to: "/developer/content-store",
          },
          { from: "/architecture-decisions/008-connector-system", to: "/developer/connectors" },
          { from: "/architecture-decisions/009-sync-protocol", to: "/connect" },
          {
            from: "/architecture-decisions/010-bowrain-cli-and-project-model",
            to: "/connect",
          },
          { from: "/architecture-decisions/011-rest-api", to: "/developer/server" },
          { from: "/architecture-decisions/012-distributed-event-bus", to: "/developer/events" },
          { from: "/architecture-decisions/013-automation-engine", to: "/server/automation" },
          { from: "/architecture-decisions/014-translator-workflow", to: "/server/review" },
          { from: "/architecture-decisions/015-server-ai-operations", to: "/server/translation-editor" },
          { from: "/architecture-decisions/016-bravo-agent", to: "/finding-your-way" },
          { from: "/architecture-decisions/017-bowrain-apps", to: "/server/desktop-app" },
          {
            from: "/architecture-decisions/018-billing-and-plans",
            to: "/server/billing-and-credits",
          },
          {
            from: "/architecture-decisions/019-correction-learning-loop",
            to: "/server/context-voice",
          },
          {
            from: "/architecture-decisions/020-governance-audit-rollback",
            to: "/server/security-and-privacy",
          },
          {
            from: "/architecture-decisions/021-brand-knowledge-graph",
            to: "/getting-started/the-context-graph",
          },
          {
            from: "/architecture-decisions/022-convergence-as-a-service",
            to: "/server/staying-up-to-date",
          },
          { from: "/notes/index", to: "/developer/server" },
          { from: "/notes/admin-control-plane", to: "/server/configuration" },
          { from: "/notes/automation-run-visibility", to: "/server/automation" },
          { from: "/notes/voice-data-model", to: "/server/context-voice" },
          { from: "/notes/bravo-agent-implementation", to: "/finding-your-way" },
          { from: "/notes/cli-commands-reference", to: "/connect" },
          { from: "/notes/connector-interfaces", to: "/developer/connectors" },
          { from: "/notes/content-store-schema", to: "/developer/content-store" },
          { from: "/notes/entity-term-extraction", to: "/server/terminology" },
          { from: "/notes/graph-store-schema", to: "/getting-started/the-context-graph" },
          { from: "/notes/knowledge-graph-data-model", to: "/getting-started/the-context-graph" },
          { from: "/notes/media-asset-storage", to: "/developer/content-store" },
          { from: "/notes/observability", to: "/server/configuration" },
          { from: "/notes/sync-protocol", to: "/connect" },
          { from: "/notes/translation-job-queue", to: "/server/automation" },
          { from: "/notes/translator-workflow", to: "/server/review" },
          // The recipe's `hooks:` block was retired in favour of
          // `automations:`, which the automation page documents.
          { from: "/cli/flows/hooks", to: "/server/automation" },
          // Flows are a part of the automation page, with the rules that run them.
          { from: "/server/flows", to: "/server/automation" },
          // The command line section is "Connect a repository", which covers what
          // a connected project adds. The kapi site documents kapi itself.
          { from: "/cli/overview", to: "/connect" },
          { from: "/cli/project-model", to: "/connect" },
          { from: "/cli/mcp", to: "/connect/mcp" },
          { from: "/cli/commands/init", to: "/connect/commands" },
          { from: "/cli/commands/status", to: "/connect/commands" },
          { from: "/cli/commands/diff", to: "/connect/commands" },
          { from: "/cli/commands/pull", to: "/connect/push-and-pull" },
          { from: "/cli/commands/push", to: "/connect/push-and-pull" },
          { from: "/cli/commands/up", to: "/connect/commands" },
          { from: "/cli/commands/run", to: "/connect/commands" },
          { from: "/cli/commands/auth", to: "/connect/commands" },
          { from: "/cli/commands/config", to: "/connect/commands" },
          { from: "/cli/commands/workspace", to: "/connect/commands" },
          { from: "/cli/commands/plugins", to: "/connect/commands" },
          { from: "/cli/flows/overview", to: "/server/automation" },
          { from: "/cli/flows/custom-flows", to: "/server/automation" },
          { from: "/cli/ci/overview", to: "/connect/ci" },
          { from: "/cli/ci/gitlab", to: "/connect/gitlab" },
          { from: "/cli/ci/github-app", to: "/connect/github-app" },
          { from: "/cli/use-cases/github-actions", to: "/connect/github-actions" },
          { from: "/cli/use-cases/brand-terminology-ci", to: "/connect/ci" },
          { from: "/cli/use-cases/website-translation", to: "/connect" },
          { from: "/cli/use-cases/source-prep", to: "/connect/ci" },
          { from: "/walkthroughs/bowrain-getting-started", to: "/connect" },
          { from: "/walkthroughs/bowrain-auth", to: "/connect/commands" },
          { from: "/walkthroughs/bowrain-automation", to: "/connect" },
          { from: "/server/connectors/kapi", to: "/connect" },
          // The hub the product calls Context was documented as Brand while the
          // app still routed /brand. The pages now carry the mechanism's name —
          // the context graph and the voice profiles on it — and brand is the
          // label most workspaces give their default profile. The old slugs were
          // linked and indexed, so they resolve rather than 404.
          { from: "/server/brand", to: "/server/context" },
          { from: "/server/brand-scan", to: "/server/context-scan" },
          { from: "/server/voice", to: "/server/context-voice" },
          // The file-wide operations (pseudo-translate, bulk reuse, AI draft)
          // are documented on the editor page; the surface itself is one
          // switch away from the editor in the app.
          { from: "/server/pre-process", to: "/server/translation-editor" },
        ],
      },
    ],
    // The name and the address of every page, by its id, for the overview
    // (src/pages/index.tsx). A name is the one the menu shows, in the language
    // of the build.
    function pageNames() {
      return {
        name: "page-names",
        allContentLoaded({
          allContent,
          actions,
        }: {
          allContent: AllContent;
          actions: PluginContentLoadedActions;
        }) {
          const { loadedVersions } = allContent["docusaurus-plugin-content-docs"]
            .default as LoadedContent;
          actions.setGlobalData(
            Object.fromEntries(
              loadedVersions[0].docs.map((doc) => [
                doc.id,
                { label: doc.frontMatter.sidebar_label ?? doc.title, path: doc.permalink },
              ]),
            ),
          );
        },
      };
    },
    // @neokapi/docs-shared ships raw TS (main: src/index.ts). In this standalone
    // (non-workspace) docs build it resolves under node_modules/.pnpm, which
    // Docusaurus's babel-loader excludes by default — so its `export type {…}`
    // failed webpack parsing. Transpile that package explicitly via Docusaurus's
    // own JS loader. (The kapi docs build resolves docs-shared from packages/,
    // outside node_modules, so it doesn't need this.)
    function transpileDocsShared() {
      return {
        name: "transpile-docs-shared",
        configureWebpack(
          _config: unknown,
          isServer: boolean,
          {
            getJSLoader,
          }: {
            getJSLoader: (opts: {
              isServer: boolean;
            }) => import("webpack").RuleSetUseItem;
          },
        ): import("webpack").Configuration {
          return {
            module: {
              rules: [
                {
                  test: /\.tsx?$/,
                  include: [
                    /[\\/]@neokapi[\\/]docs-shared[\\/]/,
                    /[\\/]packages[\\/]docs-shared[\\/]/,
                  ],
                  use: [getJSLoader({ isServer })],
                },
              ],
            },
          };
        },
      };
    },
  ],

  themeConfig: {
    navbar: {
      title: "Bowrain",
      logo: {
        alt: "Bowrain",
        src: "img/logo.png",
        // The logo navigates back out to the Bowrain marketing landing page
        // (one level up from the docs), not to the docs root, which the "Overview"
        // item below opens. target _self keeps it in-tab.
        href: BOWRAIN_WEB_SITE,
        target: "_self",
      },
      items: [
        {
          // The overview of the docs (src/pages/index.tsx), which the logo does
          // not lead to.
          to: "/",
          label: "Overview",
          position: "left",
        },
        {
          type: "docSidebar",
          sidebarId: "gettingStartedSidebar",
          label: "Get started",
          position: "left",
        },
        {
          type: "docSidebar",
          sidebarId: "workSidebar",
          label: "Work in Bowrain",
          position: "left",
        },
        {
          type: "docSidebar",
          sidebarId: "manageSidebar",
          label: "Manage",
          position: "left",
        },
        {
          type: "docSidebar",
          sidebarId: "connectSidebar",
          label: "Connect",
          position: "left",
        },
        {
          type: "dropdown",
          label: "More",
          position: "left",
          items: [
            { type: "docSidebar", sidebarId: "selfHostingSidebar", label: "Self-hosting" },
            { type: "docSidebar", sidebarId: "forDevelopersSidebar", label: "Developers" },
            { type: "docSidebar", sidebarId: "architectureSidebar", label: "Architecture" },
          ],
        },
        {
          href: KAPI_WEB_SITE,
          label: "Neokapi & Kapi",
          position: "right",
        },
        {
          href: "https://github.com/neokapi/neokapi",
          position: "right",
          // Icon only, as on the neokapi docs (.header-github-link in custom.css).
          className: "header-github-link",
          "aria-label": "GitHub repository",
        },
        {
          // Switch between the stable channel at /docs/ and the next channel
          // at /docs/next/, keeping the reader on the page they are on
          // (src/components/DocsChannel). Renders nothing when the build found
          // no version to name.
          type: "custom-docsChannel",
          position: "right",
        },
        {
          // Same control the neokapi docs carry, icon-only via the shared
          // .navbar-locale-icon rule. Docusaurus rewrites the current path into
          // the chosen locale, so switching keeps the reader on the page they
          // were reading rather than dropping them at the docs root.
          type: "localeDropdown",
          position: "right",
          className: "navbar-locale-icon",
        },
      ],
    },
    footer: {
      style: "dark",
      links: [
        {
          title: "Bowrain",
          items: [
            { label: "Overview", to: "/" },
            { label: "Finding your way", to: "/finding-your-way" },
            { label: "Connectors", to: "/server/connectors" },
            { label: "Connector maturity", to: "/connector-maturity" },
            { label: "Connect a repository", to: "/connect" },
          ],
        },
        {
          title: "Framework",
          items: [{ label: "Neokapi & Kapi", href: KAPI_WEB_SITE }],
        },
        {
          title: "More",
          items: [
            { label: "GitHub", href: "https://github.com/neokapi/neokapi" },
            {
              label: "Homebrew Tap",
              href: "https://github.com/neokapi/homebrew-tap",
            },
          ],
        },
      ],
      copyright: `Copyright © ${new Date().getFullYear()} neokapi contributors. Built with Docusaurus. · built ${buildStamp}`,
    },
    prism: {
      theme: prismThemes.github,
      darkTheme: prismThemes.dracula,
      additionalLanguages: ["go", "protobuf", "yaml", "bash", "json"],
    },
    mermaid: {
      theme: { light: "neutral", dark: "dark" },
    },
  } satisfies Preset.ThemeConfig,
};

export default config;
