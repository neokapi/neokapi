import { defineConfig } from "vite-plus";
import type { PluginOption } from "vite-plus";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import neokapi from "@neokapi/i18n-react/vite";
import { fileURLToPath } from "node:url";
import { existsSync, readFileSync } from "node:fs";
import { execFileSync } from "node:child_process";
import { LEGAL_PAGES } from "./legal/render.ts";
import { legalPages } from "./legal/vite-plugin.ts";
import localeMeta from "./locale-meta.json" with { type: "json" };

// Build freshness stamp ("<YYYY-MM-DD HH:MM> UTC · <short-sha>"), injected at
// build time so the deployed page shows when and from what commit it was built.
const gitSha = (() => {
  try {
    return execFileSync("git", ["rev-parse", "--short", "HEAD"], {
      stdio: ["ignore", "pipe", "ignore"],
    })
      .toString()
      .trim();
  } catch {
    return process.env.GITHUB_SHA?.slice(0, 9) ?? "dev";
  }
})();
const buildStamp = `${new Date().toISOString().slice(0, 16).replace("T", " ")} UTC · ${gitSha}`;

// ── Locale (dogfood l10n) ────────────────────────────────────────────────────
// The landing ships as one static build per locale: English at the base path,
// each target locale (currently nb) at <base>/<locale>/. LOCALE selects the
// variant: the @neokapi/i18n-react plugin inlines the compiled catalog
// (translations/<locale>.json, committed + drift-gated via `make
// l10n-landing`) into the JSX at build time — no i18n runtime ships. Missing
// translations warn and fall back to English (target drift never blocks the
// build). `vp run build && vp run build:nb` emits dist/ + dist/nb/.
const locale = process.env.LOCALE ?? "";
const targetLocales = Object.keys(localeMeta) as (keyof typeof localeMeta)[];
const rootBase = process.env.VITE_BASE ?? "/";
const base = locale ? `${rootBase}${locale}/` : rootBase;
// Absolute origin for hreflang alternates (they must be fully qualified).
// Defaults to the GitHub Pages host the workflow deploys to; override with
// LANDING_ORIGIN when the site moves to its own domain.
const origin = process.env.LANDING_ORIGIN ?? "https://bowrain.cloud";

// Per-locale <html lang>, optional <title>/description/og swaps, and hreflang
// alternate links on every variant.
//
// locale-meta.json declares which target locales the site builds; each may
// carry head strings, and each field is applied only when present. The head is
// the one place a target locale's prose is not catalog-driven, so an absent
// field falls back to English exactly as a missing catalog entry does — no
// hand-translation, and no locale left announcing a framing the page retired.
type LocaleMeta = Partial<{
  title: string;
  description: string;
  ogTitle: string;
  ogDescription: string;
}>;

// generatedHead reads the head strings the l10n loop wrote for a locale, or
// nothing when it wrote none. Read at config time with fs rather than imported,
// because a locale without one is the ordinary case and a missing import is a
// build error rather than a fallback.
function generatedHead(locale: string): LocaleMeta {
  const file = fileURLToPath(new URL(`./head/${locale}.json`, import.meta.url));
  if (!existsSync(file)) return {};
  try {
    return JSON.parse(readFileSync(file, "utf8")) as LocaleMeta;
  } catch (err) {
    // Falling back silently would put the source language on the page with no
    // sign anything went wrong, which is the failure this file exists to fix.
    console.warn(`[landing] ${file}: unreadable, head falls back to source: ${String(err)}`);
    return {};
  }
}

// The locale menu, built where the deploy shape is known. Each label is written
// IN its own locale, the convention every language menu follows: a reader finds
// their language written the way they write it. For the pseudo-locale that
// means the label is itself pseudo-mangled, so the entry demonstrates the
// transformation before it is chosen.
//
// English first and always present; the rest come from locale-meta.json, which
// is the one declaration of what this deploy BUILDS. Driving the menu from it
// means an entry can never point at a locale that is not there — the failure
// this replaced, where the menu would have offered Norwegian (not built, served
// the English page) and omitted the pseudo-locale (built).
//
// hreflang is filtered further, because "built" and "shippable" are different
// questions: the pseudo-locales are built and must not be advertised to a
// search engine. qps carries its marks above the letter; qpa, which the
// dogfood loop drafts through the AI path, carries them below (core/pseudo),
// and "(AI)" tells the two apart.
const LOCALE_LABELS: Record<string, string> = {
  en: "English",
  nb: "Norsk (bokmål)",
  qps: "Ṕšéüḋö Éñĝĺîšĥ",
  qpa: "P̣ṣẹụḍọ Ẹṇg̣ḷịṣḥ (AI)",
};

// The pseudo-locales: probes, not languages anyone reads.
const PSEUDO_LOCALES: readonly string[] = ["qps", "qpa"];

const localeMenu = [
  { code: "en", label: LOCALE_LABELS.en, href: rootBase },
  ...targetLocales.map((l) => ({
    code: l,
    label: LOCALE_LABELS[l] ?? l,
    href: `${rootBase}${l}/`,
  })),
];

function localeHtml(): PluginOption {
  return {
    name: "landing-locale-html",
    transformIndexHtml(html: string, { path }: { path: string }): string {
      // The legal pages are in English only and have a canonical address of their own.
      if (!path.endsWith("/index.html")) return html;
      // A pseudo-locale is a probe, not a language anyone reads: it is noindex,
      // and telling a search engine it is an alternate of the English page
      // would be a claim about content that does not exist. Every other built
      // locale belongs here. The list is legitimately empty while locale-meta.json
      // names only pseudo-locales, and gains entries when a real one ships.
      const shippable: string[] = targetLocales.filter((l) => !PSEUDO_LOCALES.includes(l));
      const alternates = [
        `    <link rel="alternate" hreflang="en" href="${origin}${rootBase}" />`,
        ...shippable.map(
          (l) => `    <link rel="alternate" hreflang="${l}" href="${origin}${rootBase}${l}/" />`,
        ),
        `    <link rel="alternate" hreflang="x-default" href="${origin}${rootBase}" />`,
      ].join("\n");
      let out = html.replace("</head>", `${alternates}\n  </head>`);
      // A pseudo-locale build: real pages, marked text, used to see at a glance
      // which strings run through the catalogs and which are hardcoded. qps is
      // generated at build time; qpa is the catalog the loop delivers. Each
      // ships so that check is one URL rather than a local build, and each is
      // noindex so it never competes with the English page in search. Both are
      // absent from the hreflang set above, which lists shippable locales only.
      if (PSEUDO_LOCALES.includes(locale)) {
        out = out.replace(
          "</head>",
          '  <meta name="robots" content="noindex, nofollow" />\n  </head>',
        );
      }
      if (locale && locale in localeMeta) {
        // locale-meta.json declares which locales build and may carry head
        // strings by hand; head/<locale>.json is what the loop wrote from the
        // shell itself. The generated file wins, because it is the one that
        // tracks the source — a hand-typed title outlives the sentence it was
        // copied from.
        const meta: LocaleMeta = {
          ...localeMeta[locale as keyof typeof localeMeta],
          ...generatedHead(locale),
        };
        // A pseudo-locale page is English with marks added, so its lang stays
        // "en", as the docs sites' htmlLang does: a screen reader reads it as
        // English, and the browser hyphenates and spell-checks it as English.
        if (!PSEUDO_LOCALES.includes(locale)) {
          out = out.replace('<html lang="en">', `<html lang="${locale}">`);
        }
        const swaps: Array<[string | undefined, RegExp, (v: string) => string]> = [
          [meta.title, /<title>[^<]*<\/title>/, (v) => `<title>${v}</title>`],
          [meta.description, /(<meta\s+name="description"\s+content=")[^"]*(")/, (v) => `$1${v}$2`],
          [meta.ogTitle, /(<meta property="og:title" content=")[^"]*(")/, (v) => `$1${v}$2`],
          [
            meta.ogDescription,
            /(<meta\s+property="og:description"\s+content=")[^"]*(")/,
            (v) => `$1${v}$2`,
          ],
        ];
        for (const [value, pattern, replacement] of swaps) {
          if (value) out = out.replace(pattern, replacement(value));
        }
      }
      return out;
    },
  };
}

export default defineConfig({
  base,
  // __DOCS_BASE__ is computed here rather than in the app because only the
  // config knows the deploy shape. The landing for a locale sits at
  // <rootBase><locale>/ while the docs for that locale sit at
  // <rootBase>docs/<locale>/ — the segments are in the opposite order, so an
  // app deriving one from import.meta.env.BASE_URL would produce /qps/docs/ and
  // send a pseudo-locale reader to the English docs.
  define: {
    __BUILD_STAMP__: JSON.stringify(buildStamp),
    __DOCS_BASE__: JSON.stringify(`${rootBase}docs/${locale ? `${locale}/` : ""}`),
    __LOCALES__: JSON.stringify(localeMenu),
    __LOCALE__: JSON.stringify(locale || "en"),
    // The legal pages lie at the root in English, for every locale.
    __LEGAL_BASE__: JSON.stringify(rootBase),
  },
  // neokapi() is an unplugin `.vite` adapter; bound to vite's own
  // PluginOption to keep vite-plus's config types from recursing (same
  // pattern as apps/kapi-desktop/frontend/vite.config.ts).
  plugins: [
    neokapi({
      locale: locale || undefined,
      translationsDir: "./translations",
    }) as PluginOption,
    localeHtml(),
    ...(locale ? [] : [legalPages({ base })]),
    react(),
    tailwindcss(),
  ],
  resolve: {
    alias: {
      "@": fileURLToPath(new URL("./src", import.meta.url)),
    },
  },
  build: {
    outDir: locale ? `dist/${locale}` : "dist",
    rolldownOptions: {
      input: ["index", ...(locale ? [] : LEGAL_PAGES)].map((page) =>
        fileURLToPath(new URL(`./${page}.html`, import.meta.url)),
      ),
    },
  },
  test: {
    // Pure-logic tests run in node; DOM tests opt into jsdom per-file with a
    // `// @vitest-environment jsdom` pragma. `e2e/` is Playwright's, and its
    // specs would otherwise be collected here and fail on a missing runner.
    environment: "node",
    exclude: ["dist/**", "e2e/**", "node_modules/**"],
  },
  lint: {
    ignorePatterns: ["dist/**", "i18n/**", "i18n-*/**", "translations/**"],
  },
  fmt: {
    ignorePatterns: ["dist/**", "i18n/**", "i18n-*/**", "translations/**"],
  },
});
