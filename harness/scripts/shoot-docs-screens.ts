#!/usr/bin/env -S vpx tsx
/**
 * Docs screenshots, light and dark, from the real screens.
 *
 *   vpx tsx scripts/shoot-docs-screens.ts bowrain <out-root>
 *   vpx tsx scripts/shoot-docs-screens.ts desktop <out-root> [--storybook <url>]
 *   vpx tsx scripts/shoot-docs-screens.ts app <out-root> [--page <url>]
 *
 * `bowrain` drives the Bowrain web app on the local stack (`make -C bowrain
 * stack-up-web`, then `make -C harness seed`) as the seeded owner and writes
 * `<out-root>/{light,dark}/<name>.png`. The docs set lives in
 * `bowrain/web/docs/static/img/web-app`.
 *
 * `desktop` renders Kapi Desktop screens from the Kapi Storybook. Without
 * `--storybook` it serves `storybook/storybook-static` (`make
 * kapi-storybook-build`) on a free local port. The docs set lives in
 * `web/static/img/desktop`.
 *
 * `app` drives Kapi Desktop itself: its page on its real backend, with the
 * sample projects open in a throwaway home folder. The runbook
 * (`docs/internals/regenerating-docs-assets.md`) lists how to start it.
 * `--page` is the page's address, `http://localhost:5174/real.html` without it.
 * It writes to the same folder as `desktop`.
 *
 * A shot is 1360x900 CSS pixels unless it sets its own size, at device scale
 * factor 2, cropped to the screen's content at full width, taken once data has
 * loaded, with animations and the caret disabled. The CDN publish targets (`make publish-cdn-images`,
 * `make publish-cdn-bowrain-images`) upload the results; this script only
 * writes files.
 */
import fs from "node:fs";
import http from "node:http";
import os from "node:os";
import path from "node:path";
import type { AddressInfo } from "node:net";
import { chromium, type Browser, type BrowserContext, type Page } from "playwright";
import { loadEnv } from "../src/lib/env.ts";
import { REPO_ROOT } from "../src/lib/paths.ts";

type Theme = "light" | "dark";
const THEMES: Theme[] = ["light", "dark"];
const WIDTH = 1360;
const HEIGHT = 900;
const SCALE = 2;

// ── Shared: waiting and cropping ─────────────────────────────────────────────

/** The marks of a screen still loading. A shot waits until none is visible. */
const LOADING_SELECTORS = [
  '[aria-busy="true"]',
  '[data-slot="skeleton"]',
  ".animate-pulse",
  ".animate-spin",
  '[role="progressbar"]',
];
const LOADING_TEXT = /^(Checking|Loading)\b/;

/**
 * In-page probe: the loading marks still visible, as short descriptions.
 * Written as source text because tsx wraps named inner functions in a helper
 * that does not exist in the page.
 */
const LOADING_PROBE = `(() => {
  const selectors = ${JSON.stringify(LOADING_SELECTORS)};
  const re = new RegExp(${JSON.stringify(LOADING_TEXT.source)});
  const out = [];
  const visible = (el) => {
    const r = el.getBoundingClientRect();
    if (r.width === 0 || r.height === 0) return false;
    const s = getComputedStyle(el);
    return s.visibility !== "hidden" && s.display !== "none" && Number(s.opacity) > 0;
  };
  for (const sel of selectors) {
    for (const el of document.querySelectorAll(sel)) {
      if (visible(el)) out.push(sel + ' "' + (el.textContent || "").trim().slice(0, 40) + '"');
    }
  }
  const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
  for (let n = walker.nextNode(); n; n = walker.nextNode()) {
    const t = (n.textContent || "").trim();
    if (t && re.test(t) && n.parentElement && visible(n.parentElement)) out.push('"' + t.slice(0, 40) + '"');
  }
  return out;
})()`;

async function waitSettled(page: Page, what: string, timeout = 20_000): Promise<void> {
  try {
    await page.waitForFunction(`${LOADING_PROBE}.length === 0`, undefined, { timeout, polling: 250 });
  } catch {
    const still = (await page.evaluate(LOADING_PROBE)) as string[];
    throw new Error(
      `${what}: the screen still shows a loading state after ${timeout / 1000} s (${still.slice(0, 5).join("; ")})`,
    );
  }
  await page.evaluate("document.fonts.ready");
  // One more frame for layout that follows the last response.
  await page.waitForTimeout(600);
}

/** Shoot the full width of the viewport from the top of `selector` to its
 *  bottom, clipped to the viewport. */
async function shoot(page: Page, file: string, selector?: string): Promise<{ w: number; h: number }> {
  const { width, height } = page.viewportSize() ?? { width: WIDTH, height: HEIGHT };
  let top = 0;
  let bottom = height;
  if (selector) {
    const box = await page.locator(selector).first().boundingBox();
    if (!box) throw new Error(`${path.basename(file)}: nothing matches ${selector}`);
    top = Math.max(0, Math.floor(box.y));
    bottom = Math.min(height, Math.ceil(box.y + box.height));
    if (bottom - top < 100) {
      top = 0;
      bottom = height;
    }
  }
  // No pointer, no hover and no focus ring in a docs image.
  await page.mouse.move(0, 0);
  await page.evaluate("document.activeElement instanceof HTMLElement && document.activeElement.blur()");
  fs.mkdirSync(path.dirname(file), { recursive: true });
  await page.screenshot({
    path: file,
    clip: { x: 0, y: top, width, height: bottom - top },
    animations: "disabled",
    caret: "hide",
  });
  const size = { w: width * SCALE, h: (bottom - top) * SCALE };
  console.log(`  ✓ ${path.relative(REPO_ROOT, file)} (${size.w}x${size.h})`);
  return size;
}

async function newContext(browser: Browser, theme: Theme): Promise<BrowserContext> {
  return browser.newContext({
    viewport: { width: WIDTH, height: HEIGHT },
    deviceScaleFactor: SCALE,
    colorScheme: theme,
    reducedMotion: "reduce",
    locale: "en-US",
    timezoneId: "Europe/Oslo",
  });
}

// ── Kapi Desktop, from the Kapi Storybook ────────────────────────────────────

/**
 * What a shot must show, so a story that renders another screen fails the run
 * rather than writing a docs image of the wrong page. `heading` is the page
 * title (the `h1`); `marker` is an element only that screen renders, for a
 * screen whose title does not name it.
 */
type Shows = { heading: string | RegExp; marker?: string } | { heading?: string | RegExp; marker: string };

/** Each docs name, the story that shows that screen, and what it must show. */
type DesktopShot = {
  name: string;
  story: string;
  /** Wait for this before shooting; the story's own root is the default. */
  ready?: string;
} & Shows;

const DESKTOP_SHOTS: DesktopShot[] = [
  { name: "open", story: "components-openscreen--recent-folders", marker: '[data-slot="open-screen"]' },
  { name: "decide", story: "components-contexthub--whats-new", heading: / · Decide$/ },
  { name: "reader", story: "project-screens-reader--findings-with-fixes", marker: '[data-slot="reader-blocks"]' },
  { name: "rules", story: "project-screens-rules--kept-by", marker: '[data-slot="kept-rules"]' },
  { name: "share", story: "components-contexthub--share", heading: "Share", marker: '[data-slot="share-ladder"]' },
  { name: "review", story: "project-reviewpage--queue", heading: "Review", marker: '[data-slot="review-actions"]' },
  {
    name: "context-home",
    story: "components-apphome--several-projects",
    heading: "All projects",
    marker: '[data-slot="needs-you"]',
  },
];

/** Fail when the story shows another page than the one the shot names. */
async function assertShows(page: Page, shot: DesktopShot): Promise<void> {
  const root = page.locator("#storybook-root");
  const headings = (await root.locator("h1").allInnerTexts()).map((t) => t.trim());
  const problems: string[] = [];
  if (shot.heading !== undefined) {
    const want = shot.heading;
    const match = (t: string) => (typeof want === "string" ? t === want : want.test(t));
    if (!headings.some(match)) problems.push(`no page title ${String(want)}`);
  }
  if (shot.marker && !(await root.locator(shot.marker).first().isVisible())) {
    problems.push(`nothing visible matches ${shot.marker}`);
  }
  if (problems.length) {
    const shown = headings.length ? headings.map((h) => `"${h}"`).join(", ") : "none";
    throw new Error(`${shot.name} (${shot.story}): ${problems.join("; ")}; the page titles shown: ${shown}`);
  }
}

/** Serve a built Storybook directory on a free port. */
async function serveStatic(root: string): Promise<{ url: string; close: () => Promise<void> }> {
  const types: Record<string, string> = {
    ".html": "text/html",
    ".js": "text/javascript",
    ".mjs": "text/javascript",
    ".css": "text/css",
    ".json": "application/json",
    ".svg": "image/svg+xml",
    ".png": "image/png",
    ".woff2": "font/woff2",
    ".woff": "font/woff",
    ".wasm": "application/wasm",
  };
  const server = http.createServer((req, res) => {
    const rel = decodeURIComponent((req.url ?? "/").split("?")[0]);
    let file = path.join(root, rel);
    if (!file.startsWith(root)) {
      res.writeHead(403).end();
      return;
    }
    if (fs.existsSync(file) && fs.statSync(file).isDirectory()) file = path.join(file, "index.html");
    if (!fs.existsSync(file)) {
      res.writeHead(404).end();
      return;
    }
    res.writeHead(200, { "Content-Type": types[path.extname(file)] ?? "application/octet-stream" });
    fs.createReadStream(file).pipe(res);
  });
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  const { port } = server.address() as AddressInfo;
  return {
    url: `http://127.0.0.1:${port}`,
    close: () => new Promise((resolve) => server.close(() => resolve())),
  };
}

async function shootDesktop(outRoot: string, storybookUrl?: string, only?: string[]): Promise<void> {
  let base = storybookUrl?.replace(/\/+$/, "");
  let close = async () => {};
  if (!base) {
    const dir = path.join(REPO_ROOT, "storybook", "storybook-static");
    if (!fs.existsSync(path.join(dir, "iframe.html"))) {
      throw new Error(`no Storybook build at ${path.relative(REPO_ROOT, dir)}: run make kapi-storybook-build`);
    }
    const served = await serveStatic(dir);
    base = served.url;
    close = served.close;
  }
  const index = (await (await fetch(`${base}/index.json`)).json()) as { entries: Record<string, unknown> };
  const shots = only?.length ? DESKTOP_SHOTS.filter((s) => only.includes(s.name)) : DESKTOP_SHOTS;
  const missing = shots.filter((s) => !index.entries[s.story]).map((s) => s.story);
  if (missing.length) throw new Error(`the Storybook has no story ${missing.join(", ")}`);

  const browser = await chromium.launch();
  try {
    for (const theme of THEMES) {
      const context = await newContext(browser, theme);
      const page = await context.newPage();
      for (const shot of shots) {
        // The preview's theme decorator reads the `theme` global; the locale
        // global pins the English catalog.
        const url = `${base}/iframe.html?id=${shot.story}&viewMode=story&globals=theme:${theme};locale:en`;
        await page.goto(url, { waitUntil: "load" });
        await page.waitForSelector(shot.ready ?? "#storybook-root > *", { timeout: 30_000 });
        await waitSettled(page, shot.name);
        await assertShows(page, shot);
        await shoot(page, path.join(outRoot, theme, `${shot.name}.png`), "#storybook-root > *");
      }
      await context.close();
    }
  } finally {
    await browser.close();
    await close();
  }
}

// ── Kapi Desktop, the app on its real backend ────────────────────────────────

/** A picture of the app: the project's tab, the way to the screen, and what
 *  the screen must show. The window has the size of the picture. A narrow one
 *  keeps the text readable at the width of a docs page. */
type AppShot = {
  name: string;
  project: string;
  open: (page: Page) => Promise<void>;
  /** Every one of these must be visible. */
  shows: string[];
  width: number;
  height: number;
};

/** Click an entry of the app's sidebar. */
const sidebar = (page: Page, name: string) =>
  page.locator("[data-slot='sidebar-item']", { hasText: name }).first().click();

/** Click a tab under the title bar, such as Languages. */
const subTab = (page: Page, name: string) => page.getByRole("button", { name, exact: true }).first().click();

const APP_SHOTS: AppShot[] = [
  {
    name: "project-home",
    project: "KapiMart",
    open: (page) => sidebar(page, "Home"),
    shows: [
      "text=Last read",
      "[data-slot='needs-you']",
      "text=/\\d+ failing/",
      "[data-slot='overview-counts'] >> text=findings",
      "text=Not shipping yet",
    ],
    width: 1180,
    height: 900,
  },
  {
    name: "languages-to-translate",
    project: "compass",
    open: async (page) => {
      await sidebar(page, "Content");
      await subTab(page, "Languages");
    },
    // On a Claude subscription, the run line has no estimate of the tokens.
    shows: [
      "text=blocks to translate",
      "text=waiting for review",
      "text=/Next run: \\d+ recycled, \\d+ by the AI model/",
      "[data-slot='hero-subscription']",
    ],
    width: 1080,
    height: 356,
  },
  {
    name: "assistants-connected",
    project: "compass",
    open: async (page) => {
      await sidebar(page, "Settings");
      await subTab(page, "Assistants");
    },
    shows: [
      "[data-host='claude-code'][data-connected]:not([data-outdated])",
      "[data-host='cursor'][data-connected]",
      "[data-host='claude-desktop'] [data-slot='assistant-host-connect']",
    ],
    width: 1080,
    height: 700,
  },
  {
    name: "atlas-nordics",
    project: "KapiMart",
    open: async (page) => {
      await sidebar(page, "Context");
      await subTab(page, "Explore");
      await page.getByRole("button", { name: "Open the atlas" }).click();
      await page.getByRole("tab", { name: "Map", exact: true }).click();
    },
    shows: ["text=Across this map", "text=Norway >> visible=true"],
    width: 1180,
    height: 1060,
  },
];

async function shootApp(outRoot: string, url: string, only?: string[]): Promise<void> {
  const shots = only?.length ? APP_SHOTS.filter((s) => only.includes(s.name)) : APP_SHOTS;
  const browser = await chromium.launch();
  try {
    for (const theme of THEMES) {
      for (const shot of shots) {
        const context = await newContext(browser, theme);
        const page = await context.newPage();
        await page.setViewportSize({ width: shot.width, height: shot.height });
        await page.goto(url, { waitUntil: "load" });
        // The app opens the project it showed last. A click before that is
        // lost, so the project's page has to be there first.
        const home = page.locator("[data-slot='overview']");
        await home.waitFor({ timeout: 60_000 });
        await page.locator("[role='tab']", { hasText: shot.project }).first().click();
        await home.locator("h1", { hasText: shot.project }).waitFor({ timeout: 60_000 });
        await shot.open(page);
        for (const selector of shot.shows) {
          await page
            .locator(selector)
            .first()
            .waitFor({ timeout: 60_000 })
            .catch(async () => {
              const seen = path.join(os.tmpdir(), `shoot-docs-screens-${shot.name}-${theme}.png`);
              await page.screenshot({ path: seen });
              throw new Error(`${shot.name}: nothing visible matches ${selector}; the screen is in ${seen}`);
            });
        }
        await waitSettled(page, shot.name, 60_000);
        await shoot(page, path.join(outRoot, theme, `${shot.name}.png`));
        await context.close();
      }
    }
  } finally {
    await browser.close();
  }
}

// ── Bowrain web app, on the local stack ──────────────────────────────────────

const BASE = () => process.env.BOWRAIN_BACKEND_URL || "http://localhost:8080";

/** Mint a fresh session for the seeded owner through the server's device
 *  flow, as the seeder does, so a run never meets an expired token. */
async function deviceAuth(email: string, name: string): Promise<string> {
  const api = `${BASE()}/api/v1`;
  const form = (url: string, body: string) =>
    fetch(url, {
      method: "POST",
      headers: { "Content-Type": "application/x-www-form-urlencoded" },
      body,
      redirect: "manual",
    });
  const start = (await (await form(`${api}/auth/device/start`, "client_id=e2e-shared")).json()) as {
    user_code: string;
    device_code: string;
  };
  await form(
    `${api}/auth/device/verify`,
    `user_code=${start.user_code}&email=${encodeURIComponent(email)}&name=${encodeURIComponent(name)}`,
  );
  const poll = (await (
    await form(
      `${api}/auth/device/poll`,
      `device_code=${start.device_code}&grant_type=urn:ietf:params:oauth:grant-type:device_code`,
    )
  ).json()) as { access_token?: string };
  if (!poll.access_token) throw new Error(`device auth (${email}): no access_token; is the stack up?`);
  return poll.access_token;
}

interface WebCtx {
  page: Page;
  theme: Theme;
  /** `${BASE}/${workspace}` */
  ws: string;
  pid: string;
}

/** Open a workspace-relative path with the theme pinned. */
async function go(c: WebCtx, rel: string, ready: string): Promise<void> {
  const sep = rel.includes("?") ? "&" : "?";
  await c.page.goto(`${c.ws}${rel}${sep}theme=${c.theme}`, { waitUntil: "domcontentloaded" });
  try {
    await c.page.waitForSelector(ready, { timeout: 30_000 });
  } catch (err) {
    // Keep what the page showed, so a missing element can be told from a
    // page that never loaded.
    const shot = path.join(os.tmpdir(), `shoot-docs-screens-timeout-${c.theme}.png`);
    await c.page.screenshot({ path: shot }).catch(() => {});
    console.error(`  ✗ ${rel}: waited for ${ready}; the page is in ${shot}`);
    throw err;
  }
  await dismissDesktopPrompt(c.page);
}

async function dismissDesktopPrompt(page: Page): Promise<void> {
  const dismiss = page.getByTestId("dismiss-open-in-desktop");
  if (await dismiss.count()) await dismiss.first().click().catch(() => {});
}

interface WebShot {
  name: string;
  /** Reach the screen and leave it ready to shoot. */
  open: (c: WebCtx) => Promise<void>;
  /** The element the shot spans, top to bottom; the main pane by default. */
  crop?: string;
  /** The height of the window, for a screen that needs more than the usual one. */
  height?: number;
  /** A signed-out page. */
  anonymous?: boolean;
  /**
   * The document title the page sets, for a screen whose ready selector does
   * not name it alone. A shot whose page has another title fails the run.
   */
  title?: RegExp;
}

/** Fail when the page shows another screen than the one the shot names. */
async function assertWebShows(page: Page, shot: WebShot): Promise<void> {
  if (!shot.title) return;
  const title = await page.title();
  if (!shot.title.test(title)) {
    throw new Error(`${shot.name}: the page title is "${title}", not ${String(shot.title)}`);
  }
}

const MAIN = "main";

const WEB_SHOTS: WebShot[] = [
  {
    name: "login",
    anonymous: true,
    open: async (c) => {
      await c.page.goto(`${BASE()}/?theme=${c.theme}`, { waitUntil: "domcontentloaded" });
      await c.page.waitForSelector("button, a[href*='login'], form", { timeout: 30_000 });
    },
  },
  {
    name: "workspace-home",
    open: (c) => go(c, "", '[data-slot="feed-card"]'),
  },
  {
    name: "project-overview",
    open: async (c) => {
      await go(c, `?project=${c.pid}`, '[data-slot="needs-you-row"]');
      await c.page.waitForSelector('[data-slot="feed-card"]', { timeout: 20_000 });
      await c.page.waitForSelector('[data-slot="language-standing"]', { timeout: 20_000 });
    },
  },
  {
    name: "documents",
    open: (c) => go(c, `/content?project=${c.pid}`, '[data-slot="document"]'),
    title: /^Documents · /,
  },
  {
    name: "project-document",
    open: async (c) => {
      // The seed writes this document with a word its terms advise against.
      const doc = '[data-slot="document"][data-document="docs/account.md"]';
      await go(c, `/content?project=${c.pid}`, doc);
      await c.page.locator(`${doc} [data-slot="document-open"]`).click();
      await c.page.waitForSelector("[data-passage-mark]", { timeout: 30_000 });
      await c.page.locator('[data-slot="document-findings"] li').first().waitFor({ timeout: 20_000 });
      await c.page.waitForSelector('[data-slot="reader-rules"]', { timeout: 20_000 });
    },
  },
  {
    name: "project-rules",
    open: async (c) => {
      // The list also holds the terms Bowrain suggested. The question is the one
      // the seed recorded about two ways to write one name.
      const question = '[data-slot="review-item"][data-kind="suggestion"]';
      await go(c, `/review?project=${c.pid}&kind=suggestion`, question);
      await c.page.locator(question).filter({ hasText: "Help Centre" }).first().click();
      await c.page.waitForSelector('[data-slot="decide-question"]', { timeout: 20_000 });
    },
  },
  {
    name: "review-inbox",
    open: (c) => go(c, "/review", '[data-slot="review-item"]'),
  },
  {
    name: "review-session",
    open: async (c) => {
      const translation = '[data-slot="review-item"][data-kind="translation"]';
      await go(c, `/review?project=${c.pid}&kind=translation`, translation);
      // A sentence rather than the heading above it, in German.
      await c.page.locator(translation).filter({ hasText: "After you log in" }).first().click();
      await c.page.waitForSelector('[data-slot="review-translation"] [data-passage-place]', {
        timeout: 20_000,
      });
    },
  },
  {
    name: "review-plan-steps",
    height: 1040,
    open: async (c) => {
      await go(c, `/review?project=${c.pid}`, '[data-slot="review-item"]');
      await c.page.getByRole("button", { name: "Review plan" }).click();
      await c.page.getByRole("dialog").getByText("Failed checks", { exact: true }).waitFor({ timeout: 20_000 });
    },
    title: /^Review · /,
  },
  {
    name: "editor",
    open: async (c) => {
      await go(c, `/content?project=${c.pid}`, '[data-slot="document"][data-document="docs/account.md"]');
      await c.page
        .locator('[data-slot="document"][data-document="docs/account.md"] [data-slot="document-actions"]')
        .click();
      await c.page.getByRole("menuitem", { name: "Preview" }).click();
      await c.page.waitForSelector('[data-testid="file-preview"]', { timeout: 20_000 });
      await c.page.getByTestId("file-preview-translate").click();
      await c.page.waitForSelector('[data-testid="view-switcher"]', { timeout: 30_000 });
      await c.page.getByTestId("view-table").click();
      await c.page.getByText("After you log in, the dashboard shows your projects.").first().waitFor({ timeout: 20_000 });
    },
  },
  {
    name: "concepts",
    open: async (c) => {
      await go(c, "/context/terms", '[data-testid="concept-list"]');
      const row = c.page.getByTestId("concept-row").filter({ has: c.page.getByText("encryption", { exact: true }) });
      await (await row.count() ? row : c.page.getByTestId("concept-row")).first().click();
      await c.page.waitForSelector('[data-testid="concept-view"]', { timeout: 20_000 });
    },
  },
  {
    name: "voice-profile",
    open: async (c) => {
      await go(c, "/context/voice", 'text="Acme Voice"');
      await c.page.getByText("Acme Voice", { exact: true }).first().click();
      await c.page.getByRole("button", { name: /Tone$/ }).click();
      await c.page.getByText("Voice Preview").waitFor({ timeout: 20_000 });
    },
  },
  {
    name: "content-memory",
    open: async (c) => {
      await go(c, "/context/memory", '[data-slot="memory-pair"]');
      await c.page.locator('[data-slot="memory-pair"]').first().click();
      await c.page.waitForSelector('[data-slot="memory-pair-detail"]', { timeout: 20_000 });
    },
  },
  {
    name: "members",
    open: (c) => go(c, "/settings/people", '[data-testid="invite-manager"]'),
    title: / · People · /,
  },
  {
    name: "automations",
    open: async (c) => {
      // The seed's push to the Help Center project ran its automation once.
      const heading = c.page.locator("h3", { hasText: "Automation Runs" });
      await go(c, `/settings/automations?project=${c.pid}`, "h3");
      await heading.waitFor({ timeout: 20_000 });
      await heading.locator("xpath=following-sibling::*[1]").click();
      await c.page.getByText(/^Run [0-9a-zA-Z]{8}/).first().waitFor({ timeout: 20_000 });
    },
  },
  {
    name: "settings",
    open: (c) => go(c, "/settings", '[data-testid="settings-heading"]'),
    title: / · General · /,
  },
];

async function shootBowrain(outRoot: string, only?: string[]): Promise<void> {
  loadEnv();
  const slug = process.env.BOWRAIN_WORKSPACE_SLUG || "bowmart";
  const pid = process.env.BOWRAIN_SCREENS_PROJECT_ID;
  if (!pid) throw new Error("BOWRAIN_SCREENS_PROJECT_ID is not set in harness/.env: run make -C harness seed");
  const email = process.env.BOWRAIN_ALICE_EMAIL || "admin@example.com";
  const name = process.env.BOWRAIN_ALICE_NAME || "Alex Rivera";
  const host = new URL(BASE()).hostname;
  const shots = only?.length ? WEB_SHOTS.filter((s) => only.includes(s.name)) : WEB_SHOTS;

  let session: { token: string; at: number } | undefined;
  const browser = await chromium.launch();
  try {
    for (const theme of THEMES) {
      for (const shot of shots) {
        // A fresh context per shot: no state carries between screens, and the
        // session never runs out mid-pass.
        const context = await newContext(browser, theme);
        await context.addCookies([
          { name: "neokapi-theme", value: theme, domain: host, path: "/", sameSite: "Lax", secure: false },
        ]);
        if (!shot.anonymous) {
          // The server limits device-flow starts, and a token lives 15 min:
          // mint one and renew it after ten.
          if (!session || Date.now() - session.at > 10 * 60_000) {
            session = { token: await deviceAuth(email, name), at: Date.now() };
          }
          const token = session.token;
          await context.addCookies([
            { name: "bowrain_session", value: token, domain: host, path: "/api/", httpOnly: true, sameSite: "Lax", secure: false },
          ]);
        }
        const page = await context.newPage();
        if (shot.height) await page.setViewportSize({ width: WIDTH, height: shot.height });
        await page.addInitScript((m) => {
          try {
            localStorage.setItem("neokapi-theme", m);
          } catch {
            /* storage unavailable */
          }
        }, theme);
        const c: WebCtx = { page, theme, ws: `${BASE()}/${slug}`, pid };
        await shot.open(c);
        await waitSettled(page, shot.name);
        await assertWebShows(page, shot);
        await shoot(page, path.join(outRoot, theme, `${shot.name}.png`), shot.crop ?? (shot.anonymous ? undefined : MAIN));
        await context.close();
      }
    }
  } finally {
    await browser.close();
  }
}

// ── CLI ──────────────────────────────────────────────────────────────────────

async function main(): Promise<void> {
  const [mode, out, ...rest] = process.argv.slice(2);
  const flag = (f: string) => {
    const i = rest.indexOf(f);
    return i >= 0 ? rest[i + 1] : undefined;
  };
  if (!out || (mode !== "bowrain" && mode !== "desktop" && mode !== "app")) {
    console.error(
      "usage: shoot-docs-screens.ts bowrain|desktop|app <out-root> [--storybook <url>] [--page <url>] [--only a,b]",
    );
    process.exit(2);
  }
  const outRoot = path.resolve(out);
  const only = flag("--only")?.split(",");
  console.log(`${mode} → ${path.relative(REPO_ROOT, outRoot) || outRoot}`);
  if (mode === "desktop") await shootDesktop(outRoot, flag("--storybook"), only);
  else if (mode === "app") await shootApp(outRoot, flag("--page") ?? "http://localhost:5174/real.html", only);
  else await shootBowrain(outRoot, only);
}

main().catch((err) => {
  console.error(err instanceof Error ? err.message : err);
  process.exit(1);
});
