import { themes as prismThemes } from "prism-react-renderer";
import type { Config } from "@docusaurus/types";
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
  const sha = git(["rev-parse", "--short", "HEAD"]) || process.env.GITHUB_SHA?.slice(0, 9) || "dev";
  return `${new Date().toISOString().slice(0, 16).replace("T", " ")} UTC · ${sha}`;
})();

const siteUrl = "https://neokapi.github.io";

// This Docusaurus instance IS the neokapi site: in production it sits at the
// site root (/) of neokapi.github.io and its home page (src/pages/index.tsx)
// is the product landing page. (A separate Vite landing app previously
// occupied this root; it
// was retired and its content folded into the docs home — see
// src/components/home/.) Production serves at the site ROOT ("/") of
// neokapi.github.io; PR previews are instead served from
// /web/prs/<N>/neokapi/docs/ (the deploy step runs from the default branch and
// slots PR docs there), so the deploy workflow overrides the base path via
// DOCS_BASE_URL — without it, internal links would carry the wrong prefix
// and navigate out of the preview.
const baseUrl = process.env.DOCS_BASE_URL ?? "/";

// The site ships on two channels. Production is built from the `docs/stable`
// branch, which a GA release moves to its tag, and serves at the site root;
// every push to main builds the same site at /next/. $DOCS_CHANNEL names which
// build this is and defaults to "next", so a local build and a PR preview both
// carry the banner and the switch.
const channel = process.env.DOCS_CHANNEL === "stable" ? "stable" : "next";

// Versions come from this checkout's tags: the nearest kapi tag describes what
// the tree contains, the newest GA tag names the stable channel. The env
// overrides cover a build with no tags to read (a fork, a shallow clone), and
// with neither a tag nor an override the channel control stays off the page
// rather than naming a blank version.
const channelVersion = (
  process.env.DOCS_CHANNEL_VERSION ||
  git(["describe", "--tags", "--abbrev=0", "--match", "v[0-9]*"])
).replace(/^v/, "");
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
  git(["tag", "--list", "v[0-9]*", "--sort=-v:refname"])
    .split("\n")
    .map((tag) => tag.trim())
    .find((tag) => /^v\d+\.\d+\.\d+$/.test(tag)) ||
  ""
).replace(/^v/, "");

const docsChannel =
  channelVersionShown && stableVersion
    ? {
        channel,
        version: channelVersionShown,
        prerelease: channelIsPrerelease,
        stableVersion,
        stableUrl: `${siteUrl}/`,
        nextUrl: `${siteUrl}/next/`,
        installTo: "/kapi/get-started/installation#beta-channel",
      }
    : undefined;

// Cookieless analytics (pageviews only on this site; see
// src/clientModules/analytics.ts and @neokapi/docs-shared). Key-gated: with no
// POSTHOG_KEY at build time — local dev, fork builds, PR previews — the client
// module never initializes and no analytics code loads. The host defaults to
// the PostHog EU ingestion endpoint. PR previews are keyless in CI; the /prs/
// base-path marker additionally tags any keyed preview build as "preview".
const posthogKey = process.env.POSTHOG_KEY ?? "";
const posthogHost = process.env.POSTHOG_HOST ?? "https://eu.i.posthog.com";
const analyticsEnvironment = baseUrl.includes("/prs/") ? "preview" : "prod";

// Large immutable assets (the wasm engine, ONNX vision models, walkthrough
// videos) can be offloaded to an external CDN (S3 + CloudFront, cdn.<domain>) to
// keep the GitHub Pages artifact small and the deploy fast. An empty
// DOCS_CDN_URL — the default, and the local-dev case — leaves every asset
// same-origin, so nothing changes until the CDN is configured. DOCS_CDN_VERSION
// cache-busts the per-build wasm under /kapi/wasm/<version>/ and is set only on
// push-to-main (where CI publishes that sha's wasm); empty on PRs/local, so the
// playground serves wasm same-origin (see KapiPlayground/config.ts).
const cdnBaseUrl = process.env.DOCS_CDN_URL ?? "";
const cdnWasmVersion = process.env.DOCS_CDN_VERSION ?? "dev";

// ICU4X (the `icu` npm package, used by the Segmentation Lab) loads its wasm via
// a hardcoded `new URL('icu_capi.wasm', import.meta.url)` — no wasmPaths-style
// override like onnxruntime-web. When the CDN is enabled we rewrite that asset's
// URL to the CDN at build time (cdnIcuWasm plugin); pin the package version so
// the path is immutable and cache-busts on an icu bump. Publish the file with
// `make publish-cdn-icu`.
const icuVersion = (() => {
  // `icu`'s package.json `exports` only declares the "import" entry, so
  // require.resolve("icu") throws ERR_PACKAGE_PATH_NOT_EXPORTED. Read the
  // manifest by path instead (the pnpm node_modules/icu symlink), trying the
  // config dir then the cwd.
  const bases = [typeof __dirname !== "undefined" ? __dirname : "", process.cwd()].filter(Boolean);
  for (const base of bases) {
    try {
      const pkg = path.join(base, "node_modules", "icu", "package.json");
      return JSON.parse(fs.readFileSync(pkg, "utf8")).version as string;
    } catch {
      /* try the next base */
    }
  }
  return "0";
})();

// Vision Lab ONNX model-set version. Pinned in the committed web/models.version
// so bumping it is a reviewable PR diff: that PR's preview then loads the models
// from /kapi/models/vision/<version>/ on the CDN (publish the set there once
// with `make publish-cdn-vision-models`). $DOCS_VISION_MODELS_VERSION overrides
// it for ad-hoc builds. Falls back to "v1" if the file is somehow unreadable.
const cdnModelsVersion = (() => {
  if (process.env.DOCS_VISION_MODELS_VERSION) return process.env.DOCS_VISION_MODELS_VERSION;
  try {
    return fs.readFileSync(path.join(__dirname, "models.version"), "utf8").trim() || "v1";
  } catch {
    return "v1";
  }
})();

// Source-locale integrity is strict; target-locale drift only warns. Applied to
// every link-integrity setting below, so one policy governs them all.
const linkIntegrity = (process.env.DOCUSAURUS_CURRENT_LOCALE ?? "en") === "en" ? "throw" : "warn";

// Whether the eval dashboards appear in the navbar.
//
// Off keeps every page reachable by URL and out of the top-level menu, which is
// what a visitor sees first. The dashboards publish measurements taken against
// real models, and several carry datasets that are older than the code they
// describe; a menu entry invites a reader to treat all of them as current.
//
// A boolean rather than deleting the entry: the grouping below is the thing
// that was hard to get right, and it stays type-checked while hidden.
const showEvalDashboards = false;

// The tagline lives in brand.json rather than here, so kapi governs it. This
// file is TypeScript and kapi has no reader for it; brand.json is content in a
// format it reads, declared as a collection and checked on every PR. Reading a
// sibling file at config-eval time is the same thing models.version does below.
const brand = JSON.parse(fs.readFileSync(path.join(__dirname, "brand.json"), "utf8")) as {
  tagline: string;
};

// The locales one build covers. Docusaurus builds them one after another, and
// each costs as much as the first, so a pull request that changes no
// translation input builds the source locale alone (DOCS_LOCALES=en, set by
// docs-kapi.yml). Unset, every locale builds, as on main and locally.
const allLocales = ["en", "nb", "qps", "qpa"];
const docsLocales = (process.env.DOCS_LOCALES ?? allLocales.join(","))
  .split(",")
  .map((locale) => locale.trim())
  .filter(Boolean);
if (!docsLocales.includes("en") || docsLocales.some((locale) => !allLocales.includes(locale))) {
  throw new Error(
    `DOCS_LOCALES must list "en" and only ${allLocales.join(", ")}; got "${process.env.DOCS_LOCALES}"`,
  );
}

const config: Config = {
  title: "neokapi",
  tagline: brand.tagline,
  favicon: "img/favicon.png",

  url: siteUrl,
  baseUrl,

  // The stable channel is the canonical copy of every page, so the next channel
  // carries `noindex, nofollow` and a search engine ranks one of the two. The
  // qps pseudo-locale is kept out of the index the same way, for the same
  // reason. A PR preview is a next build and is covered by this as well.
  noIndex: channel === "next",

  organizationName: "neokapi",
  projectName: "neokapi",
  trailingSlash: false,

  // Source-locale integrity is strict; target-locale drift only warns.
  //
  // `web/i18n/<lang>/` is a build artefact — generated by the dogfood recipe
  // from the English source, never hand-authored. So a source-side page rename
  // leaves the generated target copies briefly pointing at the old filename.
  // That is ordinary, continuous translation lag, and per CLAUDE.md ("Target-
  // language drift must never block the build") it must not fail a build: the
  // target locale falls back to source until it is regenerated.
  //
  // A single global "throw" made exactly that fail. Renaming an AD in #1444
  // broke the nb build on four generated links while en built clean — a source
  // change blocked by its own translations not having caught up.
  //
  // Docusaurus builds one locale per invocation and exposes which via
  // DOCUSAURUS_CURRENT_LOCALE, so the policy can be expressed directly. English
  // stays strict: a broken link in the source IS a defect and should stop the
  // build.
  onBrokenLinks: linkIntegrity,

  i18n: {
    defaultLocale: "en",
    locales: docsLocales,
    localeConfigs: {
      en: { label: "English" },
      nb: { label: "Norsk (bokmål)", htmlLang: "nb" },
      // The pseudo-locale probe. Its label is written in the pseudo alphabet, so
      // the switcher demonstrates the transformation it selects: a reader who
      // cannot parse this entry has learned what the build does before clicking
      // it. htmlLang stays "en" because the text IS English, mangled — telling a
      // screen reader otherwise would be a lie.
      qps: { label: "Ṕšéüḋö Éñĝĺîšĥ", htmlLang: "en" },
      // The pseudo-ai locale, drafted by the dogfood loop through the whole AI
      // path. Its label is written the way qpa writes text, with the marks
      // below the letter (core/pseudo's qpa style), and "(AI)" tells it apart
      // from qps. Its pages are English with marks added, so htmlLang is "en".
      // When web/i18n/qpa/ is partial or absent, its pages fall back to the
      // English source, and link problems only warn (linkIntegrity above).
      qpa: { label: "P̣ṣẹụḍọ Ẹṇg̣ḷịṣḥ (AI)", htmlLang: "en" },
    },
  },

  customFields: {
    sourceRevision: git(["rev-parse", "HEAD"]) || process.env.GITHUB_SHA || "main",
    docsChannel,
    cdnBaseUrl,
    cdnSitePrefix: "kapi",
    cdnWasmVersion,
    cdnModelsVersion,
    posthogKey,
    posthogHost,
    analyticsEnvironment,
  },

  // Cookieless pageview analytics (key-gated no-op without POSTHOG_KEY).
  clientModules: ["./src/clientModules/analytics.ts"],

  markdown: {
    mermaid: true,
    hooks: {
      onBrokenMarkdownLinks: linkIntegrity,
      onBrokenMarkdownImages: linkIntegrity,
    },
  },

  themes: ["@docusaurus/theme-mermaid"],

  plugins: [
    // Redirects for pages merged or moved by the desktop-first docs revamp:
    // the Projects concept page absorbs "Projects vs ad-hoc" + "Modes &
    // bindings", and "Use with Claude" absorbs the skills + MCP pages.
    [
      "@docusaurus/plugin-client-redirects",
      {
        redirects: [
          { from: "/kapi/get-started/project-vs-adhoc", to: "/kapi/projects" },
          {
            from: "/kapi/desktop/recipes/review-what-your-assistant-noticed",
            to: "/kapi/desktop/recipes/review-your-assistants-suggestions",
          },
          // The engine service is retired; the channels an application drives
          // kapi through are listed on the scripting contract.
          { from: "/reference/engine-service", to: "/reference/cli-contract" },
          { from: "/kapi/modes", to: "/kapi/projects" },
          { from: "/kapi/get-started/use-with-skills", to: "/kapi/get-started/use-with-claude" },
          { from: "/kapi/get-started/use-with-mcp", to: "/kapi/get-started/use-with-claude" },
          // The Models & Providers lab was removed (it demonstrated provider
          // APIs, not neokapi functionality); provider setup lives in the
          // Use-with-Claude/models docs. The labs overview that mapped the
          // remaining explorers became the learning labs index at /learn,
          // which lists the explorers at its foot.
          { from: "/lab/models", to: "/learn" },
          { from: "/labs", to: "/learn" },
          // The engine explorers are labs now (series 4 of /learn), each with
          // the same player, poster and chapters as the rest.
          { from: "/lab", to: "/learn/flow-workspace" },
          { from: "/lab/segmentation", to: "/learn/segmentation" },
          { from: "/lab/convert", to: "/learn/conversion" },
          { from: "/lab/structure", to: "/learn/structure" },
          { from: "/lab/vision", to: "/learn/vision" },
          { from: "/lab/media", to: "/learn/media" },
          { from: "/playground-cli", to: "/learn/free-terminal" },
          { from: "/kbf-lab", to: "/learn/kbf-anatomy" },
          // The file-format vocabulary rename (.klf → .kbf → .kbf.json, .klz → .kpz):
          // the *format* is a hard rename with no back-compat, but the
          // published doc URLs are indexed, so the old routes redirect. These
          // "klf" strings are historical route names, not live vocabulary.
          // Both the .klf-era routes and the /reference/kbf/* routes that
          // replaced them now land in /reference/serialization/*, which covers
          // the whole format family rather than the content bundle alone.
          // Redirected straight to the final target rather than chained, so an
          // old inbound link costs one hop.
          { from: "/reference/klf/overview", to: "/reference/serialization/overview" },
          { from: "/reference/klf/spec", to: "/reference/serialization/content-bundle" },
          { from: "/reference/klf/examples", to: "/reference/serialization/content-bundle" },
          { from: "/reference/klf/vs-xliff", to: "/reference/serialization/choosing" },
          { from: "/reference/klf/package", to: "/reference/serialization/project-archive" },
          { from: "/reference/kbf/overview", to: "/reference/serialization/overview" },
          // spec and examples merge: the schema page now carries the worked
          // example, per "spec + annotated example" on one page.
          { from: "/reference/kbf/spec", to: "/reference/serialization/content-bundle" },
          { from: "/reference/kbf/examples", to: "/reference/serialization/content-bundle" },
          { from: "/reference/kbf/vs-xliff", to: "/reference/serialization/choosing" },
          { from: "/reference/kbf/package", to: "/reference/serialization/project-archive" },
          { from: "/reference/formats/klf", to: "/reference/formats/kbf" },
          { from: "/klf-lab", to: "/learn/kbf-anatomy" },
          { from: "/klf-tests", to: "/kbf-tests" },
          {
            from: "/contribute/architecture/025-klf-package",
            to: "/contribute/architecture/multilingual/content-packages",
          },
          // The Okapi-parity dashboard was retired with the bridge's product
          // surface (#1073). /format-maturity carries the quality story now, so
          // external inbound links land there instead of 404ing.
          { from: "/parity", to: "/format-maturity" },
          { from: "/parity/fixtures", to: "/format-maturity" },
          // The bridge-specific protocol note became the versioned, plugin-wide
          // protocol v1 specification (#1073 D2).
          {
            from: "/contribute/notes-internal/plugin-bridge-protocol",
            to: "/contribute/implementation/engine/plugin-protocol-v1",
          },
          // The bridge's own page folded into the plugin overview, where it is
          // the canonical Mode-C entry under "Standard plugins".
          { from: "/contribute/java-bridge", to: "/contribute/plugins" },
          // The product-vocabulary rename (translation memory → content memory,
          // termbase/glossary → terms; #1462) and the de-localization of the
          // framing (#1463). The published routes are indexed, so every retired
          // page keeps a redirect. The "tm"/"termbase"/"localization" strings
          // below are historical route names, not live vocabulary.
          { from: "/framework/translation-memory", to: "/framework/content-memory" },
          { from: "/framework/glossary", to: "/framework/concepts" },
          {
            from: "/kapi/recipes/tm-termbase-storage",
            to: "/kapi/recipes/memory-and-terms-storage",
          },
          {
            from: "/kapi/recipes/pre-translate-with-tm",
            to: "/kapi/recipes/pre-translate-from-memory",
          },
          { from: "/kapi/recipes/localize-media", to: "/kapi/recipes/translate-media" },
          {
            from: "/kapi/recipes/gate-localization-in-ci",
            to: "/kapi/recipes/ship-gates-and-ci",
          },
          // The page at the old `qa-checks` slug documented the deterministic
          // rules and is now Rule-based checks. The published route is indexed,
          // so it redirects. The registered tool is still `qa`; only the page
          // name changed.
          { from: "/framework/checks/qa-checks", to: "/framework/checks/rule-checks" },
          // Same rename one level down: the terminology recipe is a checks
          // recipe, and its published route is indexed.
          {
            from: "/kapi/recipes/terminology-qa",
            to: "/kapi/recipes/terminology-checks",
          },
          // The architecture decisions are organized by area, one directory each,
          // and named for their subject. Every retired slug keeps a redirect
          // that points straight at the final route rather than chaining
          // through one that no longer exists: the series-numbered slugs
          // first, then the older numeric ones.
          {
            from: "/contribute/architecture/assurance/a-01-testing-and-documentation",
            to: "/contribute/architecture/assurance/testing-and-documentation",
          },
          {
            from: "/contribute/architecture/assurance/a-02-parity",
            to: "/contribute/architecture/assurance/parity",
          },
          {
            from: "/contribute/architecture/context/c-01-project-model",
            to: "/contribute/architecture/context/project-model",
          },
          {
            from: "/contribute/architecture/context/c-02-coordinates-and-governance",
            to: "/contribute/architecture/context/coordinates-and-governance",
          },
          {
            from: "/contribute/architecture/context/c-03-context-store-and-graph",
            to: "/contribute/architecture/context/context-store-and-graph",
          },
          {
            from: "/contribute/architecture/context/c-04-block-state-and-decisions",
            to: "/contribute/architecture/context/block-state-and-decisions",
          },
          {
            from: "/contribute/architecture/context/c-05-freshness",
            to: "/contribute/architecture/context/freshness",
          },
          {
            from: "/contribute/architecture/context/c-06-retrieval",
            to: "/contribute/architecture/context/retrieval",
          },
          {
            from: "/contribute/architecture/context/c-07-voice-profiles",
            to: "/contribute/architecture/context/voice-profiles",
          },
          {
            from: "/contribute/architecture/context/c-08-terms",
            to: "/contribute/architecture/context/terms",
          },
          {
            from: "/contribute/architecture/context/c-09-content-memory",
            to: "/contribute/architecture/context/content-memory",
          },
          {
            from: "/contribute/architecture/context/c-10-redaction",
            to: "/contribute/architecture/context/redaction",
          },
          {
            from: "/contribute/architecture/context/c-11-context-operations",
            to: "/contribute/architecture/context/context-operations",
          },
          {
            from: "/contribute/architecture/context/c-12-places",
            to: "/contribute/architecture/context/places",
          },
          {
            from: "/contribute/architecture/context/c-13-surface-profiles",
            to: "/contribute/architecture/context/surface-profiles",
          },
          {
            from: "/contribute/architecture/engine/e-01-processing-engine",
            to: "/contribute/architecture/engine/processing-engine",
          },
          {
            from: "/contribute/architecture/engine/e-02-format-system",
            to: "/contribute/architecture/engine/format-system",
          },
          {
            from: "/contribute/architecture/engine/e-03-tool-system",
            to: "/contribute/architecture/engine/tool-system",
          },
          {
            from: "/contribute/architecture/engine/e-04-flows-and-io-binding",
            to: "/contribute/architecture/engine/flows-and-io-binding",
          },
          {
            from: "/contribute/architecture/engine/e-05-plugin-system",
            to: "/contribute/architecture/engine/plugin-system",
          },
          {
            from: "/contribute/architecture/engine/e-06-execution-trust",
            to: "/contribute/architecture/engine/execution-trust",
          },
          {
            from: "/contribute/architecture/engine/e-07-model-providers",
            to: "/contribute/architecture/engine/model-providers",
          },
          {
            from: "/contribute/architecture/engine/e-08-document-structure-tiers",
            to: "/contribute/architecture/engine/document-structure-tiers",
          },
          {
            from: "/contribute/architecture/engine/e-09-the-change-contract",
            to: "/contribute/architecture/engine/the-change-contract",
          },
          {
            from: "/contribute/architecture/foundations/f-01-framework-and-modules",
            to: "/contribute/architecture/foundations/framework-and-modules",
          },
          {
            from: "/contribute/architecture/foundations/f-02-content-model",
            to: "/contribute/architecture/foundations/content-model",
          },
          {
            from: "/contribute/architecture/foundations/f-03-identity",
            to: "/contribute/architecture/foundations/identity",
          },
          {
            from: "/contribute/architecture/foundations/f-04-wire-schema",
            to: "/contribute/architecture/foundations/wire-schema",
          },
          {
            from: "/contribute/architecture/multilingual/m-01-bilingual-interop",
            to: "/contribute/architecture/multilingual/bilingual-interop",
          },
          {
            from: "/contribute/architecture/multilingual/m-02-segmentation",
            to: "/contribute/architecture/multilingual/segmentation",
          },
          {
            from: "/contribute/architecture/multilingual/m-03-multimodal-content",
            to: "/contribute/architecture/multilingual/multimodal-content",
          },
          {
            from: "/contribute/architecture/multilingual/m-04-math-and-equations",
            to: "/contribute/architecture/multilingual/math-and-equations",
          },
          {
            from: "/contribute/architecture/multilingual/m-05-prompts-and-batching",
            to: "/contribute/architecture/multilingual/prompts-and-batching",
          },
          {
            from: "/contribute/architecture/multilingual/m-06-content-packages",
            to: "/contribute/architecture/multilingual/content-packages",
          },
          {
            from: "/contribute/architecture/multilingual/m-07-metadata-i18n",
            to: "/contribute/architecture/multilingual/metadata-i18n",
          },
          {
            from: "/contribute/architecture/surfaces/s-01-kapi-cli",
            to: "/contribute/architecture/surfaces/kapi-cli",
          },
          {
            from: "/contribute/architecture/surfaces/s-02-kapi-desktop",
            to: "/contribute/architecture/surfaces/kapi-desktop",
          },
          {
            from: "/contribute/architecture/surfaces/s-03-agent-surfaces",
            to: "/contribute/architecture/surfaces/agent-surfaces",
          },
          {
            from: "/contribute/architecture/surfaces/s-04-toolbox",
            to: "/contribute/architecture/surfaces/toolbox",
          },
          {
            from: "/contribute/architecture/surfaces/s-05-i18n-runtime",
            to: "/contribute/architecture/surfaces/i18n-runtime",
          },
          {
            from: "/contribute/architecture/surfaces/s-06-visual-editor",
            to: "/contribute/architecture/surfaces/visual-editor",
          },
          {
            from: "/contribute/architecture/surfaces/s-07-context-centric-review",
            to: "/contribute/architecture/surfaces/context-centric-review",
          },
          {
            from: "/contribute/architecture/surfaces/s-08-in-app-help",
            to: "/contribute/architecture/surfaces/in-app-help",
          },
          {
            from: "/contribute/architecture/server/the-server-venue",
            to: "/contribute/architecture/server/server-protocol",
          },
          {
            from: "/contribute/implementation/repo/agent-evaluation",
            to: "/contribute/implementation/assurance/agent-evaluation",
          },
          {
            from: "/contribute/implementation/repo/paired-agent-evaluation",
            to: "/contribute/implementation/assurance/paired-agent-evaluation",
          },
          {
            from: "/contribute/architecture/009-translation-memory",
            to: "/contribute/architecture/context/content-memory",
          },
          {
            from: "/contribute/architecture/008-project-model",
            to: "/contribute/architecture/context/project-model",
          },
          {
            from: "/contribute/architecture/009-content-memory",
            to: "/contribute/architecture/context/content-memory",
          },
          {
            from: "/contribute/architecture/010-terminology",
            to: "/contribute/architecture/context/terms",
          },
          {
            from: "/contribute/architecture/020-redaction",
            to: "/contribute/architecture/context/redaction",
          },
          {
            from: "/contribute/architecture/022-voice-profile",
            to: "/contribute/architecture/context/voice-profiles",
          },
          {
            from: "/contribute/architecture/033-project-state-model",
            to: "/contribute/architecture/context/block-state-and-decisions",
          },
          {
            from: "/contribute/architecture/context/c-04-unit-state-and-decisions",
            to: "/contribute/architecture/context/block-state-and-decisions",
          },
          {
            from: "/contribute/architecture/037-context-retrieval-surface",
            to: "/contribute/architecture/context/retrieval",
          },
          {
            from: "/contribute/architecture/039-local-context-graph-store",
            to: "/contribute/architecture/context/context-store-and-graph",
          },
          {
            from: "/contribute/architecture/001-vision-and-modules",
            to: "/contribute/architecture/foundations/framework-and-modules",
          },
          {
            from: "/contribute/architecture/002-content-model",
            to: "/contribute/architecture/foundations/content-model",
          },
          {
            from: "/contribute/architecture/003-identity",
            to: "/contribute/architecture/foundations/identity",
          },
          {
            from: "/contribute/architecture/034-content-model-wire-schema",
            to: "/contribute/architecture/foundations/wire-schema",
          },
          {
            from: "/contribute/architecture/004-processing-engine",
            to: "/contribute/architecture/engine/processing-engine",
          },
          {
            from: "/contribute/architecture/005-format-system",
            to: "/contribute/architecture/engine/format-system",
          },
          // Content-fidelity surfacing is a reader behaviour, so it is a section
          // of the format system rather than a decision of its own.
          {
            from: "/contribute/architecture/031-content-fidelity-surfacing",
            to: "/contribute/architecture/engine/format-system",
          },
          {
            from: "/contribute/architecture/006-tool-system",
            to: "/contribute/architecture/engine/tool-system",
          },
          {
            from: "/contribute/architecture/026-flow-io-binding",
            to: "/contribute/architecture/engine/flows-and-io-binding",
          },
          {
            from: "/contribute/architecture/007-plugin-system",
            to: "/contribute/architecture/engine/plugin-system",
          },
          {
            from: "/contribute/architecture/038-execution-trust",
            to: "/contribute/architecture/engine/execution-trust",
          },
          // The model and machine-translation provider decisions are one
          // decision: two interfaces reached the same way.
          {
            from: "/contribute/architecture/011-ai-providers",
            to: "/contribute/architecture/engine/model-providers",
          },
          {
            from: "/contribute/architecture/012-mt-providers",
            to: "/contribute/architecture/engine/model-providers",
          },
          {
            from: "/contribute/architecture/028-pdf-reader-plugin",
            to: "/contribute/architecture/engine/document-structure-tiers",
          },
          {
            from: "/contribute/architecture/013-kapi-cli",
            to: "/contribute/architecture/surfaces/kapi-cli",
          },
          {
            from: "/contribute/architecture/014-kapi-desktop",
            to: "/contribute/architecture/surfaces/kapi-desktop",
          },
          {
            from: "/contribute/architecture/024-agent-skills",
            to: "/contribute/architecture/surfaces/agent-surfaces",
          },
          {
            from: "/contribute/architecture/023-toolbox-utilities",
            to: "/contribute/architecture/surfaces/toolbox",
          },
          {
            from: "/contribute/architecture/019-i18n-react",
            to: "/contribute/architecture/surfaces/i18n-runtime",
          },
          // In-context review is what the runtime does in a dev server, so it
          // is a section of the runtime decision.
          {
            from: "/contribute/architecture/035-in-context-review",
            to: "/contribute/architecture/surfaces/i18n-runtime",
          },
          {
            from: "/contribute/architecture/027-visual-editor-data-model",
            to: "/contribute/architecture/surfaces/visual-editor",
          },
          {
            from: "/contribute/architecture/017-bilingual-format-interop",
            to: "/contribute/architecture/multilingual/bilingual-interop",
          },
          // The segmenter plugin is one engine tier of segmentation, which now
          // has a decision covering the whole concern.
          {
            from: "/contribute/architecture/021-sat-segmenter-plugin",
            to: "/contribute/architecture/multilingual/segmentation",
          },
          {
            from: "/contribute/architecture/029-vision-and-image-adaptation",
            to: "/contribute/architecture/multilingual/multimodal-content",
          },
          {
            from: "/contribute/architecture/030-multimodal-extraction-and-llm-refinement",
            to: "/contribute/architecture/multilingual/multimodal-content",
          },
          {
            from: "/contribute/architecture/032-math-and-equations",
            to: "/contribute/architecture/multilingual/math-and-equations",
          },
          {
            from: "/contribute/architecture/036-llm-prompts-and-batching",
            to: "/contribute/architecture/multilingual/prompts-and-batching",
          },
          {
            from: "/contribute/architecture/025-kbf-package",
            to: "/contribute/architecture/multilingual/content-packages",
          },
          {
            from: "/contribute/architecture/016-metadata-i18n",
            to: "/contribute/architecture/multilingual/metadata-i18n",
          },
          {
            from: "/contribute/architecture/015-testing-and-documentation",
            to: "/contribute/architecture/assurance/testing-and-documentation",
          },
          {
            from: "/contribute/architecture/018-parity-testing",
            to: "/contribute/architecture/assurance/parity",
          },
          {
            from: "/contribute/architecture/029-vision-and-image-localization",
            to: "/contribute/architecture/multilingual/multimodal-content",
          },
          {
            from: "/contribute/notes-internal/multimodal-localization",
            to: "/contribute/implementation/multilingual/multimodal-content",
          },
          {
            from: "/contribute/notes-internal/tm-matching-algorithm",
            to: "/contribute/implementation/context/memory-matching-algorithm",
          },
          // Generated command-reference pages retired with the `kapi tm` →
          // `kapi memory` and `kapi termbase` → `kapi terms` verb rename
          // (#1462, which renamed the pages without redirecting the old URLs).
          { from: "/reference/commands/tm", to: "/reference/commands/memory" },
          { from: "/reference/commands/tm-audit", to: "/reference/commands/memory-audit" },
          { from: "/reference/commands/tm-export", to: "/reference/commands/memory-export" },
          { from: "/reference/commands/tm-import", to: "/reference/commands/memory-import" },
          {
            from: "/reference/commands/tm-import-dir",
            to: "/reference/commands/memory-import-dir",
          },
          { from: "/reference/commands/tm-list", to: "/reference/commands/memory-list" },
          { from: "/reference/commands/tm-lookup", to: "/reference/commands/memory-lookup" },
          { from: "/reference/commands/tm-search", to: "/reference/commands/memory-search" },
          { from: "/reference/commands/tm-stats", to: "/reference/commands/memory-stats" },
          { from: "/reference/commands/stats", to: "/reference/commands/inspect" },
          { from: "/reference/commands/info", to: "/reference/commands/pack" },
          { from: "/reference/commands/look", to: "/reference/commands/explain" },
          {
            from: "/reference/commands/tm-sessions",
            to: "/reference/commands/memory-sessions",
          },
          {
            from: "/reference/commands/tm-sessions-list",
            to: "/reference/commands/memory-sessions-list",
          },
          {
            from: "/reference/commands/tm-sessions-show",
            to: "/reference/commands/memory-sessions-show",
          },
          {
            from: "/reference/commands/tm-sessions-delete",
            to: "/reference/commands/memory-sessions-delete",
          },
          { from: "/reference/commands/termbase", to: "/reference/commands/terms" },
          {
            from: "/reference/commands/termbase-export",
            to: "/reference/commands/terms-export",
          },
          {
            from: "/reference/commands/termbase-import",
            to: "/reference/commands/terms-import",
          },
          { from: "/reference/commands/termbase-list", to: "/reference/commands/terms-list" },
          {
            from: "/reference/commands/termbase-lookup",
            to: "/reference/commands/terms-lookup",
          },
          {
            from: "/reference/commands/termbase-search",
            to: "/reference/commands/terms-search",
          },
          {
            from: "/reference/commands/termbase-stats",
            to: "/reference/commands/terms-stats",
          },
          // The notes are grouped into subdirectories mirroring the architecture
          // series (F/E/C/S/M) plus a repo-infrastructure group, so a note sits
          // in the sidebar under the same heading as the AD it details. Each
          // note's former flat route redirects to its grouped one.
          //
          // These entries carry the redirect chain, they do not extend it:
          // client-redirects resolves one hop, so a route that already had a
          // predecessor (notes-internal, below) points at the grouped path
          // directly rather than at the flat path that no longer resolves.
          // The agent evaluation replaced the cold-start drill.
          {
            from: "/contribute/implementation/repo/cold-start-drill",
            to: "/contribute/implementation/assurance/agent-evaluation",
          },
          {
            from: "/contribute/implementation/content-parity",
            to: "/contribute/implementation/foundations/content-parity",
          },
          {
            from: "/contribute/implementation/implementing-formats",
            to: "/contribute/implementation/engine/implementing-formats",
          },
          {
            from: "/contribute/implementation/skeleton-store",
            to: "/contribute/implementation/engine/skeleton-store",
          },
          {
            from: "/contribute/implementation/streaming-tree-formats",
            to: "/contribute/implementation/engine/skeleton-store",
          },
          {
            from: "/contribute/implementation/engine/streaming-tree-formats",
            to: "/contribute/implementation/engine/skeleton-store",
          },
          {
            from: "/contribute/implementation/content-fidelity",
            to: "/contribute/implementation/engine/content-fidelity",
          },
          {
            from: "/contribute/implementation/flow-steps-format",
            to: "/contribute/implementation/engine/flow-steps-format",
          },
          {
            from: "/contribute/implementation/session-tool-authoring",
            to: "/contribute/implementation/engine/session-tool-authoring",
          },
          {
            from: "/contribute/implementation/tool-data-model-redesign",
            to: "/contribute/architecture/engine/tool-system",
          },
          {
            from: "/contribute/implementation/engine/tool-data-model-redesign",
            to: "/contribute/architecture/engine/tool-system",
          },
          {
            from: "/contribute/implementation/plugin-model",
            to: "/contribute/implementation/engine/plugin-model",
          },
          {
            from: "/contribute/implementation/plugin-protocol-v1",
            to: "/contribute/implementation/engine/plugin-protocol-v1",
          },
          {
            from: "/contribute/implementation/kapi-project-file",
            to: "/contribute/implementation/context/kapi-project-file",
          },
          {
            from: "/contribute/implementation/terminology-data-model",
            to: "/contribute/implementation/context/terminology-data-model",
          },
          {
            from: "/contribute/implementation/memory-matching-algorithm",
            to: "/contribute/implementation/context/memory-matching-algorithm",
          },
          {
            from: "/contribute/implementation/cli-conventions",
            to: "/contribute/implementation/surfaces/cli-conventions",
          },
          {
            from: "/contribute/implementation/mcp-tools-reference",
            to: "/contribute/implementation/surfaces/mcp-tools-reference",
          },
          {
            from: "/contribute/implementation/wasm-engine-abi",
            to: "/contribute/implementation/surfaces/wasm-engine-abi",
          },
          {
            from: "/contribute/implementation/multimodal-content",
            to: "/contribute/implementation/multilingual/multimodal-content",
          },
          {
            from: "/contribute/implementation/omml-math",
            to: "/contribute/implementation/multilingual/omml-math",
          },
          {
            from: "/contribute/implementation/cdn-assets",
            to: "/contribute/implementation/repo/cdn-assets",
          },
          {
            from: "/contribute/implementation/markdown-in-ui",
            to: "/contribute/implementation/repo/markdown-in-ui",
          },
          // notes-internal/ → implementation/. The pages stay public — publishing
          // implementation detail is deliberate for an open-source engine — but
          // the old directory name told readers the content was internal, which
          // is neither true nor useful. Every one of the published routes keeps
          // a redirect; the entries immediately below mirror the files in
          // web/docs/contribute/implementation/ one-for-one, and the four whose
          // note has since left this site are grouped separately further down.
          // The bare /contribute/notes-internal covers the directory-index form.
          { from: "/contribute/notes-internal", to: "/contribute/implementation/index" },
          {
            from: "/contribute/notes-internal/cdn-assets",
            to: "/contribute/implementation/repo/cdn-assets",
          },
          {
            from: "/contribute/notes-internal/cli-conventions",
            to: "/contribute/implementation/surfaces/cli-conventions",
          },
          {
            from: "/contribute/notes-internal/content-fidelity",
            to: "/contribute/implementation/engine/content-fidelity",
          },
          {
            from: "/contribute/notes-internal/content-parity",
            to: "/contribute/implementation/foundations/content-parity",
          },
          {
            from: "/contribute/notes-internal/flow-steps-format",
            to: "/contribute/implementation/engine/flow-steps-format",
          },
          {
            from: "/contribute/notes-internal/implementing-formats",
            to: "/contribute/implementation/engine/implementing-formats",
          },
          { from: "/contribute/notes-internal/index", to: "/contribute/implementation/index" },
          {
            from: "/contribute/notes-internal/kapi-project-file",
            to: "/contribute/implementation/context/kapi-project-file",
          },
          {
            from: "/contribute/notes-internal/markdown-in-ui",
            to: "/contribute/implementation/repo/markdown-in-ui",
          },
          {
            from: "/contribute/notes-internal/mcp-tools-reference",
            to: "/contribute/implementation/surfaces/mcp-tools-reference",
          },
          {
            from: "/contribute/notes-internal/memory-matching-algorithm",
            to: "/contribute/implementation/context/memory-matching-algorithm",
          },
          {
            from: "/contribute/notes-internal/multimodal-content",
            to: "/contribute/implementation/multilingual/multimodal-content",
          },
          {
            from: "/contribute/notes-internal/omml-math",
            to: "/contribute/implementation/multilingual/omml-math",
          },
          {
            from: "/contribute/notes-internal/plugin-model",
            to: "/contribute/implementation/engine/plugin-model",
          },
          {
            from: "/contribute/notes-internal/plugin-protocol-v1",
            to: "/contribute/implementation/engine/plugin-protocol-v1",
          },
          {
            from: "/contribute/notes-internal/session-tool-authoring",
            to: "/contribute/implementation/engine/session-tool-authoring",
          },
          {
            from: "/contribute/notes-internal/skeleton-store",
            to: "/contribute/implementation/engine/skeleton-store",
          },
          {
            from: "/contribute/notes-internal/streaming-tree-formats",
            to: "/contribute/implementation/engine/skeleton-store",
          },
          {
            from: "/contribute/notes-internal/terminology-data-model",
            to: "/contribute/implementation/context/terminology-data-model",
          },
          {
            from: "/contribute/notes-internal/tool-data-model-redesign",
            to: "/contribute/architecture/engine/tool-system",
          },
          {
            from: "/contribute/notes-internal/wasm-engine-abi",
            to: "/contribute/implementation/surfaces/wasm-engine-abi",
          },
          // Four notes documented the hosted platform rather than the framework
          // — its product-analytics taxonomy, the nightly convergence of this
          // repo's own content against it, a review of the loop documentation
          // across both sites, and the messaging canon. This site publishes
          // framework documentation, so they are no longer part of it. Their
          // routes were indexed (and two of them also had a notes-internal
          // predecessor route), so every one lands on the implementation index
          // rather than 404ing.
          {
            from: "/contribute/implementation/analytics-events",
            to: "/contribute/implementation/index",
          },
          {
            from: "/contribute/implementation/dogfood-sync",
            to: "/contribute/implementation/index",
          },
          {
            from: "/contribute/implementation/loop-docs-review",
            to: "/contribute/implementation/index",
          },
          {
            from: "/contribute/implementation/positioning",
            to: "/contribute/implementation/index",
          },
          {
            from: "/contribute/notes-internal/analytics-events",
            to: "/contribute/implementation/index",
          },
          {
            from: "/contribute/notes-internal/dogfood-sync",
            to: "/contribute/implementation/index",
          },
          {
            from: "/contribute/notes-internal/loop-docs-review",
            to: "/contribute/implementation/index",
          },
          {
            from: "/contribute/notes-internal/positioning",
            to: "/contribute/implementation/index",
          },
          // Workspace paths was contributor machine setup (NEOKAPI_* variables
          // and the absolute-path guard), not product documentation, so it was
          // unpublished and now lives in the repository at
          // docs/internals/workspace-paths.md. The route was indexed, so it
          // redirects to the file's new home rather than 404ing. An absolute
          // "to" is passed through verbatim by the redirects plugin (only
          // values starting with "/" are resolved against site routes).
          {
            from: "/contribute/workspace-paths",
            to: "https://github.com/neokapi/neokapi/blob/main/docs/internals/workspace-paths.md",
          },
        ],
      },
    ],
    // Automatic i18n for this site's own React components: every JSX text
    // child becomes translatable with no wrapper to forget. Loaded by path
    // because this config is evaluated by jiti, where the plugin's ESM dist
    // cannot run — see the file for the detail.
    "./plugins/neokapi-i18n.mjs",
    // The reference dataset in the locale being built: the /tools, /formats,
    // /commands and /models pages read packages/reference-data/data/<locale>/
    // where a variant exists, English otherwise. See the plugin.
    "./plugins/reference-locale.mjs",

    // One page per learning lab (/learn/<id>), from the curriculum in
    // @neokapi/kapi-learn. See the plugin.
    "./plugins/learn-routes.ts",

    // Silence a few benign third-party webpack warnings. Each predicate is
    // scoped to the specific offending module/message so an equivalent warning
    // from our OWN code is never suppressed.
    function ignoreWebpackWarnings() {
      return {
        name: "ignore-webpack-warnings",
        configureWebpack() {
          return {
            ignoreWarnings: [
              // The UMD wrapper in vscode-languageserver-types (pulled in via
              // @docusaurus/theme-mermaid → mermaid → langium) flags its own
              // CommonJS/AMD format-detection `require`, not a missing dependency.
              (warning: { message?: string; module?: { resource?: string } }) =>
                /Critical dependency: require function is used/.test(warning.message ?? "") &&
                /[\\/]node_modules[\\/]vscode-languageserver-types[\\/]/.test(
                  warning.module?.resource ?? "",
                ),
              // @ffmpeg/ffmpeg (the WASM ffmpeg behind the media/video lab) loads
              // its worker + core via `new Worker(new URL(…))` / dynamic import
              // that webpack can't statically analyze. Benign — the URL is real
              // at runtime.
              (warning: { message?: string; module?: { resource?: string } }) =>
                /Critical dependency: the request of a dependency is an expression/.test(
                  warning.message ?? "",
                ) && /[\\/]@ffmpeg[\\/]ffmpeg[\\/]/.test(warning.module?.resource ?? ""),
              // The same ffmpeg/emscripten build emits a circular chunk dependency
              // for its pthread runtime (em-pthread ↔ runtime~main). Inherent to
              // emscripten's threaded WASM output; harmless here.
              (warning: { message?: string }) =>
                /Circular dependency between chunks with runtime.*em-pthread/.test(
                  warning.message ?? "",
                ),
              // onnxruntime-web (the WASM ML runtime behind the vision/segmentation
              // labs) flags a `require` in its node-target build that the browser
              // build never reaches. Benign — scoped to onnxruntime-web's path.
              (warning: { message?: string; module?: { resource?: string } }) =>
                /Critical dependency: require function is used/.test(warning.message ?? "") &&
                /[\\/]onnxruntime-web[\\/]/.test(warning.module?.resource ?? ""),
            ],
          };
        },
      };
    },
    // Enable the webpack experiments the ICU4X (`icu`) npm package needs: it
    // imports its wasm via `new URL('icu_capi.wasm', import.meta.url)` and uses
    // top-level await. The segmentation lab dynamic-imports `icu` on the client
    // only (it's SSR-fragile), but the bundler must still permit async WASM +
    // top-level await for that chunk to build.
    function icu4xWasm() {
      return {
        name: "icu4x-wasm-experiments",
        configureWebpack(_config: unknown, isServer: boolean) {
          return {
            experiments: { asyncWebAssembly: true, topLevelAwait: true },
            ...(isServer
              ? // `icu` is ESM-only (no require/node export condition), so the
                // SSR/node webpack build can't resolve it. It's dynamic-imported
                // client-only (the segmentation lab is BrowserOnly), so externalize
                // it on the server: never resolved or executed there. `gliner`
                // (the lab's on-device NER, via onnxruntime-web) is in the same
                // boat: browser-only export conditions and bundled wasm binaries
                // that don't resolve under node, loaded by a BrowserOnly
                // dynamic import. `@huggingface/transformers` (the Vision Lab's
                // TrOCR handwriting fallback) is the same: its Node build pulls in
                // `sharp` + native `.node` binaries webpack can't parse, but it's
                // only ever dynamic-imported on the client. `@sqlite.org/sqlite-wasm`
                // (the engine's stores) is dynamic-imported by the engine's boot,
                // which only a client ever runs.
                {
                  externals: [
                    "icu",
                    "gliner",
                    "@huggingface/transformers",
                    "@sqlite.org/sqlite-wasm",
                  ],
                }
              : // On the client, `icu`'s loader has a Node branch importing `fs`;
                // the browser branch uses fetch, so stub the Node builtins out.
                { resolve: { fallback: { fs: false, path: false } } }),
          };
        },
      };
    },
    // Run Tailwind v4 through Docusaurus's PostCSS pipeline so the reference
    // pages (/formats, /tools) can render the shared ui-primitives SchemaForm.
    // The tailwind.css customCss entry imports Tailwind WITHOUT preflight and
    // scopes color tokens to `.kapi-reference`, leaving Infima/normal docs
    // pages untouched.
    function tailwindPostCss() {
      return {
        name: "tailwind-postcss",
        configurePostCss(postcssOptions: { plugins: unknown[] }) {
          // eslint-disable-next-line @typescript-eslint/no-require-imports
          postcssOptions.plugins.push(require("@tailwindcss/postcss"));
          return postcssOptions;
        },
      };
    },
    // Keep the dev-server's red error overlay for REAL runtime errors, but
    // drop the benign Chrome "ResizeObserver loop completed with undelivered
    // notifications" report — it means an observer skipped a frame (React
    // Flow and the lab's panel resizes trigger it routinely), not that
    // anything failed. Docusaurus merges a webpack config's `devServer` into
    // its own dev-server options (start/webpack.js).
    function devServerOverlayFilter() {
      return {
        name: "dev-server-overlay-filter",
        // Docusaurus merges this into the dev-server config; `devServer` isn't on
        // webpack's base Configuration type (webpack-dev-server augments it), so
        // widen the return type to carry it.
        configureWebpack(): import("webpack").Configuration & { devServer?: unknown } {
          return {
            devServer: {
              client: {
                overlay: {
                  errors: true,
                  warnings: false,
                  runtimeErrors: (error: Error) =>
                    !/ResizeObserver loop (completed with undelivered notifications|limit exceeded)/.test(
                      error?.message ?? "",
                    ),
                },
              },
            },
          };
        },
      };
    },
    // The Vision Lab fetches ONNX models from the default-locale root path.
    // Remove duplicate copies from other locales to keep the site within the
    // GitHub Pages size limit.
    function dropLocaleVisionModels(context: {
      i18n: { currentLocale: string; defaultLocale: string };
    }) {
      return {
        name: "drop-locale-vision-models",
        async postBuild({ outDir }: { outDir: string }) {
          if (context.i18n.currentLocale === context.i18n.defaultLocale) return;
          await fs.promises.rm(path.join(outDir, "models", "vision"), {
            recursive: true,
            force: true,
          });
        },
      };
    },
    // Drop wasm that webpack emits but the runtime never fetches from the bundle:
    //
    //   • onnxruntime-web (Vision Lab OCR via kapi-playground's visionBridge, and
    //     the TrOCR handwriting fallback via @huggingface/transformers) references
    //     every wasm variant (jsep/asyncify/jspi/simd-threaded) via
    //     `new URL('ort-*.wasm', import.meta.url)` — ~100 MB, ×2 locales. But
    //     visionBridge sets `ort.env.wasm.wasmPaths` to the jsdelivr CDN, so the
    //     emitted copies are never loaded.
    //   • @embedpdf/pdfium (PDF Lab) — pdfiumBridge `fetch()`es pdfium.wasm from an
    //     explicit URL and passes the bytes to `init({ wasmBinary })`, so Emscripten
    //     never uses the bundled `new URL` reference.
    //   • @sqlite.org/sqlite-wasm (the engine's stores): @neokapi/engine fetches
    //     sqlite3.wasm from beside the engine binary and passes the bytes to
    //     `sqlite3InitModule({ wasmBinary })`, the same way.
    //
    // Keep the URL references resolving (so the build doesn't break) but skip
    // WRITING the files (asset/resource + generator.emit:false). Scoped by path so
    // ICU4X's wasm — which the segmentation lab DOES load same-origin from the
    // emitted file — is untouched.
    function dropUnusedBundledWasm() {
      return {
        name: "drop-unused-bundled-wasm",
        configureWebpack() {
          return {
            module: {
              rules: [
                {
                  test: /\.wasm$/,
                  include: [
                    /[\\/]onnxruntime-web[\\/]/,
                    /[\\/]@embedpdf[\\/]pdfium[\\/]/,
                    /[\\/]@sqlite\.org[\\/]sqlite-wasm[\\/]/,
                  ],
                  type: "asset/resource",
                  generator: { emit: false },
                },
              ],
            },
          };
        },
      };
    },
    // ICU4X wasm (Segmentation Lab). The `icu` package hardcodes
    // `new URL('icu_capi.wasm', import.meta.url)`, so — unlike onnxruntime-web —
    // there's no runtime path hook. When the CDN is enabled, rewrite the emitted
    // asset's URL to the CDN (kapi/icu/<version>/icu_capi.wasm) and skip writing
    // the ~16 MB file; otherwise it stays same-origin (local dev unchanged). The
    // CDN object must exist first (`make publish-cdn-icu`) or the lab 404s; it is
    // served with Content-Type application/wasm so instantiateStreaming accepts it.
    function cdnIcuWasm() {
      return {
        name: "cdn-icu-wasm",
        configureWebpack() {
          if (!cdnBaseUrl) return {};
          return {
            module: {
              rules: [
                {
                  test: /icu_capi\.wasm$/,
                  type: "asset/resource",
                  generator: {
                    emit: false,
                    filename: "icu_capi.wasm",
                    publicPath: `${cdnBaseUrl}/kapi/icu/${icuVersion}/`,
                  },
                },
              ],
            },
          };
        },
      };
    },
  ],

  presets: [
    [
      "classic",
      {
        docs: {
          // routeBasePath "/" puts docs at the root of the Docusaurus
          // instance, which itself is mounted at baseUrl. In production
          // (baseUrl "/") URLs end up as /{topic}, and the home page
          // (src/pages/index.tsx) sits at the site root /.
          routeBasePath: "/",
          sidebarPath: "./sidebars.ts",
          editUrl: "https://github.com/neokapi/neokapi/tree/main/web/",
        },
        blog: false,
        theme: {
          customCss: ["./src/css/custom.css", "./src/css/tailwind.css"],
        },
        // @docusaurus/plugin-sitemap is bundled in preset-classic. Explicit
        // config here activates it and sets the change frequency hint that
        // search-engine crawlers use when deciding how often to re-index pages.
        sitemap: {
          changefreq: "weekly",
          priority: 0.5,
          ignorePatterns: [],
          filename: "sitemap.xml",
        },
      } satisfies Preset.Options,
    ],
  ],

  themeConfig: {
    // Open Graph + Twitter Card metadata for social sharing.
    // og-card.png is a 1200×630 (1.91:1) banner — the standard social-card
    // aspect ratio — so Slack/Twitter/LinkedIn render a tidy landscape preview
    // with the mascot at a natural size, rather than blowing up the square
    // hero-logo.png full-bleed. Individual pages can override via their own
    // frontmatter `image:` field.
    image: "img/og-card.png",
    metadata: [
      { name: "twitter:card", content: "summary_large_image" },
      { name: "twitter:site", content: "@neokapi" },
      {
        name: "description",
        content:
          "neokapi is an open-source, format-aware content engine in Go. It parses any format into one unified content model, resolves the context that applies to the content inside it, lets you or your AI agent edit and check it, and writes it back byte-for-byte. The same engine makes that content work in every language.",
      },
    ],
    navbar: {
      title: "neokapi",
      logo: {
        alt: "neokapi",
        src: "img/logo.png",
        // The logo links to the home page (src/pages/index.tsx), which is now the
        // product landing page at the site root.
        href: "/",
      },
      items: [
        // IA: Kapi is the product (getting started + CLI + Desktop + recipes +
        // projects); Framework is the engine (an Overview, then concepts +
        // extending + architecture + notes); Reference holds the
        // generated/interactive references + MCP; Toolbox holds the CLI utilities
        // and neokapi-i18n.
        {
          type: "docSidebar",
          sidebarId: "kapiSidebar",
          label: "Kapi",
          position: "left",
        },
        {
          type: "dropdown",
          label: "Learn",
          position: "left",
          items: [
            // The learning labs: three series in the sample projects, each lab
            // a scripted session in the browser engine (/learn, one page per
            // lab under /learn/<id>). The engine explorers that open one part
            // of the engine on a file of the reader's own follow; the index
            // lists them too. Plugins load on demand from the navbar status
            // widget.
            { label: "Learn kapi", to: "/learn" },
            { label: "Start here: your writing", to: "/learn/northsea-project" },
            { label: "Add languages", to: "/learn/compass-axis" },
            { label: "The content engine", to: "/learn/mart-formats" },
            { type: "html", value: '<hr class="dropdown-separator">' },
            { label: "Flow workspace", to: "/learn/flow-workspace" },
            { label: "Segmentation", to: "/learn/segmentation" },
            { label: "File conversion", to: "/learn/conversion" },
            { label: "Structure and layout", to: "/learn/structure" },
            { label: "Vision", to: "/learn/vision" },
            { label: "Audio and video", to: "/learn/media" },
            { label: "Bundle anatomy", to: "/learn/kbf-anatomy" },
            { label: "Free terminal", to: "/learn/free-terminal" },
          ],
        },
        {
          type: "dropdown",
          label: "Reference",
          position: "left",
          items: [
            // Reader-facing reference only. The individual dashboards (parity,
            // benchmarks, per-eval results) stay out of this dropdown: one of
            // them is a slice of telemetry, not something a reader arrives
            // looking for. What kapi is measured against is its own navbar
            // item, below.
            { label: "Reference Overview", to: "/reference" },
            { label: "Commands", to: "/commands" },
            { label: "Formats", to: "/formats" },
            { label: "Tools", to: "/tools" },
            { label: "AI Models", to: "/models" },
            { label: "Project file", to: "/reference/project-file" },
            { label: "kapi serialization formats", to: "/reference/serialization/overview" },
            { label: "MCP Server", to: "/reference/mcp" },
            { label: "Scripting & JSON contract", to: "/reference/cli-contract" },
            { label: "Telemetry", to: "/reference/telemetry" },
          ],
        },
        {
          // Toolbox holds the format-aware CLI utilities and neokapi-i18n.
          // neokapi-i18n is a self-contained library — its own thing, kept out
          // of the core Kapi narrative — so it lives here, not in the Kapi
          // section.
          type: "dropdown",
          label: "Toolbox",
          position: "left",
          items: [
            {
              // Format-aware CLI utilities (kgrep/ksed/kcat/kconv/kdiff).
              type: "docSidebar",
              sidebarId: "toolboxSidebar",
              label: "CLI tools",
            },
            {
              type: "docSidebar",
              sidebarId: "reactSidebar",
              label: "neokapi-i18n",
            },
          ],
        },
        {
          // The engine internals — demoted behind the product sections: readers
          // arrive for Kapi; contributors and embedders find the framework here.
          // The label opens the framework overview; the menu reaches the
          // architecture decisions and the implementation notes directly.
          type: "dropdown",
          label: "Framework",
          to: "/framework/architecture",
          position: "left",
          items: [
            { label: "Overview", to: "/framework/architecture" },
            { label: "Extending the framework", to: "/contribute/tool-authoring" },
            { label: "Architecture decisions", to: "/contribute/architecture/index" },
            { label: "Implementation notes", to: "/contribute/implementation/index" },
          ],
        },
        ...(showEvalDashboards
          ? [
              {
                // What kapi is measured against, at the top level rather than inside
                // Reference. A reader deciding whether to trust the thing does not
                // look under a reference dropdown for the evidence, and the pages
                // most worth finding were the ones hardest to reach. The band pages
                // are the three kinds of claim: deterministic assertions about the
                // engine, sampled estimates about AI, and scenario scores for an
                // agent driving kapi.
                // `as const` on both: inside a conditional branch there is no
                // contextual type to narrow against, so these widen to `string`
                // and stop matching NavbarItem.
                type: "dropdown" as const,
                label: "Tests & Evals",
                position: "left" as const,
                items: [
                  // The whole set, grouped by the band each measurement belongs to,
                  // because the bands are three kinds of claim rather than three
                  // topics: deterministic assertions about the engine, sampled
                  // estimates about AI, scenario scores for an agent driving kapi.
                  //
                  // The list used to live in the Reference sidebar and on the
                  // Reference overview page, in two copies that had already drifted
                  // to twelve entries and six against a real eleven. Both now point
                  // here, and /evals is the one index: it is generated from
                  // scripts/evalindex, so a new eval appears in it without anybody
                  // remembering to add a link.
                  { label: "Overview", to: "/evals" },

                  { label: "Engine and formats", to: "/evals/engine" },
                  { label: "· Format maturity", to: "/format-maturity" },
                  { label: "· Document conversion", to: "/conversion-eval" },
                  { label: "· Engine throughput", to: "/pseudobench" },
                  { label: "· Local ML models", to: "/ml-benchmark" },
                  { label: "· Bundle conformance", to: "/kbf-tests" },

                  { label: "AI and context", to: "/evals/ai" },
                  { label: "· Content checks", to: "/check-eval" },
                  { label: "· Context injection", to: "/context-eval" },
                  { label: "· Voice and authoring", to: "/authoring-eval" },
                  { label: "· Batching", to: "/batch-eval" },
                  { label: "· Reuse and governance", to: "/coordinate" },

                  { label: "Agent skills", to: "/evals/skills" },
                  { label: "· Skill and MCP", to: "/skill-eval" },
                  { label: "· Authoring lab", to: "/authoring-lab" },
                ],
              },
            ]
          : []),
        {
          // Neokapi WebAssembly Lab status widget — engine + plugin state for
          // this browser tab, with explicit per-plugin Download (custom type
          // registered in src/theme/NavbarItem/ComponentTypes.tsx).
          type: "custom-kapiStatus",
          position: "right",
        },
        {
          // Switch between the stable channel at the site root and the next
          // channel at /next/, keeping the reader on the page they are on
          // (src/components/DocsChannel). Renders nothing when the build found
          // no version to name.
          type: "custom-docsChannel",
          position: "right",
        },
        {
          type: "localeDropdown",
          position: "right",
          // Icon-only: the translate glyph stands in for the active-locale label
          // (see .navbar-locale-icon in custom.css); the menu still lists locales.
          className: "navbar-locale-icon",
        },
        {
          href: "https://github.com/neokapi/neokapi",
          position: "right",
          // Icon-only GitHub link (mask icon via .header-github-link in custom.css).
          className: "header-github-link",
          "aria-label": "GitHub repository",
        },
      ],
    },
    footer: {
      style: "dark",
      links: [
        {
          title: "Documentation",
          items: [
            {
              label: "Get started",
              to: "/kapi/get-started/first-project",
            },
            {
              label: "Kapi",
              to: "/kapi/overview",
            },
            {
              label: "Framework",
              to: "/framework/architecture",
            },
            {
              label: "Kapi Desktop",
              to: "/kapi/desktop/overview",
            },
            {
              label: "Command line",
              to: "/kapi/cli",
            },
            {
              label: "CLI tools",
              to: "/toolbox/overview",
            },
            {
              label: "neokapi-i18n",
              to: "/react/introduction",
            },
            {
              label: "Reference",
              to: "/reference",
            },
            {
              label: "Format Reference",
              to: "/formats",
            },
            {
              label: "Tests & Evals",
              to: "/evals",
            },
          ],
        },
        {
          title: "More",
          items: [
            {
              label: "GitHub",
              href: "https://github.com/neokapi/neokapi",
            },
            {
              label: "Homebrew Tap",
              href: "https://github.com/neokapi/homebrew-tap",
            },
          ],
        },
      ],
      copyright: `Copyright \u00a9 ${new Date().getFullYear()} neokapi contributors. Built with Docusaurus. \u00b7 built ${buildStamp}`,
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
