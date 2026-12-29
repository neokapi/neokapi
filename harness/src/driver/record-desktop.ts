/**
 * record-desktop.ts — record a Kapi Desktop walkthrough screencast.
 *
 * Drives the REAL Kapi Desktop UI (apps/kapi-desktop/frontend `demo.html`,
 * which mounts the genuine IconSidebar + TermsBrowser + MemoryBrowser with
 * in-browser sample data) in Chromium via Playwright, with a visible human-like
 * cursor and ripple clicks (see cursor-helper.ts). Records a light + dark
 * `.webm` and a `screencast.json` of timed beats (+ zoom regions) into
 * public/<id>/, which the Remotion "desktop" scene replays inside the macOS
 * window frame.
 *
 * Self-contained: starts the frontend `vp dev` server itself (unless DEMO_URL
 * is set), records both themes, and shuts the server down.
 */
import fs from "node:fs";
import path from "node:path";
import net from "node:net";
import os from "node:os";
import { spawn, execFileSync, type ChildProcess } from "node:child_process";
import { chromium, type Page, type Browser, type Locator } from "playwright";
import { demoFixturesDir, ensureDir, KAPI_BIN, publicDemoDir, REPO_ROOT } from "../lib/paths.ts";
import { carryFolder, CLICK_LEAD_MS, injectCursor, moveTo, humanClick, humanType, idle, setClickSink } from "./cursor-helper.ts";
import { loadEnv } from "../lib/env.ts";
import { FULL_WINDOW_FIT, frameGeometry, isWebDemo, MAX_CROP_SCALE, regionFit, unionRect } from "../lib/crop.ts";
import type { ElementBox } from "../lib/crop.ts";
import { cueAt, narrationCues, type Cue } from "../lib/cues.ts";
import type { PhoneClip } from "../types.ts";
import { Phone } from "./phone.ts";

// Load harness/.env (the seed writes BOWRAIN_SESSION_TOKEN etc. there) BEFORE
// the module-level BOWRAIN_* consts below read process.env. loadEnv() is
// idempotent, so run.ts's own call later is a no-op. Without this, importing
// this module during run.ts's import phase would capture an empty token.
loadEnv();

// The recording is the composition's own frame size, so a full-window beat
// shows the app at 1:1 and a region beat crops into it rather than up-scaling
// a smaller capture.
const WIDTH = 1920;
const HEIGHT = 1080;

/** The app's window in CSS pixels, which is what a walk's coordinates count in. */
interface WindowSize {
  width: number;
  height: number;
}
const FULL_WINDOW: WindowSize = { width: WIDTH, height: HEIGHT };

/**
 * A window of the frame's shape that is `width` CSS pixels wide. The browser
 * draws it larger, so the recording keeps its 1920x1080 and the app's text is
 * bigger in it.
 */
function windowOfWidth(width: number | undefined): WindowSize {
  return width ? { width, height: Math.round((width * HEIGHT) / WIDTH) } : FULL_WINDOW;
}

type ThemeMode = "light" | "dark";

/** A normalized [0,1] zoom rect over the video, or null for the full frame. */
export interface ZoomRect {
  x: number;
  y: number;
  w: number;
  h: number;
}
export interface Beat {
  id: string;
  /** Seconds from the start of the recording. */
  tStart: number;
  tEnd: number;
  zoom: ZoomRect | null;
  /** Seconds from the start of the recording at which the region first showed, when later than tStart. */
  zoomAt?: number;
  /** How the beat opens when the distance from the shot before it does not determine it (see types.ts). */
  opens?: "wide" | "close";
  /** The element the beat's highlight selector resolved to, when the manifest named one. */
  highlight?: ZoomRect | null;
  /** The recording of a beat filmed on the phone, which its times then count in. */
  clip?: PhoneClip;
}

/**
 * What demo.yaml asks of one beat, by beat id (see NarrationSpec): how long to
 * keep it on camera, which elements to crop to once its actions have settled,
 * and which element to draw a box around.
 */
export interface BeatSpec {
  hold?: number;
  cropSelectors?: string[];
  highlightSelector?: string;
  /** The beat's `zoom`, so a warning can name the scale the shot would land at. */
  zoom?: number;
  /** Whether the scene carries a chapter line, which shortens the crop area. */
  caption?: boolean;
}
export interface Screencast {
  /** The recorded window in the page's own pixels; the video itself has the frame's size. */
  width: number;
  height: number;
  video: Record<ThemeMode, string>;
  /** Beats recorded per theme (pacing is near-identical, but kept exact). */
  beats: Record<ThemeMode, Beat[]>;
  /** Seconds from the start of each recording at which the cursor clicked. */
  clicks?: Record<ThemeMode, number[]>;
}

const FRONTEND_DIR = path.join(REPO_ROOT, "apps", "kapi-desktop", "frontend");

// Bowrain Desktop recording: the Wails app is a thick client to bowrain-server.
// We host its real backend.App over the wbridge (bowrain/apps/bowrain/cmd/wbridge)
// and serve the real frontend (real.html) in a browser, auto-connecting to a
// running server via BOWRAIN_TOKEN. Distinct ports from kapi-desktop's wbridge.
const BOWRAIN_DESKTOP_DIR = path.join(REPO_ROOT, "bowrain", "apps", "bowrain");
const BOWRAIN_FRONTEND_DIR = path.join(BOWRAIN_DESKTOP_DIR, "frontend");
const BW_ISO = path.join(os.tmpdir(), "bowrain-desktop-demo");
const BW_WBRIDGE_PORT = 5275;
const BW_VITE_PORT = 5274;

function waitPort(port: number, timeoutMs: number): Promise<void> {
  const deadline = Date.now() + timeoutMs;
  return new Promise((resolve, reject) => {
    const tick = () => {
      // Use "localhost" with dual-stack auto-select: Vite binds IPv6 ([::1]) while
      // the Go bridge binds IPv4 (127.0.0.1), so probing a single family misses one.
      const sock = net.connect({ port, host: "localhost", autoSelectFamily: true });
      sock.once("connect", () => {
        sock.destroy();
        resolve();
      });
      sock.once("error", () => {
        sock.destroy();
        if (Date.now() > deadline) reject(new Error(`dev server :${port} did not start in ${timeoutMs}ms`));
        else setTimeout(tick, 400);
      });
    };
    tick();
  });
}

/**
 * Refuse to start a bridge or dev server on a port something already answers
 * on. waitPort cannot tell a fresh server from a leftover one, and Vite moves
 * to the next free port instead of failing, so a listener left behind by an
 * earlier recording (a deleted worktree's dev server, say) is what the walk
 * films: a page served from a root that no longer exists.
 */
function assertPortFree(port: number, what: string): Promise<void> {
  return new Promise((resolve, reject) => {
    const sock = net.connect({ port, host: "localhost", autoSelectFamily: true });
    sock.once("connect", () => {
      sock.destroy();
      reject(
        new Error(
          `${what}: port ${port} is already in use. A server from an earlier recording is still ` +
            `running; stop it (lsof -nP -iTCP:${port} -sTCP:LISTEN) and retry.`,
        ),
      );
    });
    sock.once("error", () => {
      sock.destroy();
      resolve();
    });
  });
}

/**
 * Stop a spawned server together with everything it forked. `vp dev` runs Vite
 * in a child of its own, and a signal to the launcher alone leaves that child
 * listening; the process is spawned detached, so its group id is its pid.
 */
function stopTree(child: ChildProcess): void {
  if (child.pid === undefined) return;
  try {
    process.kill(-child.pid, "SIGTERM");
  } catch {
    child.kill("SIGTERM");
  }
}

/** The left edge and width of a shot whose top and bottom are measured. */
interface Band {
  x: number;
  w: number;
}

const KAPI_DESKTOP_DIR = path.join(REPO_ROOT, "apps", "kapi-desktop");
// Isolated roots so the real app never touches the developer's own data
// (honored via KAPI_CONFIG_DIR / KAPI_SERVER_CONFIG_DIR / KAPI_HOME_DIR /
// KAPI_DESKTOP_CONFIG_DIR, see
// backend/paths.go). The home dir holds created projects (project walkthrough).
//
// The temporary directory is named by its real path. On macOS os.tmpdir() is a
// symlink under /var, and the backend records a checkout by its resolved
// /private/var path, so with the link as KAPI_HOME_DIR the app could not
// shorten a checkout to ~/KapiProjects/… and the take showed the whole path.
const ISO_BASE = path.join(fs.realpathSync(os.tmpdir()), "kapi-desktop-demo");
const ISO_DIR = path.join(ISO_BASE, "kapi");
const ISO_HOME = path.join(ISO_BASE, "home");
const ISO_DESKTOP = path.join(ISO_BASE, "desktop");
// The data root holds the workspace: every project's terms, voice profiles,
// content memory and recorded decisions. KAPI_DATA_DIR names it outright, so
// a sample created on camera registers here and never in the developer's own
// workspace (core/dataroot). It sits where a Mac keeps it, under the
// isolated home, so the app names it ~/Library/Application Support/kapi.
const ISO_DATA = path.join(ISO_HOME, "Library", "Application Support", "kapi");
const ISO_XDG_DATA = path.join(ISO_BASE, "xdg-data");
/** The person the app records what is done on camera under. */
const ISO_GIT_CONFIG = path.join(ISO_BASE, "gitconfig");
const PERSON = { name: "Alex Berg", email: "alex@example.com" };
const ICU_PKGCONFIG = "/opt/homebrew/opt/icu4c/lib/pkgconfig";
// The wbridge is built from source (no release ldflags), so core/version.Version
// defaults to "dev". The plugin registry filters by min_kapi_version (okapi-bridge
// requires ≥1.0.0), so stamp a real version or live plugin installs are rejected.
const KAPI_VERSION = "1.0.9";

// ── Bowrain web recording target ─────────────────────────────────────────────
// Bowrain web demos record the real bowrain web app (a browser SPA talking to a
// running bowrain-server) instead of the kapi-desktop wbridge. Auth is a
// device-flow JWT (BOWRAIN_SESSION_TOKEN) planted as the `bowrain_session`
// cookie — the SPA loads straight into the authenticated workspace, no Keycloak.
const BOWRAIN_BASE = process.env.BOWRAIN_BACKEND_URL || "http://localhost:8080";
const BOWRAIN_TOKEN = process.env.BOWRAIN_SESSION_TOKEN || "";

// ── Two users ────────────────────────────────────────────────────────────────
// The review walk shows two people at work in one workspace, with two real
// sign-ins. The camera is on Alice (BOWRAIN_SESSION_TOKEN); a second browser,
// off camera, is signed in as Bob (BOWRAIN_PEER_TOKEN), another member of the
// workspace. harness/scripts/seed-collaboration.mjs makes both and prints the
// tokens, the project, the file and the language the walk uses.
const BOWRAIN_PEER_TOKEN = process.env.BOWRAIN_PEER_TOKEN || "";
const BOWRAIN_PEER_NAME = process.env.BOWRAIN_PEER_NAME || "Maria Schmidt";
/** The id of the booted iOS simulator a walk films its phone beats on. */
const PHONE_SIMULATOR = process.env.PHONE_SIMULATOR || "";
/** Which of its displays to record, when it folds and has two. */
const PHONE_DISPLAY = process.env.PHONE_DISPLAY || undefined;
// The file the Bowrain walks work on (written to harness/.env by
// scripts/seed-bowrain.ts). Review narrows to it by its name.
const BOWRAIN_PROJECT_ID = process.env.BOWRAIN_PROJECT_ID || "";
const BOWRAIN_ITEM_NAME = process.env.BOWRAIN_ITEM_NAME || "";
const BOWRAIN_COLLAB_LOCALE = process.env.BOWRAIN_COLLAB_LOCALE || "fr";
// The two review-queue rows the separation-of-duties beats need: one target Bob
// wrote (Alice may approve it) and one Alice wrote (the server refuses her).
// Both are printed by harness/scripts/seed-collaboration.mjs.
const BOWRAIN_PEER_BLOCK_ID = process.env.BOWRAIN_PEER_BLOCK_ID || "";
const BOWRAIN_SELF_BLOCK_ID = process.env.BOWRAIN_SELF_BLOCK_ID || "";
// The one block of the recording file the terms store decides for, as its
// source text reads and as the term it carries. seed-bowrain.ts asks the
// server which block that is (`ensureTermAnchor`) and writes both here, so the
// governance walk can step to it and say what went wrong when the sidebar it
// narrates does not arrive.
const BOWRAIN_TERM_BLOCK_TEXT = process.env.BOWRAIN_TERM_BLOCK_TEXT || "";
const BOWRAIN_TERM_TEXT = process.env.BOWRAIN_TERM_TEXT || "";

/** Resolve the workspace slug for the session token. An explicit
 *  BOWRAIN_WORKSPACE_SLUG wins (a seed run prints the exact one to use, which
 *  matters when several workspaces exist); otherwise fall back to the first. */
async function bowrainWorkspaceSlug(): Promise<string> {
  if (process.env.BOWRAIN_WORKSPACE_SLUG) return process.env.BOWRAIN_WORKSPACE_SLUG;
  const r = await fetch(`${BOWRAIN_BASE}/api/v1/workspaces`, {
    headers: { Authorization: `Bearer ${BOWRAIN_TOKEN}` },
  });
  if (!r.ok) throw new Error(`bowrain: GET /workspaces ${r.status}`);
  const data = (await r.json()) as unknown;
  const ws = (Array.isArray(data) ? data : (data as { workspaces?: unknown[] }).workspaces ?? []) as Array<{ slug: string }>;
  if (!ws.length) throw new Error("bowrain: no workspaces for BOWRAIN_SESSION_TOKEN — seed first");
  return ws[0].slug;
}

interface BowrainCookie {
  name: string;
  value: string;
  domain: string;
  path: string;
  httpOnly: boolean;
  sameSite: "Lax";
  secure: boolean;
}

/** Plant the bowrain session cookie so an SPA context loads authenticated.
 *  Defaults to the recorded user's token; pass a token to authenticate a peer
 *  (off-camera) context as a different user. */
async function bowrainAuthCookie(token: string = BOWRAIN_TOKEN): Promise<BowrainCookie> {
  const u = new URL(BOWRAIN_BASE);
  return {
    name: "bowrain_session",
    value: token,
    domain: u.hostname,
    path: "/api/",
    httpOnly: true,
    sameSite: "Lax",
    secure: u.protocol === "https:",
  };
}

/**
 * Launch the off-camera peer (Bob): a second browser context authenticated as a
 * different user (BOWRAIN_PEER_TOKEN), in its own headless browser so it never
 * lands in the recorded video. Returns a PeerSession the walk drives, plus a
 * teardown. The recorded user sees only what the peer changes on the server.
 */
async function launchPeer(slug: string): Promise<{ peer: PeerSession; teardown: () => Promise<void> }> {
  const browser = await chromium.launch();
  const context = await browser.newContext({
    viewport: { width: WIDTH, height: HEIGHT },
    deviceScaleFactor: 1,
    ignoreHTTPSErrors: true,
  });
  await context.addCookies([await bowrainAuthCookie(BOWRAIN_PEER_TOKEN)]);
  const page = await context.newPage();
  // Land the peer in the authenticated workspace so its session is warm.
  await page.goto(`${BOWRAIN_BASE}/${slug}`, { waitUntil: "domcontentloaded" }).catch(() => {});

  const peer: PeerSession = {
    page,
    name: BOWRAIN_PEER_NAME,
    act: async (fn) => {
      await fn(page);
    },
  };

  return {
    peer,
    teardown: async () => {
      await context.close().catch(() => {});
      await browser.close().catch(() => {});
    },
  };
}

/** Env for the Go builds/run: cgo + fts5 deps + isolated config/home roots. */
function goEnv(extra: Record<string, string> = {}): NodeJS.ProcessEnv {
  const pkg = fs.existsSync(ICU_PKGCONFIG)
    ? `${ICU_PKGCONFIG}:${process.env.PKG_CONFIG_PATH ?? ""}`
    : process.env.PKG_CONFIG_PATH ?? "";
  return {
    ...process.env,
    CGO_ENABLED: "1",
    PKG_CONFIG_PATH: pkg,
    KAPI_CONFIG_DIR: ISO_DIR,
    // The server sign-in, whose variable wins over KAPI_CONFIG_DIR, and an
    // exported token, which signs in before any file is read. A recording that
    // uses a server names it in extra.
    KAPI_SERVER_CONFIG_DIR: path.join(ISO_DIR, "kapi-server"),
    KAPI_SERVER_TOKEN: "",
    KAPI_SERVER_URL: "",
    KAPI_HOME_DIR: ISO_HOME,
    KAPI_DESKTOP_CONFIG_DIR: ISO_DESKTOP,
    KAPI_DATA_DIR: ISO_DATA,
    // KAPI_DATA_DIR wins over XDG_DATA_HOME for the workspace; this keeps the
    // user plugin root and anything else kapi derives from it isolated too.
    XDG_DATA_HOME: ISO_XDG_DATA,
    XDG_CACHE_HOME: path.join(ISO_BASE, "xdg-cache"),
    // Discover plugins ONLY from the isolated config dir — never the developer's
    // or the machine's globally-installed plugins (so the recorded plugin list
    // is just what the demo installs). Named explicitly rather than relying on
    // the KAPI_CONFIG_DIR-derived default, matching the CLI/harness contract
    // (see kapiIsolationEnv in lib/paths.ts).
    KAPI_PLUGINS_DIR: path.join(ISO_DIR, "plugins"),
    KAPI_PLUGINS_DIR_ONLY: "1",
    // Never bind the repo's dogfood kapi.yaml via the upward project walk: these
    // backend processes run from an in-repo cwd, and desktop projects are opened
    // explicitly, so discovery must stay off.
    KAPI_NO_PROJECT: "1",
    ...extra,
  };
}

/**
 * Env for the Kapi Desktop backend on camera. No provider key and no coding
 * agent's marker reaches it from the shell the recording runs in: a key would
 * tell the app a model is connected, and a marker would record what the person
 * does as an agent's. Who the person is comes from a git configuration of its
 * own, so no real name or address is on screen.
 */
function appEnv(extra: Record<string, string> = {}): NodeJS.ProcessEnv {
  const env = goEnv({
    GIT_CONFIG_GLOBAL: ISO_GIT_CONFIG,
    GIT_CONFIG_NOSYSTEM: "1",
    KAPI_PARSE_CACHE_DIR: "",
    KAPI_TELEMETRY: "0",
    ...extra,
  });
  for (const name of Object.keys(env)) {
    if (/_(API_KEY|AUTH_TOKEN)$/.test(name)) delete env[name];
  }
  for (const name of ["CLAUDECODE", "CLAUDE_CODE_SESSION_ID", "CODEX_SESSION_ID"]) delete env[name];
  return env;
}

function runToCompletion(cmd: string, args: string[], opts: { cwd: string; env: NodeJS.ProcessEnv }): Promise<void> {
  return new Promise((resolve, reject) => {
    const c = spawn(cmd, args, { ...opts, stdio: "inherit" });
    c.on("error", reject);
    c.on("exit", (code) => (code === 0 ? resolve() : reject(new Error(`${cmd} ${args.join(" ")} exited ${code}`))));
  });
}

/** The port of the Kapi Desktop backend. HARNESS_BRIDGE_PORT sets another one when 5175 is in use on this machine. */
const BRIDGE_PORT = Number(process.env.HARNESS_BRIDGE_PORT || 5175);
const BRIDGE_URL = `http://127.0.0.1:${BRIDGE_PORT}/wbridge`;

/** Call a method of the Kapi Desktop backend, as the app's own frontend does. */
async function callBridge<T = unknown>(method: string, args: unknown[] = []): Promise<T> {
  const r = await fetch(BRIDGE_URL, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ method, args }),
  });
  const text = await r.text();
  if (!r.ok) throw new Error(`${method}: ${text}`);
  return (text ? JSON.parse(text) : null) as T;
}

interface RealStack {
  url: string;
  /** Start the app over with nothing in it: no project, no model, no plugin, no setting. */
  fresh: () => Promise<void>;
  teardown: () => Promise<void>;
}

/**
 * Start the REAL desktop stack, isolated from the developer's data:
 *   1. build the wbridge HTTP server hosting the real backend.App
 *   2. run the frontend Vite dev server (serves real.html)
 * `fresh` then starts the backend on empty folders, once for each theme, so
 * both passes begin at the same first start. `go` builds need cgo + fts5 + icu4c.
 */
async function startRealStack(): Promise<RealStack> {
  console.log("  · building wbridge (real backend over HTTP)");
  const bridgeBin = path.join(os.tmpdir(), "kapi-wbridge-rec");
  await runToCompletion(
    "go",
    ["build", "-tags", "fts5", "-ldflags", `-X github.com/neokapi/neokapi/core/version.Version=${KAPI_VERSION}`, "-o", bridgeBin, "./cmd/wbridge"],
    { cwd: KAPI_DESKTOP_DIR, env: goEnv() },
  );
  let bridge: ChildProcess | undefined;
  const stopBridge = async () => {
    const running = bridge;
    bridge = undefined;
    if (!running || running.exitCode !== null) return;
    const gone = new Promise((resolve) => running.once("exit", resolve));
    running.kill("SIGTERM");
    await gone;
  };
  const fresh = async () => {
    await stopBridge();
    await assertPortFree(BRIDGE_PORT, "kapi-desktop wbridge");
    fs.rmSync(ISO_BASE, { recursive: true, force: true });
    for (const dir of [ISO_DIR, ISO_HOME]) fs.mkdirSync(dir, { recursive: true });
    fs.writeFileSync(ISO_GIT_CONFIG, `[user]\n\tname = ${PERSON.name}\n\temail = ${PERSON.email}\n`);
    // It starts in the empty home: a checkout's own git configuration would
    // name the person before the one written above.
    bridge = spawn(bridgeBin, [], { cwd: ISO_HOME, env: appEnv({ WBRIDGE_PORT: String(BRIDGE_PORT) }), stdio: "ignore" });
    await waitPort(BRIDGE_PORT, 60_000);
  };

  console.log("  · starting frontend dev server (:5174)");
  // --force re-optimizes deps on every recording, ignoring node_modules/.vite/deps.
  // A prebundle cached by an older toolchain raises "__name is not defined" when
  // the app mounts, and a recording carries on over a page that failed to render:
  // the walk times out on its first selector, or films an empty frame. The
  // bowrain dev server below already forces it for exactly this; both need it.
  await assertPortFree(5174, "kapi-desktop frontend dev server");
  const vite = spawn("vp", ["dev", "--force", "--strictPort"], {
    cwd: FRONTEND_DIR,
    env: { ...process.env, FORCE_COLOR: "0", VITE_WBRIDGE_URL: BRIDGE_URL },
    stdio: "ignore",
    detached: true,
  });
  process.once("exit", () => stopTree(vite));
  await waitPort(5174, 120_000);

  return {
    url: "http://localhost:5174/real.html",
    fresh,
    teardown: async () => {
      await stopBridge();
      stopTree(vite);
      await new Promise((r) => setTimeout(r, 600));
    },
  };
}

/**
 * Start the REAL Bowrain Desktop stack for recording, isolated from user data
 * and auto-connected to a running bowrain-server:
 *   1. build + run the bowrain wbridge (hosts the real backend.App over HTTP),
 *      with BOWRAIN_TOKEN so it auto-connects to BOWRAIN_BACKEND_URL on first call.
 *   2. run the real frontend (real.html) via Vite.
 * Returns the recording URL + teardown. Requires a device-flow JWT in
 * BOWRAIN_SESSION_TOKEN (the same token the web target uses) and a reachable
 * server at BOWRAIN_BACKEND_URL (default http://localhost:8080).
 */
async function startBowrainStack(): Promise<{ url: string; teardown: () => Promise<void> }> {
  const token = process.env.BOWRAIN_SESSION_TOKEN || process.env.BOWRAIN_TOKEN || "";
  if (!token) throw new Error("bowrain desktop record: set BOWRAIN_SESSION_TOKEN (device-flow JWT)");
  const server = process.env.BOWRAIN_BACKEND_URL || "http://localhost:8080";

  fs.rmSync(BW_ISO, { recursive: true, force: true });
  fs.mkdirSync(BW_ISO, { recursive: true });

  console.log("  · building + starting bowrain wbridge (real backend over HTTP)");
  const bridgeBin = path.join(os.tmpdir(), "bowrain-wbridge-rec");
  await runToCompletion("go", ["build", "-o", bridgeBin, "./cmd/wbridge"], {
    cwd: BOWRAIN_DESKTOP_DIR,
    env: goEnv(),
  });
  await assertPortFree(BW_WBRIDGE_PORT, "bowrain wbridge");
  // Keep the backend's own log: with its stdio discarded, a walk that timed
  // out says only what was still on screen.
  // Outside BW_ISO, which the next take wipes before it starts: the log of the
  // run that failed is the one worth reading.
  const bridgeLog = path.join(os.tmpdir(), "bowrain-wbridge-rec.log");
  const bridgeLogFd = fs.openSync(bridgeLog, "a");
  const bridge = spawn(bridgeBin, [], {
    env: goEnv({
      BOWRAIN_DESKTOP_CONFIG_DIR: BW_ISO,
      KAPI_SERVER_URL: server,
      BOWRAIN_TOKEN: token,
      WBRIDGE_PORT: String(BW_WBRIDGE_PORT),
      KAPI_PLUGIN_DIR: path.join(BW_ISO, "plugins"),
    }),
    stdio: ["ignore", bridgeLogFd, bridgeLogFd],
  });
  console.log(`  · bowrain desktop backend log: ${bridgeLog}`);
  await waitPort(BW_WBRIDGE_PORT, 60_000);

  // Prime the server connection: the first GetConnectionState triggers the
  // BOWRAIN_TOKEN auto-connect (a cold gRPC dial). Do it here so the connection
  // is already established when the frontend loads — otherwise the dashboard
  // races the cold connect and can miss the ready selector.
  const bridgeURL = `http://127.0.0.1:${BW_WBRIDGE_PORT}/wbridge`;
  const callBridge = async (method: string, args: unknown[] = []): Promise<unknown> => {
    const r = await fetch(bridgeURL, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ method, args }),
    });
    return r.json();
  };
  const connectDeadline = Date.now() + 30_000;
  for (;;) {
    try {
      const info = (await callBridge("GetConnectionState")) as { state?: string };
      if (info.state === "connected") {
        console.log("  · bowrain desktop connected to server");
        break;
      }
    } catch {
      /* wbridge not ready yet */
    }
    if (Date.now() > connectDeadline) {
      console.warn("  ! bowrain desktop did not reach connected state; recording anyway");
      break;
    }
    await new Promise((r) => setTimeout(r, 1000));
  }
  // Select the first workspace so the backend has an active workspace (the
  // frontend doesn't auto-select on a cold backend).
  try {
    const wss = (await callBridge("GetServerWorkspaces")) as Array<{ slug?: string }>;
    const slug = process.env.BOWRAIN_WORKSPACE_SLUG || wss?.[0]?.slug;
    if (slug) {
      await callBridge("SelectWorkspace", [slug]);
      console.log(`  · selected workspace ${slug}`);
    }
  } catch {
    /* best effort; the frontend can still drive selection */
  }

  console.log(`  · starting bowrain frontend dev server (:${BW_VITE_PORT})`);
  // --force re-optimizes deps on every recording, ignoring node_modules/.vite/deps.
  // A stale prebundle cached by an older toolchain (pre-rolldown-1.0.3, before the
  // keepNames `__name` helper-injection fix) re-triggers "__name is not defined"
  // the moment the recharts dashboard mounts — blanking the page. Forcing a fresh
  // prebundle with the current rolldown is the operational guard.
  await assertPortFree(BW_VITE_PORT, "bowrain frontend dev server");
  const vite = spawn("vp", ["dev", "--force", "--strictPort", "--port", String(BW_VITE_PORT)], {
    cwd: BOWRAIN_FRONTEND_DIR,
    env: { ...process.env, FORCE_COLOR: "0" },
    stdio: "ignore",
    detached: true,
  });
  process.once("exit", () => stopTree(vite));
  await waitPort(BW_VITE_PORT, 120_000);

  return {
    url: `http://localhost:${BW_VITE_PORT}/real.html`,
    teardown: async () => {
      bridge.kill("SIGTERM");
      stopTree(vite);
      await new Promise((r) => setTimeout(r, 600));
    },
  };
}

// ── Walkthrough scripts ───────────────────────────────────────────────────
// Each demo has its own walkthrough keyed by id. A WalkCtx gives every script
// the same timed-beat + element-zoom helpers; the per-beat zoom frames the real
// component (from its bounding box) so nothing is cut off.

/** What a phone beat does: a Maestro flow, and when its gesture falls. */
interface PhoneAct {
  flow: string;
  env?: Record<string, string>;
  word?: string;
  at?: number;
  /** Which gesture `word` names, from 0; the last when left out. */
  gesture?: number;
  /** The beat's length without a `hold` or a narration. */
  seconds: number;
}

interface WalkCtx {
  page: Page;
  /** The app's window, in the pixels the page counts in. */
  view: WindowSize;
  /** A fixed-rect beat (sidebar/full views). zoom=null → full frame. */
  beat: (id: string, zoom: ZoomRect | null, fn: () => Promise<void>) => Promise<void>;
  /** A beat whose zoom is derived from elements AFTER its actions settle. */
  beatEls: (id: string, selectors: string[], fn: () => Promise<void>, region?: ZoomRect | Band, opts?: Pick<Beat, "opens">) => Promise<void>;
  /**
   * A beat whose subject moves while it is on camera: the walk marks each
   * element as it stands at that moment, and the crop is the union of the
   * marked boxes. A row acted on and the rule it became sit in different
   * places, and no element on the page at the end holds both.
   */
  beatSpan: (id: string, fn: (mark: (target: Locator) => Promise<void>) => Promise<void>) => Promise<void>;
  /** Move the visible cursor onto an element's centre. */
  cursorTo: (selector: string, duration?: number) => Promise<void>;
  /**
   * Wait, inside a beat, until its narration speaks `word` (the first word of
   * the beat's captions that matches it, case and punctuation aside), so an
   * act lands as the narration names it. Without captions, or without the
   * word, it waits until `fallbackSec` from the beat's start.
   */
  cue: (word: string, fallbackSec: number, nth?: number) => Promise<void>;
  /**
   * Click an element so that the click falls on the moment `word` is spoken
   * (for the `nth` time, from 1). The cursor sets off before it, and goes to
   * the centre or to `across` of the element's width from the left.
   */
  clickOn: (target: Locator, word: string, fallbackSec: number, opts?: { nth?: number; across?: number }) => Promise<void>;
  /**
   * Bring the cursor onto an element, so that it arrives as `word` is spoken:
   * on its centre, or `across` of its width from the left.
   */
  pointAt: (target: Locator, word: string, fallbackSec: number, opts?: { nth?: number; across?: number }) => Promise<void>;
  /**
   * The Bowrain phone app, for a walk that goes from the web to a phone and
   * back. Present when PHONE_SIMULATOR names a booted iOS simulator that has a
   * development build of the app, signed in to the same server. `go` brings the
   * app to a screen off camera.
   */
  phone?: Phone;
  /**
   * A beat filmed on the phone (driver/phone.ts). The gesture starts as the
   * narration speaks `act.word`, else `act.at` seconds into the beat.
   */
  phoneBeat: (id: string, act: PhoneAct) => Promise<void>;
  /**
   * The off-camera second user. Present only when BOWRAIN_PEER_TOKEN is set. A
   * walk acts as the peer with `peer.act(fn)`: fn drives the peer's own page,
   * which is signed in separately in the same workspace.
   */
  peer?: PeerSession;
}

/**
 * A second, off-camera browser session, signed in as a different user of the
 * same workspace. The recorded video is the first user's.
 */
interface PeerSession {
  page: Page;
  /** The peer's display name (as it appears on their avatar). */
  name: string;
  /** Run an action as the peer (drives the peer's page). */
  act: (fn: (page: Page) => Promise<void>) => Promise<void>;
}

function makeCtx(page: Page, t0: number, beats: Beat[], peer: PeerSession | undefined, phone: Phone | undefined, specs: Record<string, BeatSpec>, holds: Record<string, number>, demoId: string, cues: Record<string, Cue[]>, view: WindowSize): WalkCtx {
  const now = () => (Date.now() - t0) / 1000;
  // The beat on camera now, for cue().
  let current = { id: "", tStart: 0 };
  /** The moment `word` is spoken over this beat, as Date.now() gives it. */
  const spokenAt = (word: string, fallbackSec: number, nth = 1) => t0 + (current.tStart + (cueAt(cues[current.id], word, nth) ?? fallbackSec)) * 1000;
  const waitUntil = async (atMs: number) => {
    const remaining = atMs - Date.now();
    if (remaining > 0) await page.waitForTimeout(Math.round(remaining));
  };
  const cue = async (word: string, fallbackSec: number, nth = 1) => waitUntil(spokenAt(word, fallbackSec, nth));
  const clickOn = async (target: Locator, word: string, fallbackSec: number, opts: { nth?: number; across?: number } = {}) => {
    const atMs = spokenAt(word, fallbackSec, opts.nth);
    await waitUntil(atMs - CLICK_LEAD_MS);
    await humanClick(page, target, { atMs, across: opts.across });
  };
  const pointAt = async (target: Locator, word: string, fallbackSec: number, opts: { nth?: number; across?: number } = {}) => {
    const travel = 700;
    await waitUntil(spokenAt(word, fallbackSec, opts.nth) - travel);
    const box = await target.boundingBox();
    if (!box) throw new Error(`${demoId}/${current.id}: nothing to point at when "${word}" is spoken`);
    await moveTo(page, box.x + box.width * (opts.across ?? 0.5), box.y + box.height / 2, travel);
  };
  // Keep the beat on camera for its hold: the manifest's `hold`, else the
  // measured length of the narration over it when a narration.json exists.
  // The walk's own waits count toward it, so only the remainder is added.
  const holdUntil = async (id: string, tStart: number) => {
    const target = specs[id]?.hold ?? holds[id];
    if (!target) return;
    const acted = now() - tStart;
    // The renderer fits a longer beat into its scene by playing it faster, and its acts then leave their words.
    const scene = Math.max(target, holds[id] ?? 0);
    if (acted > scene + 0.2) console.warn(`  ! ${demoId}/${id}: the walk takes ${acted.toFixed(1)} s and its scene ${scene.toFixed(1)} s, so the beat plays faster. Give the scene a longer hold.`);
    if (target > acted) await page.waitForTimeout(Math.round((target - acted) * 1000));
  };
  const beat = async (id: string, zoom: ZoomRect | null, fn: () => Promise<void>) => {
    const tStart = now();
    current = { id, tStart };
    await fn();
    await holdUntil(id, tStart);
    const spec = specs[id];
    const crop = spec?.cropSelectors ? await unionZoom(spec.cropSelectors) : zoom;
    reportCrop(id, crop);
    const highlight = spec?.highlightSelector ? await unionZoom([spec.highlightSelector], 0.01) : undefined;
    beats.push({ id, tStart, tEnd: now(), zoom: crop, ...(highlight !== undefined ? { highlight } : {}) });
  };
  const unionZoom = async (selectors: string[], pad = 0.04): Promise<ZoomRect | null> => {
    const boxes: (ElementBox | null)[] = [];
    for (const s of selectors) {
      // A short timeout, because an absent selector here is ordinary: a beat
      // names every element it might frame and takes the union of the ones that
      // rendered. On Playwright's 30 s default one optional selector stalls the
      // recording between two beats, and the screencast carries the dead air.
      boxes.push(await page.locator(s).first().boundingBox({ timeout: 2000 }).catch(() => null));
    }
    return unionRect(boxes, pad, view.width, view.height);
  };
  /**
   * Say, while the take is cheap to redo, what the composition will do with the
   * region this beat just resolved.
   *
   * Two ways a crop misses what its caption names, both of them silent in the
   * recording and visible only in the rendered video:
   *
   *   - `DesktopScene` shows the whole window for any region whose fit is under
   *     FULL_WINDOW_FIT, so a crop over a layout container is inert and the beat
   *     pushes into the middle of the window;
   *   - `zoom` multiplies the fitted scale, so a value above 1 frames less than
   *     the region the beat asked for and cuts its ends off.
   */
  const reportCrop = (id: string, region: ZoomRect | null, measured = false) => {
    const spec = specs[id];
    const where = `${demoId}/${id}`;
    if (spec?.cropSelectors && !region) {
      console.warn(`  ! ${where}: crop selector ${spec.cropSelectors.join(", ")} matched nothing on camera; the beat records the whole window`);
      return;
    }
    if (!region) return;
    const geo = frameGeometry({ web: isWebDemo(demoId), chapter: spec?.caption !== false, aspect: WIDTH / HEIGHT });
    const fit = regionFit(region, geo);
    if (fit < FULL_WINDOW_FIT) {
      if (!spec?.cropSelectors && !measured) return; // the walk's own region, framed as the walk wrote it
      const ceiling = geo.areaH / geo.bh / FULL_WINDOW_FIT;
      console.warn(
        `  ! ${where}: crop region w=${region.w.toFixed(2)} h=${region.h.toFixed(2)} fits at ${fit.toFixed(2)}, under ${FULL_WINDOW_FIT}, so the beat records the whole window. ` +
          `Name an element no taller than ${ceiling.toFixed(2)} of the window.`,
      );
      return;
    }
    const scale = Math.min(Math.max(Math.min(Math.max(fit, 1), MAX_CROP_SCALE) * (spec?.zoom ?? 1), 1), 3);
    const visibleW = geo.areaW / (scale * geo.bw);
    const visibleH = geo.areaH / (scale * geo.bh);
    if (visibleW < region.w - 1e-9 || visibleH < region.h - 1e-9) {
      console.warn(
        `  ! ${where}: zoom ${(spec?.zoom ?? 1).toFixed(2)} takes the shot to ${scale.toFixed(2)}x, which shows ${visibleW.toFixed(2)}x${visibleH.toFixed(2)} of the window ` +
          `against a region of ${region.w.toFixed(2)}x${region.h.toFixed(2)}. Drop the zoom, or name a smaller region.`,
      );
    }
  };
  const cursorTo = async (selector: string, duration = 600) => {
    const box = await page.locator(selector).first().boundingBox().catch(() => null);
    if (box) await moveTo(page, box.x + box.width / 2, box.y + box.height / 2, duration);
  };
  /**
   * Watch for the first of `selectors` to show, while a beat runs, and answer
   * when it did. The region is measured at the beat's end, and an element the
   * beat opens (a dialog, a picker) is not there at its start, so the camera
   * needs the moment it appeared to zoom onto it rather than onto empty space.
   */
  const watchFirstSeen = (selectors: string[], tStart: number) => {
    let seenAt: number | undefined;
    let done = false;
    const loop = (async () => {
      while (!done && seenAt === undefined) {
        for (const s of selectors) {
          if (await page.locator(s).first().isVisible().catch(() => false)) {
            seenAt = now();
            break;
          }
        }
        if (seenAt === undefined) await new Promise((r) => setTimeout(r, 150));
      }
    })();
    return async (): Promise<number | undefined> => {
      done = true;
      await loop;
      return seenAt !== undefined && seenAt - tStart > 0.3 ? seenAt : undefined;
    };
  };
  // `region` frames a fixed part of the window instead of the selectors' union,
  // for an element wider than the part worth reading. A band (x and w only)
  // keeps the union's top and bottom and narrows its sides. The selectors still
  // say when the shot can start.
  const beatEls = async (id: string, selectors: string[], fn: () => Promise<void>, region?: ZoomRect | Band, opts: Pick<Beat, "opens"> = {}) => {
    const tStart = now();
    current = { id, tStart };
    const spec = specs[id];
    const regionSelectors = spec?.cropSelectors ?? selectors;
    const seen = watchFirstSeen(regionSelectors, tStart);
    await fn();
    const zoomAt = await seen();
    await holdUntil(id, tStart);
    const measured = region && "y" in region && !spec?.cropSelectors ? null : await unionZoom(regionSelectors);
    const zoom =
      region && !spec?.cropSelectors
        ? "y" in region
          ? region
          : measured && { ...measured, x: region.x, w: region.w }
        : measured;
    reportCrop(id, zoom);
    const highlight = spec?.highlightSelector ? await unionZoom([spec.highlightSelector], 0.01) : undefined;
    beats.push({ id, tStart, tEnd: now(), zoom, ...opts, ...(zoomAt !== undefined ? { zoomAt } : {}), ...(highlight !== undefined ? { highlight } : {}) });
  };
  // The boxes are window coordinates taken at different moments, so their
  // union is the band of the window that held each of them when it was marked.
  const beatSpan = async (id: string, fn: (mark: (target: Locator) => Promise<void>) => Promise<void>) => {
    const tStart = now();
    current = { id, tStart };
    const boxes: (ElementBox | null)[] = [];
    let firstMark: number | undefined;
    await fn(async (target) => {
      const box = await target.first().boundingBox({ timeout: 2000 }).catch(() => null);
      if (box && firstMark === undefined) firstMark = now();
      boxes.push(box);
    });
    const zoomAt = firstMark !== undefined && firstMark - tStart > 0.3 ? firstMark : undefined;
    await holdUntil(id, tStart);
    const spec = specs[id];
    const zoom = spec?.cropSelectors ? await unionZoom(spec.cropSelectors) : unionRect(boxes, 0.04, view.width, view.height);
    if (!spec?.cropSelectors && !zoom) console.warn(`  ! ${demoId}/${id}: the walk marked nothing on camera; the beat records the whole window`);
    reportCrop(id, zoom, true);
    const highlight = spec?.highlightSelector ? await unionZoom([spec.highlightSelector], 0.01) : undefined;
    const at = !spec?.cropSelectors && zoomAt !== undefined ? { zoomAt } : {};
    beats.push({ id, tStart, tEnd: now(), zoom, ...at, ...(highlight !== undefined ? { highlight } : {}) });
  };
  const phoneBeat = async (id: string, act: PhoneAct) => {
    if (!phone) throw new Error(`the beat "${id}" is filmed on the phone: set PHONE_SIMULATOR to the id of a booted simulator`);
    const seconds = specs[id]?.hold ?? holds[id] ?? act.seconds;
    const gestureAt = (act.word ? cueAt(cues[id], act.word) : undefined) ?? act.at;
    const clip = await phone.film(id, { flow: act.flow, env: act.env, gesture: act.gesture, gestureAt, seconds });
    beats.push({ id, tStart: 0, tEnd: seconds, zoom: null, clip });
  };
  return { page, view, beat, beatEls, beatSpan, cursorTo, cue, clickOn, pointAt, phone, phoneBeat, peer };
}

/** An entry of Kapi Desktop's rail, by the id its place has in the app (lib/places.ts). */
function railPlace(page: Page, place: string): Locator {
  return page.locator(`[data-slot="sidebar-item"][data-view="${place}"]`);
}

/** A page of the place that is open in Kapi Desktop, by its id: one of the tabs at the top. */
function placeTab(page: Page, id: string): Locator {
  return page.locator(`[data-slot="place-tabs"] [data-testid="tab-${id}"]`);
}

/** Write files under a folder, by path relative to it. */
function writeFiles(dir: string, files: Record<string, string>): void {
  for (const [rel, body] of Object.entries(files)) {
    const file = path.join(dir, rel);
    fs.mkdirSync(path.dirname(file), { recursive: true });
    fs.writeFileSync(file, body);
  }
}

/** Scroll the page an element is on, so that the element is `at` of the window's height from its top. */
async function scrollTo(target: Locator, at: number): Promise<void> {
  await target.evaluate((el, to) => {
    let box = el.parentElement;
    while (box && !(box.scrollHeight > box.clientHeight && /auto|scroll/.test(getComputedStyle(box).overflowY))) box = box.parentElement;
    box?.scrollBy({ top: el.getBoundingClientRect().top - window.innerHeight * to, behavior: "smooth" });
  }, at);
  await target.page().waitForTimeout(800);
}

/** Scroll the page an element is on to its end. */
async function scrollToEnd(target: Locator, behavior: "instant" | "smooth"): Promise<void> {
  await target.evaluate((el, how) => {
    let box = el.parentElement;
    while (box && !(box.scrollHeight > box.clientHeight && /auto|scroll/.test(getComputedStyle(box).overflowY))) box = box.parentElement;
    box?.scrollTo({ top: box.scrollHeight, behavior: how });
  }, behavior);
}

/**
 * Drag a folder from Finder onto the Open screen, and drop it as `word` is spoken.
 *
 * The window reports a native drop to the frontend as a `files-dropped` event
 * carrying the paths (main.go, WindowFilesDropped), and the Open screen opens
 * the first one (OpenScreen.tsx). A drag from outside the browser is not
 * something Playwright can make, so the pointer draws the folder it carries,
 * as macOS does, and the walk delivers the same event through the runtime's own
 * dispatch, the one real-main.tsx feeds every backend event into. Everything
 * after it is the app's own path: the backend resolves the folder and opens it
 * as a tab.
 */
async function dropFolder(c: WalkCtx, dir: string, word: string, fallbackSec: number): Promise<void> {
  const { page, view, cue } = c;
  await carryFolder(page, path.basename(dir));
  await cue("drop", fallbackSec - 1.5);
  await moveTo(page, view.width * 0.5, view.height * 0.5, 1300);
  await cue(word, fallbackSec);
  await carryFolder(page, null);
  await page.evaluate((p) => {
    const wails = (window as unknown as { _wails?: { dispatchWailsEvent?: (e: { name: string; data: unknown }) => void } })._wails;
    if (!wails?.dispatchWailsEvent) throw new Error("the Wails runtime is not on the page");
    wails.dispatchWailsEvent({ name: "files-dropped", data: [p] });
  }, dir);
}

/** The folder the projects walk opens: three help pages, and no project yet. */
const HELP_PAGES_DIR = path.join(ISO_HOME, "KapiProjects", "Help pages");
const HELP_PAGES: Record<string, string> = {
  "docs/getting-started.md": "# Getting started\n\nCreate an account, then open your dashboard.\n\nYour dashboard lists every order you have placed.\n",
  "docs/sign-in.md": "# Sign in\n\nEnter your email address and your password.\n\nIf you forget your password, click Reset password.\n",
  "docs/billing.md": "# Billing\n\nYou pay at the start of each month.\n\nDownload an invoice from the Billing page.\n",
};

async function projectsSetup(): Promise<void> {
  writeFiles(HELP_PAGES_DIR, HELP_PAGES);
  // The model runs on the Claude Code of this Mac, with the person's own sign-in.
  await callBridge("SelectAIProvider", ["claude-code", ""]);
}

/**
 * Translate a folder of help pages: open it, add French, set where the French
 * pages go, read the plan, translate, and open the first page.
 *
 * One translation runs for real, and the walk waits for it off camera.
 */
async function projectsWalk(c: WalkCtx): Promise<void> {
  const { page, view, beat, beatEls, clickOn, pointAt } = c;
  const recipe = path.join(HELP_PAGES_DIR, "kapi.yaml");
  const save = page.getByRole("button", { name: "Save Changes" });
  const heroPlan = page.locator('[data-slot="hero-plan"]:not([disabled])');
  const heroTranslate = page.locator('[data-slot="hero-bring-up-to-date"]');
  const languages = placeTab(page, "languages");
  // The page beside the side bar fills the picture, at the height the beat acts on.
  const column = (y: number): ZoomRect => ({ x: 0.23, y, w: 0.77, h: 0.574 });
  // The plan's dialog begins a little further left.
  const DIALOG: ZoomRect = { x: 0.148, y: 0.262, w: 0.77, h: 0.574 };

  await page.locator('[data-slot="open-screen"]').waitFor({ timeout: 60_000 });
  await moveTo(page, view.width * 0.1, view.height * 0.78, 300);
  await page.waitForTimeout(800);
  await beat("drop", null, async () => {
    await dropFolder(c, HELP_PAGES_DIR, "window", 2.9);
    await page.locator('[data-slot="overview"]').waitFor({ timeout: 60_000 });
    await page.waitForTimeout(500);
    await moveTo(page, view.width * 0.2, view.height * 0.8, 600);
  });

  // MultiLocaleSelect adds a language on the pick, with no confirm step.
  const add = page.locator('input[placeholder^="Add a language"]');
  await beatEls("language", ['input[placeholder^="Add a language"]'], async () => {
    await clickOn(railPlace(page, "settings"), "Settings", 0.4);
    await clickOn(add, "choose", 1.6, { across: 0.3 });
    await page.keyboard.type("French", { delay: 50 });
    // "French" also matches Canadian French, which the list has first.
    const french = page.locator('[data-slot="combobox-item"]').filter({ has: page.getByText("French", { exact: true }) });
    await humanClick(page, french, { across: 0.12 });
    await moveTo(page, view.width * 0.8, view.height * 0.86, 500);
  }, column(0.426), { opens: "wide" });
  await beat("save", column(0.426), async () => {
    await clickOn(save, "save", 0.6);
    await save.waitFor({ state: "detached", timeout: 10_000 });
  });

  await beat("files", column(0.15), async () => {
    await clickOn(placeTab(page, "files"), "Files", 1.4);
  });
  const edit = page.locator('[aria-label="Edit collection"]').first();
  const target = page.getByText("Target path", { exact: true }).locator("xpath=..").locator(".cm-content");
  await beat("target", column(0.426), async () => {
    await scrollTo(edit, 0.3);
    await humanClick(page, edit);
    await humanClick(page, target, { across: 0.2 });
    await page.keyboard.type("docs/{lang}", { delay: 50 });
    await page.waitForTimeout(400);
    await humanClick(page, save);
    await save.waitFor({ state: "detached", timeout: 10_000 });
    await moveTo(page, view.width * 0.1, view.height * 0.3, 700);
  });
  if (!fs.readFileSync(recipe, "utf8").includes("docs/{lang}")) throw new Error("kapi-desktop-projects: Save Changes did not write the target path to kapi.yaml");

  const dialog = page.locator('[data-slot="converge-plan-dialog"]');
  // The side bar and the places of Content.
  await beat("content", { x: 0, y: 0.08, w: 0.72, h: 0.55 }, async () => {
    await clickOn(railPlace(page, "content"), "Content", 0.5);
    await clickOn(languages, "Languages", 1.4);
    await heroPlan.waitFor({ timeout: 20_000 });
  });
  await beat("plan", DIALOG, async () => {
    await clickOn(heroPlan, "Plan", 0.5);
    await dialog.waitFor({ timeout: 20_000 });
    // The number of texts, in the plan's one row.
    await pointAt(dialog.locator("tbody td").nth(1), "translate", 2.4);
  });
  await beat("translate", DIALOG, async () => {
    await clickOn(dialog.getByRole("button", { name: /^Translate/ }), "Translate", 1.6);
    await dialog.waitFor({ state: "detached", timeout: 10_000 });
  });
  for (const rel of Object.keys(HELP_PAGES)) {
    const file = path.join(HELP_PAGES_DIR, rel.replace("docs/", "docs/fr/"));
    for (let i = 0; i < 600 && !fs.existsSync(file); i++) await page.waitForTimeout(500);
    if (!fs.existsSync(file)) throw new Error(`kapi-desktop-projects: the translation did not write ${rel} in French`);
  }
  await page.getByText("Up to date").first().waitFor({ timeout: 120_000 });
  await page.waitForTimeout(1500);

  const documents = placeTab(page, "documents");
  const billing = page.getByText("billing.md", { exact: true }).first();
  const language = page.locator('[data-slot="document-language"]');
  await beat("page", column(0.15), async () => {
    await clickOn(documents, "open", 1.2);
    await clickOn(billing, "page", 2.1);
    await language.waitFor({ timeout: 20_000 });
    await page.waitForTimeout(500);
    await humanClick(page, language);
    await humanClick(page, page.getByRole("option", { name: /French/ }).first(), { across: 0.3 });
  });
  await beat("french", column(0.15), async () => {
    await moveTo(page, view.width * 0.5, view.height * 0.6, 700);
  });

  // The English changes in the person's own editor.
  const english = path.join(HELP_PAGES_DIR, "docs/billing.md");
  fs.writeFileSync(english, fs.readFileSync(english, "utf8").replace("at the start of each month", "on the first day of each month"));
  // The app reads the change off camera, and the beat starts on the page the last one ended on.
  await languages.click();
  await page.locator('[data-slot="hero-run-size"]').filter({ hasText: /\b1 by the AI model/ }).waitFor({ timeout: 60_000 });
  await documents.click();
  await billing.click();
  await language.click();
  await page.getByRole("option", { name: /French/ }).first().click();
  await page.waitForTimeout(1200);
  await beat("again", column(0.15), async () => {
    await humanClick(page, languages);
    await clickOn(heroTranslate, "Translate", 2.6);
  });
  await page.getByText("Up to date").first().waitFor({ timeout: 120_000 });
  // The list of jobs opened over the result. It is closed off camera.
  await page.locator('[aria-label="Job feed"]').click();
  await page.waitForTimeout(400);
  await beat("changed", column(0.15), async () => {
    await pointAt(page.getByText(/\b1 with AI/).first(), "text", 0.6, { across: 0.32 });
  });
}

/**
 * Two projects the workspace holds before "Connect your AI" starts. With two
 * of them the app opens on Home over all projects, where the card is.
 */
const QUIET_PROJECTS: Record<string, Record<string, string>> = {
  "Help Center": {
    "kapi.yaml": "version: v1\nname: Help Center\ndefaults:\n  source_language: en\ncollections:\n  - path: docs/**/*.md\n",
    "docs/sign-in.md": "# Sign in\n\nEnter your email address and your password.\n",
  },
  "Online Store": {
    "kapi.yaml": "version: v1\nname: Online Store\ndefaults:\n  source_language: en\ncollections:\n  - path: pages/**/*.md\n",
    "pages/shipping.md": "# Shipping\n\nWe send your order within two days.\n",
  },
};

async function configSetup(): Promise<void> {
  for (const [name, files] of Object.entries(QUIET_PROJECTS)) {
    const dir = path.join(ISO_HOME, "KapiProjects", name);
    writeFiles(dir, files);
    const tab = await callBridge<{ id: string }>("OpenProject", [dir]);
    await callBridge("CloseProject", [tab.id]);
  }
  await callBridge("DismissStartHere");
}

/** A key with the shape of a real one. The field masks it, and nothing calls the provider. */
const MADE_UP_KEY = "sk-ant-api03-made-up-for-this-film-0000000000000000";

/**
 * Connect an AI model, on the card that Home shows until there is one: Claude
 * Code, which the cursor only passes over because a click on it would end the
 * card, and then a key.
 *
 * The backend keeps its keychain in memory (cmd/wbridge), so Save writes
 * nothing to the keychain of the Mac the film is recorded on.
 */
async function configWalk(c: WalkCtx): Promise<void> {
  const { page, beat, beatEls, clickOn, pointAt } = c;
  const card = page.getByTestId("connect-ai-card");
  await card.waitFor({ timeout: 60_000 });
  // The card ends the page.
  await scrollToEnd(card, "instant");
  await moveTo(page, c.view.width * 0.62, c.view.height * 0.4, 300);
  await page.waitForTimeout(1200);

  // The card's lower edge stays where it is when the form opens, because the
  // page follows it down. So one shot frames the whole card, and then the form
  // with the button above it, up to the caption.
  const CARD: ZoomRect = { x: 0.163, y: 0.313, w: 0.764, h: 0.571 };
  await beat("claude-code", CARD, async () => {
    await pointAt(card.getByTestId("connect-ai-claude-code"), "click", 1.8, { across: 0.6 });
  });
  const toggle = card.getByTestId("connect-ai-key-toggle");
  const form = card.getByTestId("connect-ai-key-form");
  const key = form.locator("#connect-ai-key");
  const save = form.getByRole("button", { name: "Save" });
  await beat("key", CARD, async () => {
    await pointAt(toggle, "use", 0.7);
    await clickOn(toggle, "I", 5.4);
    await form.waitFor();
    await scrollToEnd(form, "smooth");
    await clickOn(key, "paste", 7.2, { across: 0.5 });
    await key.fill(MADE_UP_KEY);
  });
  await beat("keychain", CARD, async () => {
    await pointAt(form.locator('label[for="connect-ai-key"]'), "stored", 0.9, { across: 0.3 });
    await pointAt(save, "keychain", 2.6);
  });
  // The line that replaces the card is the last thing on the page. The region
  // starts in it and ends below the window, which puts the projects above the
  // line out of the shot.
  await beatEls("save", ['[data-testid="connect-ai-done"]'], async () => {
    await clickOn(save, "Save", 0.5);
    await page.getByTestId("connect-ai-done").waitFor({ timeout: 10_000 });
  }, { x: 0.139, y: 0.739, w: 0.51, h: 0.38 }, { opens: "close" });
}

/** Where the store of the review film is copied to: its folder has the store's name. */
const STORE_DIR = path.join(ISO_HOME, "KapiProjects", "Garden Store");

/** Copy the store, read its terms into the workspace as `kapi store import` does, and open it. */
async function reviewSetup(): Promise<void> {
  fs.cpSync(path.join(demoFixturesDir("kapi-desktop-review"), "store"), STORE_DIR, { recursive: true });
  const recipe = path.join(STORE_DIR, "kapi.yaml");
  await runToCompletion(KAPI_BIN, ["store", "import", "context", "--yes", "-p", recipe], { cwd: STORE_DIR, env: appEnv() });
  await callBridge("OpenProject", [recipe]);
}

/**
 * Check the French texts of a store: correct the one in which a check has a
 * finding, approve the next one with a key, and approve the rest together.
 *
 * The page's keys are off while a field has focus or a dialog is open, so the
 * walk leaves the focus on the page.
 */
async function reviewWalk(c: WalkCtx): Promise<void> {
  const { page, view, beat, clickOn, pointAt, cue } = c;
  await openTab(page, "Garden Store");
  const rows = page.locator('[data-slot="review-item"][data-kind="translation"]');
  const pane = page.locator('[data-slot="review-text"]');
  // The filters above the list, the list with the text beside it, and the text alone for reading.
  const FILTERS: ZoomRect = { x: 0, y: 0.1, w: 0.72, h: 0.5 };
  const LIST: ZoomRect = { x: 0.08, y: 0.3, w: 0.84, h: 0.6 };
  const TEXT: ZoomRect = { x: 0.395, y: 0.285, w: 0.605, h: 0.455 };

  await moveTo(page, view.width * 0.3, view.height * 0.5, 300);
  await beat("queue", FILTERS, async () => {
    await clickOn(railPlace(page, "review"), "Review", 1.4);
    await clickOn(page.locator('[data-slot="review-kind-translation"]'), "Translations", 2.6);
    await clickOn(page.locator('[data-slot="review-language"]'), "choose", 3.9);
    await clickOn(page.getByRole("option").filter({ hasText: "French" }).first(), "French", 4.4, { across: 0.3 });
  });
  await beat("page", LIST, async () => {
    await clickOn(rows.first(), "first", 0.6);
    await pointAt(pane.locator("[data-passage-place]").first(), "text", 2.9, { across: 0.3 });
    await clickOn(pane.getByRole("radio", { name: "Both" }), "Both", 4.6);
  });
  await beat("note", TEXT, async () => {
    await pointAt(pane.locator('[data-slot="review-verdict"]').first(), "problem", 0.6);
    // Below the French words, so that the pointer does not cover them.
    const words = await pane.getByText("panier d'achat").first().boundingBox();
    if (!words) throw new Error("kapi-desktop-review: the French words are not on the page");
    await cue("here", 4.6);
    await moveTo(page, words.x + words.width * 0.5, words.y + words.height + 6, 700);
  });
  await beat("edit", TEXT, async () => {
    await clickOn(pane.getByRole("button", { name: "Edit" }), "Edit", 0.5);
    // " d'achat" is selected and deleted, so "Votre panier est vide" is left.
    await page.waitForTimeout(500);
    await page.keyboard.press("Home");
    for (const key of ["Alt+ArrowRight", "Alt+ArrowRight", "Alt+Shift+ArrowRight"]) {
      await page.keyboard.press(key);
      await page.waitForTimeout(200);
    }
    await page.waitForTimeout(350);
    await page.keyboard.press("Backspace");
    await page.waitForTimeout(400);
    await humanClick(page, pane.getByRole("button", { name: "Save" }));
    await pane.getByText("No findings").waitFor({ timeout: 15_000 });
  });
  await beat("next", LIST, async () => {
    await clickOn(rows.nth(1), "next", 0.4);
    await cue("A", 2.2);
    await page.keyboard.press("a");
  });
  const dialog = page.locator('[data-slot="review-approve-dialog"]');
  await beat("rest", { x: 0.08, y: 0.05, w: 0.84, h: 0.6 }, async () => {
    await clickOn(page.locator('[data-slot="review-approve-passing"]'), "Approve", 2.3);
    await dialog.waitFor({ timeout: 10_000 });
  });
  // The dialog, and the empty list after it.
  await beat("approved", { x: 0.2, y: 0.28, w: 0.62, h: 0.44 }, async () => {
    await clickOn(dialog.locator('[data-slot="review-approve-confirm"]'), "approves", 0.8);
    await dialog.waitFor({ state: "detached", timeout: 30_000 });
  });
}

/** Bring the tab of an open project to the front, on its Home. */
async function openTab(page: Page, name: string): Promise<void> {
  await page.locator('[role="tab"]').filter({ hasText: name }).first().click();
  await railPlace(page, "home").click();
  await page.locator('[data-slot="overview"]').waitFor({ timeout: 60_000 });
  await page.waitForTimeout(1500);
}

/**
 * Keep the rules two assistants suggested in the KapiMart sample
 * (backend/sample/session.go): the store's name, a word, and the question on
 * which the assistants differ. The film ends on what an assistant reads for a
 * file, with the kept word in it.
 *
 * Review is a list beside one question about the selected suggestion. A
 * suggestion that is kept leaves the list.
 */
async function contextWalk(c: WalkCtx): Promise<void> {
  const { page, view, beat, beatEls, clickOn, pointAt, cue } = c;
  await page.getByTestId("sample-kapimart").click();
  await page.locator('[data-slot="needs-you"]').waitFor({ timeout: 60_000 });
  await openTab(page, "KapiMart");

  const row = (text: string) => page.locator('[data-slot="review-item"][data-kind="suggestion"]').filter({ hasText: text }).first();
  const question = page.locator('[data-slot="decide-question"]');
  const option = (text: string) => question.locator('[data-slot="decide-option"]').filter({ hasText: text }).first();
  const keep = async (item: Locator, word: string, fallbackSec: number) => {
    await cue(word, fallbackSec);
    await page.keyboard.press("a");
    await item.waitFor({ state: "detached", timeout: 15_000 });
  };
  // The list with the question beside it, and the question alone for reading.
  const LIST: ZoomRect = { x: 0.08, y: 0.3, w: 0.84, h: 0.6 };
  const QUESTION: ZoomRect = { x: 0.395, y: 0.285, w: 0.605, h: 0.455 };
  const name = row("KapiMart");
  const cart = row("basket");
  const signIn = row("sign in");

  await moveTo(page, view.width * 0.72, view.height * 0.42, 300);
  const waiting = page.getByText("Suggested rules and terms", { exact: true });
  await beat("home", null, async () => {
    await pointAt(page.getByRole("heading", { name: "KapiMart" }).first(), "KapiMart", 2);
  });
  // The lower part of the window: the line on Home, and then the list it opens.
  const LOWER: ZoomRect = { x: 0.08, y: 0.4, w: 0.84, h: 0.6 };
  await beat("open", LOWER, async () => {
    await clickOn(waiting, "suggestions", 1);
    await name.waitFor({ timeout: 30_000 });
    await moveTo(page, view.width * 0.3, view.height * 0.55, 500);
  });
  await beat("name", LOWER, async () => {
    await clickOn(name, "one", 0.6);
  });
  await beat("spelled", QUESTION, async () => {
    // How many texts have it, beside the first option.
    await pointAt(question.locator('[data-slot="decide-option"]').first(), "pages", 0.8, { across: 0.8 });
    await keep(name, "A", 3);
  });
  // The next suggestion opens by itself.
  await beat("cart", QUESTION, async () => {
    await pointAt(question.getByText("Write cart, not basket", { exact: false }).first(), "cart", 1.9, { across: 0.12 });
    await keep(cart, "that", 6.4);
  });
  await beat("sign-in", LIST, async () => {
    await clickOn(signIn, "suggests", 0.7);
    await pointAt(option("Write sign in"), "in", 1.4, { across: 0.3 });
    await pointAt(option("Write log in"), "log", 4.2, { across: 0.3 });
  });
  await beat("pick", QUESTION, async () => {
    await clickOn(option("Write sign in"), "pick", 2.2, { across: 0.3 });
    await keep(signIn, "A", 3.6);
  });

  await beatEls("settings", ['[data-slot="sidebar-item"][data-view="settings"]'], async () => {
    await clickOn(railPlace(page, "settings"), "Settings", 0.9);
  }, { x: 0, y: 0.56, w: 0.6, h: 0.44 }, { opens: "close" });
  await beatEls("assistants", ['[role="tab"]'], async () => {
    await clickOn(placeTab(page, "assistants"), "Assistants", 0.8);
    await page.waitForTimeout(400);
    await humanClick(page, page.locator('[data-slot="assistants-reads"]'));
  }, { x: 0.06, y: 0.08, w: 0.88, h: 0.5 }, { opens: "close" });
  // The page opens on the rules files. The brief for one file is opened off camera.
  await page.locator('[data-slot="rules-files"]').waitFor({ timeout: 30_000 });
  await page.getByTestId("assistant-tab-brief").click();
  await page.locator('[aria-label="Choose a file"]').click();
  await page.locator('[role="option"]').filter({ hasText: "src/en/store-ui.json" }).first().click();
  const basket = page.locator('[data-slot="assistant-brief"] li').filter({ has: page.getByText("basket", { exact: true }) });
  await basket.waitFor({ timeout: 30_000 });
  await moveTo(page, view.width * 0.62, view.height * 0.6, 300);
  await page.waitForTimeout(800);
  const BRIEF: ZoomRect = { x: 0.06, y: 0.36, w: 0.7, h: 0.52 };
  await beat("reads", BRIEF, async () => {
    await pointAt(page.locator('[aria-label="Choose a file"]'), "page", 2.6, { across: 0.1 });
  });
  await beat("basket", { x: 0.06, y: 0.6, w: 0.42, h: 0.38 }, async () => {
    await pointAt(basket, "Basket", 0.6, { across: 0.05 });
  });
}

// ── Bowrain web walkthroughs ─────────────────────────────────────────────────
// These record the real bowrain web app (target: "web"); nav is via data-testid
// (the bowrain sidebar uses testids, not aria-labels).

/** Dismiss the web-only "Open in Desktop" banner if it's on screen. It renders
 *  at the top of a project's documents (DocumentsRoute → OpenInDesktop) and would sit
 *  over the list for the rest of a walk. */
async function dismissOpenInDesktop(page: Page): Promise<void> {
  const dismiss = page.getByTestId("dismiss-open-in-desktop");
  if (await dismiss.count()) {
    await humanClick(page, dismiss).catch(() => {});
    await page.waitForTimeout(400);
  }
}

/** Open the first document of the list in the Translate workbench.
 *
 *  A document's menu opens the preview sheet (FilePreview: read the document,
 *  then choose a surface), and its Open in Translate button is the way into the
 *  workbench. Both arrivals are hard waits: a walk that stayed on the sheet, or
 *  never left the list, must fail the capture rather than film the wrong screen
 *  under the narration. */
async function openFileInTranslate(page: Page): Promise<void> {
  await humanClick(page, page.locator('[data-slot="document-actions"]').first());
  await humanClick(page, page.getByRole("menuitem", { name: "Preview" }));
  await page.waitForSelector('[data-testid="file-preview"]', { timeout: 20_000 });
  await page.waitForTimeout(1200);
  await humanClick(page, page.getByTestId("file-preview-translate"));
  await page.waitForSelector('[data-testid="view-switcher"]', { timeout: 30_000 });
  await page.waitForTimeout(1400);
}

/**
 * Step the visual editor to a block the workspace has something to say about.
 *
 * The memory expander (`tm-toggle`) renders only when the ACTIVE block has
 * matches, and the term sidebar only when it has term matches, so which block
 * the editor lands on decides whether either exists. The editor walk narrates
 * them together and may not assume the first block is the lucky one: this walks
 * forward until one appears and throws when none does, rather than filming an
 * editing card with nothing beside it under narration that says otherwise.
 *
 * For a beat about the terms alone, use `focusTermBlock`, which is stricter.
 */
async function focusBlockWithContext(page: Page, maxSteps = 12): Promise<void> {
  const present = async () =>
    (await page.getByTestId("tm-toggle").count()) > 0 ||
    (await page.getByTestId("term-sidebar").count()) > 0;
  if (await present()) return;
  for (let i = 0; i < maxSteps; i++) {
    const next = page.getByTestId("next-block-btn");
    if (!(await next.count()) || !(await next.isEnabled().catch(() => false))) break;
    await humanClick(page, next);
    await page.waitForTimeout(700);
    if (await present()) return;
  }
  throw new Error(
    "no block in this file carries a content-memory or term match — the walk narrates them, so seed the workspace (harness/scripts/seed-bowrain.ts) before recording",
  );
}

const squashed = (s: string) => s.replace(/\s+/g, " ").trim();

/**
 * Step the visual editor to the seeded block the terms store decides for, and
 * prove the term sidebar came with it.
 *
 * `VisualEditorLayout` docks the sidebar for a block with term matches and for
 * no other, while nearly every heading in the file carries a content-memory
 * match instead. So a beat about the terms has to reach one particular block:
 * the seed asks the server which one that is and writes its text and its term
 * to harness/.env (`ensureTermAnchor`), and this walks to it by that text.
 *
 * Each way it can go wrong fails with what went wrong: the walk never reached
 * the block, the block showed no sidebar, or the sidebar named a different
 * term. A take that filmed the memory matches under narration about the terms
 * shipped once already (#2605).
 */
async function focusTermBlock(page: Page, maxSteps = 20): Promise<void> {
  const wanted = squashed(BOWRAIN_TERM_BLOCK_TEXT);
  const term = squashed(BOWRAIN_TERM_TEXT);
  const card = page.getByTestId("visual-editor-card").first();
  const onBlock = async () => {
    if (!wanted) return (await page.getByTestId("term-sidebar").count()) > 0;
    const shown = await card.innerText().catch(() => "");
    return squashed(shown).includes(wanted);
  };
  let arrived = await onBlock();
  for (let i = 0; i < maxSteps && !arrived; i++) {
    const next = page.getByTestId("next-block-btn");
    if (!(await next.count()) || !(await next.isEnabled().catch(() => false))) break;
    await humanClick(page, next);
    await page.waitForTimeout(700);
    arrived = await onBlock();
  }
  if (!arrived) {
    throw new Error(
      wanted
        ? `the visual editor never reached the block reading "${wanted}" in ${maxSteps} steps. Re-run harness/scripts/seed-bowrain.ts, which names the block the terms store decides for`
        : "no block in this file shows the term sidebar. Re-run harness/scripts/seed-bowrain.ts, which fails when the recording file carries no agreed term",
    );
  }
  const sidebar = page.getByTestId("term-sidebar");
  await sidebar.waitFor({ timeout: 10_000 }).catch(() => {});
  if (!(await sidebar.count())) {
    throw new Error(
      `the block reading "${wanted}" shows no term sidebar, and the beat narrates the terms in force beside it`,
    );
  }
  if (term && !squashed(await sidebar.innerText()).toLowerCase().includes(term.toLowerCase())) {
    throw new Error(
      `the term sidebar beside "${wanted}" does not name "${term}", which is the term the seed agreed a wording for`,
    );
  }
}

/** Switch the Translate workbench to the visual view: an editing card over the
 *  rendered document. */
async function openVisualView(page: Page): Promise<void> {
  await humanClick(page, page.getByTestId("view-visual"));
  await page.waitForSelector('[data-testid="visual-editor-layout"]', { timeout: 20_000 });
  await page.waitForTimeout(1200);
}

/**
 * The concept the governance walk opens, by its English name: the security
 * concept seed-bowrain.ts CONCEPTS holds, with a word in three languages and
 * an approved and a deprecated French term, so each word carries a status.
 */
const GOVERNANCE_CONCEPT = "encryption";

/** Bowrain web: one concept's record, the memory that already answers for its
 *  wording, and the moment that wording reaches the editor.
 *
 *  Terms and the content memory are tabs of Context
 *  (nav-context → tab-terms / tab-memory), each a list beside a
 *  detail pane: the row selected in the list opens in the pane beside it. The
 *  third beat leaves the hub for a real file in Translate, because the point
 *  of governing a term is what happens where someone is typing. Navigation
 *  between the three sits outside the beats: the camera only shows what the
 *  narration is about. */
async function bowrainGovernanceWalk(c: WalkCtx): Promise<void> {
  const { page, beatEls, cursorTo } = c;
  const tap = (id: string) => humanClick(page, page.getByTestId(id));

  // Into the terms. The narration reads one concept,
  // so the list is a hard wait: a take that never got there would film the
  // dashboard under the words.
  await tap("nav-context");
  await page.waitForTimeout(700);
  await tap("tab-terms");
  await page.waitForSelector('[data-testid="concept-list"]', { timeout: 20_000 });
  await page.waitForTimeout(900);

  // One concept, selected in the list: the idea, and what the team calls it in
  // each language, each term with the status they agreed, in the pane beside it.
  // The row is picked by its name, because the server lists concepts newest
  // first and the seed adds others after this one.
  const concept = page
    .getByTestId("concept-row")
    .filter({ has: page.getByText(GOVERNANCE_CONCEPT, { exact: true }) });
  await beatEls("concept", ['[data-testid="concept-header"]', '[data-slot="concept-languages"]'], async () => {
    await humanClick(page, concept);
    await page.waitForSelector('[data-testid="concept-view"]', { timeout: 20_000 });
    await page.waitForTimeout(1600);
    await cursorTo('[data-testid="concept-header"]');
    await page.waitForTimeout(2000);
  });

  // The same wording, already on record in the workspace content memory. The
  // search at the top of its list asks the server as you type.
  await beatEls("tm-search", ['[data-slot="memory-search"]', '[data-slot="memory-pair"]'], async () => {
    await tap("tab-memory");
    await page.waitForSelector('[data-testid="tm-browser"]', { timeout: 20_000 });
    await page.waitForTimeout(900);
    const search = page.getByTestId("tm-search");
    if (await search.count()) await humanType(page, search, "mission");
    await page.waitForTimeout(1800);
  });

  // Out of the hub and into a file. The term sidebar and the memory matches
  // dock beside the block being translated, which is the whole point of
  // holding either on the server. The narration is about the terms, so the
  // sidebar is the hard wait and the memory matches join it where the block
  // has them.
  await tap("nav-home");
  await page.waitForTimeout(700);
  await openProjectSource(page, "Company Website");
  await openFileInTranslate(page);
  await openVisualView(page);
  await focusTermBlock(page);
  await beatEls("in-the-editor", ['[data-testid="term-sidebar"]', '[data-testid="visual-editor-card"]'], async () => {
    const tm = page.getByTestId("tm-toggle");
    if ((await tm.count()) && !(await page.getByTestId("context-panel").isVisible().catch(() => false)))
      await humanClick(page, tm);
    await page.waitForSelector('[data-testid="term-sidebar"]', { timeout: 20_000 });
    await page.waitForTimeout(1000);
    await cursorTo('[data-testid="term-sidebar"]');
    await page.waitForTimeout(2200);
  });
}

/**
 * Pick the first (or named) project from its card on Home, then open its
 * documents in Content, the only place a `document` row renders.
 */
async function openProjectSource(page: Page, name?: string): Promise<void> {
  const named = name
    ? page.locator('[data-testid^="project-card"]', { hasText: name }).first()
    : null;
  const card = named && (await named.count()) ? named : page.locator('[data-testid^="project-card"]').first();
  await humanClick(page, card);
  await page.waitForTimeout(1600);
  await dismissOpenInDesktop(page);
  await humanClick(page, page.getByTestId("nav-content"));
  await page.waitForSelector('[data-slot="document"]', { timeout: 20_000 }).catch(() => {});
  await page.waitForTimeout(1200);
}

/** Web translation editor: an editing card over the rendered page, one edit
 *  landing in the live preview, a memory match applied in one click, and the
 *  same file in the next language.
 *
 *  Reaching the file is navigation, so it happens before the first beat: the
 *  camera opens inside the workbench, on the thing the video is about. */
async function bowrainEditorWalk(c: WalkCtx): Promise<void> {
  const { page, beat, beatEls, cursorTo } = c;
  await openProjectSource(page, "Company Website");
  await openFileInTranslate(page);

  // The visual view: the editing card sits over the document a reader sees.
  await beat("split", { x: 0.03, y: 0.16, w: 0.74, h: 0.5 }, async () => {
    await openVisualView(page);
    await moveTo(page, WIDTH * 0.42, HEIGHT * 0.42, 700);
    await page.waitForTimeout(1800);
  });

  // One edit, typed and saved, and the preview beside it re-renders. The
  // narration says the page changed, so the editor and the Save it needs are
  // hard waits rather than optional steps.
  await beatEls("edit", ['[data-testid="visual-editor-card"]', '[data-testid="preview-iframe"]'], async () => {
    const start = page.getByTestId("edit-btn");
    if (await start.count()) await humanClick(page, start);
    await page.waitForSelector('[data-testid="unified-target-editor"]', { timeout: 20_000 });
    const field = page.locator('[data-testid="unified-target-editor"] [contenteditable="true"]').first();
    await humanClick(page, field);
    await page.keyboard.press("ControlOrMeta+a");
    await field.pressSequentially("Chaque marque a une voix.", { delay: 85 });
    await page.waitForTimeout(600);
    await humanClick(page, page.getByTestId("unified-save"));
    await page.waitForTimeout(2400);
  });

  // A memory match, applied in one click: the wording the workspace already
  // approved for this string, without retyping it.
  await focusBlockWithContext(page);
  await beatEls("memory", ['[data-testid="context-panel"]', '[data-testid="term-sidebar"]', '[data-testid="visual-editor-card"]'], async () => {
    const tm = page.getByTestId("tm-toggle");
    if ((await tm.count()) && !(await page.getByTestId("context-panel").isVisible().catch(() => false)))
      await humanClick(page, tm);
    await page.waitForTimeout(900);
    const apply = page.getByTestId("tm-apply-0");
    if (await apply.count()) {
      await cursorTo('[data-testid="tm-apply-0"]');
      await humanClick(page, apply);
    } else {
      // No memory match on this block, but focusBlockWithContext guarantees a
      // term match instead; the beat then shows the terms in force.
      await cursorTo('[data-testid="term-sidebar"]');
    }
    await page.waitForTimeout(2400);
  });

  // The same file, the next language, without leaving it.
  await beat("locale", { x: 0.03, y: 0.16, w: 0.8, h: 0.5 }, async () => {
    const sel = page.getByTestId("locale-selector");
    if (await sel.count()) {
      await humanClick(page, sel);
      await page.waitForTimeout(700);
      const opt = page.getByRole("option", { name: /German/ }).first();
      if (await opt.count()) await humanClick(page, opt);
      else await page.keyboard.press("Escape").catch(() => {});
    }
    await page.waitForTimeout(1800);
    await moveTo(page, WIDTH * 0.42, HEIGHT * 0.4, 600);
    await page.waitForTimeout(1400);
  });
}

/**
 * Review and approve on the platform, with two genuine users.
 *
 * The surface is the workspace's Review page: one list of what waits for a
 * decision, with the selected item beside it. One establishing beat carries the
 * whole list and then the list of one document; everything after it is a
 * decision.
 *
 * The closing beats are the workspace's separation-of-duties policy, as the
 * server actually applies it. `harness/scripts/seed-collaboration.mjs` sets the
 * policy to `block`, grants Bob the reviewer role on the target locale and has
 * Bob write one target. So Alice approves what Bob wrote, the server refuses her
 * on what she wrote herself (`reviewSoD.vet` → 403, rendered in the item by its
 * ErrorNotice), and Bob decides that one off camera. Nothing is
 * staged in the frontend: every refusal and every approval is a real API call
 * by a real user.
 */
async function bowrainReviewWalk(c: WalkCtx): Promise<void> {
  const { page, beatEls, cursorTo, peer } = c;
  const startUrl = new URL(page.url());
  const wsBase = `${startUrl.origin}${startUrl.pathname}`.replace(/\/+$/, "");
  const themeParam = startUrl.searchParams.get("theme");
  const themeQ = themeParam ? `?theme=${themeParam}` : "";
  const slug = startUrl.pathname.replace(/^\/+|\/+$/g, "").split("/")[0] || "";
  // The translations of one document, where the seed names one. Alice and Bob
  // read the same list, and an item is found in it by its block and language.
  const query = new URLSearchParams();
  if (BOWRAIN_PROJECT_ID) query.set("project", BOWRAIN_PROJECT_ID);
  if (BOWRAIN_PROJECT_ID && BOWRAIN_ITEM_NAME) query.set("document", BOWRAIN_ITEM_NAME);
  const waiting = '[data-slot="review-item"][data-kind="translation"]';
  const item = (p: Page, blockId: string) =>
    p.locator(`${waiting}[data-id="${blockId}::${BOWRAIN_COLLAB_LOCALE}"]`);
  const detail = '[data-slot="review-translation"]';
  const narrow = async (p: Page, base: string, theme?: string | null) => {
    const q = new URLSearchParams(query);
    if (theme) q.set("theme", theme);
    await p.goto(`${base}/review?${q}`, { waitUntil: "domcontentloaded" });
    await p.waitForSelector(waiting, { timeout: 30_000 });
  };

  // One establishing beat: everything that waits in the workspace, then one
  // document's translations.
  await beatEls("queue", ['[data-slot="review-filters"]', waiting], async () => {
    await page.goto(`${wsBase}/review${themeQ}`, { waitUntil: "domcontentloaded" });
    await injectCursor(page); // goto wiped the page-injected cursor
    await page.waitForSelector('[data-slot="review-item"]', { timeout: 30_000 });
    await page.waitForTimeout(1200);
    await cursorTo('[data-slot="review-filters"]');
    await page.waitForTimeout(1600);
    if (BOWRAIN_PROJECT_ID) {
      await narrow(page, wsBase, themeParam);
      await injectCursor(page);
    }
    await page.waitForTimeout(1600);
    await cursorTo('[data-slot="review-language"]');
    await page.waitForTimeout(1600);
  });

  // One translation in its document, and what the checks say of it.
  await beatEls("focus", [detail], async () => {
    const theirs = BOWRAIN_PEER_BLOCK_ID ? item(page, BOWRAIN_PEER_BLOCK_ID) : page.locator(waiting).first();
    await humanClick(page, theirs);
    await page.waitForSelector(`${detail} [data-passage-place]`, { timeout: 20_000 });
    await page.waitForTimeout(1200);
    await cursorTo('[data-slot="review-verdict"]');
    await page.waitForTimeout(2200);
  });

  // Alice approves the translation Bob wrote. A second pair of eyes.
  await beatEls("approve", ['[data-slot="review-approve"]', '[data-testid="count-review"]'], async () => {
    await cursorTo('[data-slot="review-approve"]');
    await humanClick(page, page.locator('[data-slot="review-approve"]'));
    await page.waitForTimeout(2800);
  });

  // Her own translation is a different matter. The workspace policy refuses it,
  // and the server's own sentence lands on screen.
  await beatEls("duties", ['[data-testid="error-notice"]'], async () => {
    const own = BOWRAIN_SELF_BLOCK_ID ? item(page, BOWRAIN_SELF_BLOCK_ID) : null;
    if (own && (await own.count())) {
      await humanClick(page, own);
      await page.waitForTimeout(1400);
    }
    await humanClick(page, page.locator('[data-slot="review-approve"]'));
    // The narration says the workspace refused this approval, so a take where it
    // did not is a broken take, not a quieter one. Fail the capture rather than
    // film a screen that contradicts what is said over it. A run with no seeded
    // block ids is a single-user rehearsal and makes no such claim.
    if (BOWRAIN_SELF_BLOCK_ID) {
      await page.waitForSelector('[data-testid="error-notice"]', { timeout: 20_000 });
    } else {
      await page.waitForSelector('[data-testid="error-notice"]', { timeout: 20_000 }).catch(() => {});
    }
    await page.waitForTimeout(1000);
    await cursorTo('[data-testid="error-notice"]');
    await page.waitForTimeout(2600);
  });

  // Bob decides it instead, in his own session, and Alice's list catches up.
  await beatEls("second-reviewer", ['[data-slot="review-filters"]', '[data-testid="count-review"]'], async () => {
    if (peer && BOWRAIN_PROJECT_ID && BOWRAIN_SELF_BLOCK_ID) {
      await peer.act(async (bp) => {
        await narrow(bp, `${BOWRAIN_BASE}/${slug}`).catch(() => {});
        const target = item(bp, BOWRAIN_SELF_BLOCK_ID);
        if (await target.count()) await target.click().catch(() => {});
        await bp.waitForTimeout(1200);
        const approve = bp.locator('[data-slot="review-approve"]');
        if ((await approve.count()) && (await approve.isEnabled().catch(() => false)))
          await approve.click().catch(() => {});
        await bp.waitForTimeout(1500);
      });
    }
    await page.reload({ waitUntil: "domcontentloaded" });
    await injectCursor(page);
    await page.waitForSelector('[data-slot="review-filters"]', { timeout: 30_000 }).catch(() => {});
    await page.waitForTimeout(1600);
    await cursorTo('[data-slot="review-filters"]');
    await page.waitForTimeout(2400);
  });
}

/** Bowrain Desktop: a project's standing rules, and a run started by hand from
 *  the project's Home. The run the walk starts is only offered on the project
 *  the seed left with pending work (harness/scripts/seed-bowrain.ts
 *  ensureRunnableProject), so the walk opens that one by id rather than
 *  whichever card the workspace lists first. */
async function bowrainDesktopAutomationsWalk(c: WalkCtx): Promise<void> {
  const { page, beatEls, cursorTo } = c;
  const seeded = process.env.BOWRAIN_PROJECT_ID
    ? page.getByTestId(`project-card-${process.env.BOWRAIN_PROJECT_ID}`)
    : null;
  const card =
    seeded && (await seeded.count())
      ? seeded
      : page.locator('[data-testid^="project-card"]').first();
  if (await card.count()) await humanClick(page, card);
  await page.waitForSelector('[data-slot="run-now"]', { timeout: 20_000 });
  await page.waitForTimeout(1200);

  // The standing rules: what fires, and on what. Automations lands on its Runs
  // tab, so the Rules tab is a click.
  await beatEls("rule", ['h2:has-text("Automation Rules")', 'button:has-text("New Rule")'], async () => {
    await humanClick(page, page.getByTestId("nav-settings"));
    await page.waitForSelector('[data-testid="tab-automations"]', { timeout: 20_000 });
    await humanClick(page, page.getByTestId("tab-automations"));
    await page.waitForTimeout(1400);
    await humanClick(page, page.getByTestId("tab-automation-rules"));
    await page.waitForTimeout(2400);
  });

  // Start a pass on camera. Run now, beside the project's languages, says what
  // it drafts and costs, and the server answers with the run it started.
  let run = "";
  await beatEls("run-now", ['[role="dialog"]'], async () => {
    await humanClick(page, page.getByTestId("nav-home"));
    await page.waitForSelector('[data-slot="run-now"]', { timeout: 20_000 });
    await page.waitForTimeout(1200);
    await cursorTo('[data-slot="run-now"]');
    await humanClick(page, page.locator('[data-slot="run-now"]'));
    const start = page.locator('[role="dialog"] [data-slot="run-now-confirm"]');
    await start.waitFor({ timeout: 20_000 });
    await page.waitForTimeout(3200);
    const started = page.waitForResponse(
      (r) => r.request().method() === "POST" && r.url().endsWith("/convergence/runs"),
      { timeout: 30_000 },
    );
    await humanClick(page, start);
    run = ((await (await started).json()) as { id?: string }).id ?? "";
    if (!run) throw new Error("automations: the server started no run");
  });

  // The run's own page: each language as it is drafted. Home links to it while
  // it runs, and a run that is over by then is opened by its address.
  await beatEls("settled", ['[data-slot="converge-run-view"]'], async () => {
    const link = page.locator('[data-slot="drafting"] a');
    if (await link.waitFor({ timeout: 5_000 }).then(() => true, () => false)) {
      await cursorTo('[data-slot="drafting"] a');
      await humanClick(page, link);
    } else {
      const at = new URL(page.url());
      at.pathname = `${at.pathname.replace(/\/$/, "")}/runs/${run}`;
      await page.goto(at.href, { waitUntil: "domcontentloaded" });
      await injectCursor(page); // re-add cursor after navigation
    }
    await page.waitForSelector('[data-slot="converge-run-view"]', { timeout: 20_000 });
    await page.waitForTimeout(3000);
    await cursorTo('[data-slot="converge-run-view"]');
    await page.waitForTimeout(2600);
  });

  // What the run drafted waits for a person, and the page leads to it in
  // Review.
  await beatEls("parked", ['[data-slot="run-notice"]', '[data-slot="review-item"]'], async () => {
    const review = page.locator('[data-slot="run-notice"] a');
    await review.waitFor({ timeout: 60_000 });
    await page.waitForTimeout(1600);
    await cursorTo('[data-slot="run-notice"] a');
    await humanClick(page, review);
    await page.waitForSelector('[data-slot="review-item"]', { timeout: 30_000 });
    await page.waitForTimeout(2400);
  });
}

/** Bowrain web: the correction-learning loop. Word rules drawn from a team's
 *  corrections, waiting on the Review page beside everything else, the places
 *  the project writes the word today, and the rule kept in the workspace's
 *  terms. The workspace slug comes from BOWRAIN_WORKSPACE_SLUG and the project
 *  from BOWRAIN_PROJECT_ID (both printed by
 *  harness/scripts/seed-correction-loop.mjs).
 *
 *  Each pass keeps a rule, which leaves the list, so a dark pass on the light
 *  pass's workspace starts one rule short. A second seed run's workspace and
 *  project, given as BOWRAIN_WORKSPACE_SLUG_DARK and BOWRAIN_PROJECT_ID_DARK,
 *  give the dark pass the same list; the same session token reaches both, since
 *  one user seeds both. */
async function bowrainCorrectionLoopWalk(c: WalkCtx): Promise<void> {
  const { page, beatSpan, cursorTo } = c;
  const startUrl = new URL(page.url());
  const themeParam = startUrl.searchParams.get("theme");
  // The page opened at origin/<slug>; that pathname is the workspace base,
  // unless the dark pass has a workspace of its own.
  const darkSlug = themeParam === "dark" ? process.env.BOWRAIN_WORKSPACE_SLUG_DARK || "" : "";
  const wsBase = darkSlug
    ? `${startUrl.origin}/${darkSlug}`
    : `${startUrl.origin}${startUrl.pathname}`.replace(/\/$/, "");
  const projectId = (darkSlug && process.env.BOWRAIN_PROJECT_ID_DARK) || BOWRAIN_PROJECT_ID;
  if (!projectId) throw new Error("bowrain-web-correction-loop: BOWRAIN_PROJECT_ID is not set");
  // The screencast runs a few tenths of a second ahead of the clock the beats
  // are timed by, so a still second after a beat keeps the next act out of its
  // last frames.
  const settle = () => page.waitForTimeout(1000);

  const query = new URLSearchParams({ project: projectId, kind: "suggestion" });
  if (themeParam) query.set("theme", themeParam);
  await page.goto(`${wsBase}/review?${query}`, { waitUntil: "domcontentloaded" });
  await injectCursor(page); // goto wiped the page-injected cursor; re-add it
  const rows = page.locator('[data-slot="review-item"][data-kind="suggestion"]');
  await rows.first().waitFor({ timeout: 30_000 });
  const detail = page.locator('[data-slot="review-correction"]');
  await detail.waitFor({ timeout: 20_000 });
  await page.waitForTimeout(1800);

  // The suggestions: each one a phrasing the team kept correcting. The first is
  // selected, and its header says how often it was corrected.
  await beatSpan("candidates", async (mark) => {
    await cursorTo('[data-slot="review-item"]', 900);
    await page.waitForTimeout(2600);
    await mark(rows.first());
    await mark(rows.last());
    await mark(detail.locator('[data-slot="decision-meta"]'));
  });
  await settle();

  // Where the project writes the word today, in its document, before anyone
  // makes a rule of it.
  const uses = detail.locator("[data-passage-places]");
  await uses.waitFor({ timeout: 20_000 });
  await beatSpan("evaluate", async (mark) => {
    await cursorTo("[data-passage-places]");
    await page.waitForTimeout(1400);
    await mark(uses);
    await page.waitForTimeout(2800);
  });
  await settle();

  // Keep it. The rule goes to the workspace's terms, and the next suggestion
  // takes its place in the list.
  await beatSpan("promote", async (mark) => {
    const before = await rows.count();
    await mark(page.locator('[data-slot="review-filters"]'));
    await mark(rows.first());
    await cursorTo('[data-slot="review-keep"]');
    await humanClick(page, page.locator('[data-slot="review-keep"]'));
    await page.waitForFunction(
      (n) => document.querySelectorAll('[data-slot="review-item"][data-kind="suggestion"]').length < n,
      before,
      { timeout: 15_000 },
    );
    await page.waitForTimeout(2600);
  });
}

const WALKTHROUGHS: Record<string, (c: WalkCtx) => Promise<void>> = {
  "kapi-desktop-projects": projectsWalk,
  "kapi-desktop-config": configWalk,
  "kapi-desktop-review": reviewWalk,
  "kapi-desktop-context": contextWalk,
  "bowrain-web-governance": bowrainGovernanceWalk,
  "bowrain-web-editor": bowrainEditorWalk,
  "bowrain-web-review": bowrainReviewWalk,
  "bowrain-web-correction-loop": bowrainCorrectionLoopWalk,
  "bowrain-desktop-automations": bowrainDesktopAutomationsWalk,
};

/** What the app holds before a film starts, by demo id: made through its backend, off camera. */
const SETUPS: Record<string, () => Promise<void>> = {
  "kapi-desktop-config": configSetup,
  "kapi-desktop-projects": projectsSetup,
  "kapi-desktop-review": reviewSetup,
};

async function runWalkthrough(
  page: Page,
  t0: number,
  demoId: string,
  peer: PeerSession | undefined,
  phone: Phone | undefined,
  specs: Record<string, BeatSpec>,
  holds: Record<string, number>,
  cues: Record<string, Cue[]>,
  view: WindowSize,
): Promise<Beat[]> {
  const walk = WALKTHROUGHS[demoId];
  if (!walk) throw new Error(`no walkthrough registered for "${demoId}"`);
  const beats: Beat[] = [];
  await walk(makeCtx(page, t0, beats, peer, phone, specs, holds, demoId, cues, view));
  return beats;
}

/** What one theme's take needs beyond the page: the manifest's beat specs, the narration's holds and its word cues. */
interface TakeOptions {
  web?: { slug: string };
  ready?: string;
  uiLocale?: string;
  specs: Record<string, BeatSpec>;
  holds: Record<string, number>;
  cues: Record<string, Cue[]>;
  /** The app's window; the browser is started for one that is not the full frame. */
  view?: WindowSize;
}

async function recordTheme(
  browser: Browser,
  url: string,
  theme: ThemeMode,
  outDir: string,
  demoId: string,
  take: TakeOptions,
): Promise<{ webm: string; beats: Beat[]; clicks: number[] }> {
  const { web, ready, uiLocale, specs, holds, cues, view = FULL_WINDOW } = take;
  const videoDir = ensureDir(path.join(outDir, `_rec-${theme}`));
  const context = await browser.newContext({
    // A smaller window takes the size and the scale the browser was started
    // with: Playwright's own scale factor leaves the screencast at 1x.
    ...(view === FULL_WINDOW ? { viewport: FULL_WINDOW, deviceScaleFactor: 2 } : { viewport: null }),
    colorScheme: theme,
    recordVideo: { dir: videoDir, size: { width: WIDTH, height: HEIGHT } },
    // bowrain web may be served over a locally-trusted (mkcert) cert; Chromium
    // doesn't trust it, so allow it for the recording target.
    ignoreHTTPSErrors: true,
  });
  if (web) await context.addCookies([await bowrainAuthCookie()]);
  // Pin the palette deterministically: set `.dark` at document-start AND re-assert
  // it via a MutationObserver, so an app's own theme logic can't flip the
  // recording mid-run (toggle is idempotent → no loop). The web capture gets no
  // traffic-light gutter: DesktopScene frames a web take under its own browser
  // bar, so the app content starts below the dots already.
  //
  // The script is a string, not a function. tsx runs the recorder through
  // esbuild with keepNames on, which rewrites a named inner function such as
  // `const pin = () => …` to `__name(() => …, "pin")`; Playwright serialises a
  // function argument by its source, so the page received a reference to a
  // helper it does not have and threw "__name is not defined" at document
  // start. The take then carried on with no pin at all and only the recorder's
  // pageerror line said so.
  //
  // At document start the root element may not exist yet, so the pin attaches
  // to it as soon as it appears and re-asserts on every later class change.
  await context.addInitScript(
    `(() => {
      const isDark = ${theme === "dark"};
      const pin = () => {
        const root = document.documentElement;
        if (root) root.classList.toggle("dark", isDark);
      };
      const attach = () => {
        const root = document.documentElement;
        if (!root) return false;
        pin();
        new MutationObserver(pin).observe(root, { attributes: true, attributeFilter: ["class"] });
        return true;
      };
      if (!attach()) {
        const boot = new MutationObserver(() => {
          if (attach()) boot.disconnect();
        });
        boot.observe(document, { childList: true });
      }
      document.addEventListener("DOMContentLoaded", pin);
    })();`,
  );
  // A native take reports macOS the way a Wails window does, before the app
  // reads it: Kapi Desktop then reserves its title-bar strip for the window
  // buttons (platform.ts), and DesktopScene draws the buttons into that strip.
  if (!web) {
    await context.addInitScript(
      `window._wails = window._wails || {}; window._wails.environment = { OS: "darwin", Arch: "arm64", Debug: false };`,
    );
  }
  const t0 = Date.now();
  const page = await context.newPage();
  // Debug: surface the browser console (HARNESS_DEBUG=1) + uncaught errors
  // during capture — uncaught errors are always logged (they're a failure
  // signal); the full console stream is opt-in to keep normal records quiet.
  if (process.env.HARNESS_DEBUG) {
    page.on("console", (m) => console.log(`    [browser:${m.type()}] ${m.text()}`.slice(0, 300)));
  }
  page.on("pageerror", (e) =>
    console.log(
      `    [pageerror] ${(e as Error).message} :: ${((e as Error).stack || "").split("\n").slice(1, 4).join(" | ")}`.slice(0, 600),
    ),
  );
  await page.emulateMedia({ colorScheme: theme });
  if (web) {
    // Land in the authenticated workspace; wait for the app shell, not an h1.
    await page.goto(`${BOWRAIN_BASE}/${web.slug}?theme=${theme}`, { waitUntil: "domcontentloaded" });
    await page.waitForSelector(
      '[data-testid="nav-home"], [data-testid="new-project-btn"], [data-testid="empty-projects"], [data-testid^="project-card"], nav',
      { timeout: 30_000 },
    );
  } else {
    // "domcontentloaded", not "networkidle": real-main.tsx opens a long-lived SSE
    // connection (/wevents) for streamed backend events, so the network never goes
    // idle. The h1 wait below confirms the app actually rendered.
    // `&lang=` carries the UI locale of a pass in another language (see the
    // uiLocale note in recordDesktop for what the app entry must do with it).
    const langQ = uiLocale ? `&lang=${encodeURIComponent(uiLocale)}` : "";
    await page.goto(`${url}?theme=${theme}${langQ}`, { waitUntil: "domcontentloaded" });
    // Default kapi-desktop renders an h1 immediately; bowrain-desktop renders its
    // dashboard only after the backend auto-connects to the server (a few
    // seconds), so callers pass a connected-state selector + we allow longer.
    try {
      await page.waitForSelector(ready ?? "h1", { timeout: ready ? 45_000 : 15_000 });
    } catch (e) {
      const shot = path.join(outDir, `_debug-${theme}.png`);
      await page.screenshot({ path: shot }).catch(() => {});
      const body = await page
        .evaluate(() => (document.body?.innerText ?? "(no body)").slice(0, 1500))
        .catch(() => "(eval failed)");
      console.log(`  [debug] ready-selector timed out; screenshot=${shot}\n  [debug] body:\n${body}`);
      throw e;
    }
  }
  const marked = await paintSyncMark(page);
  await injectCursor(page);
  await page.waitForTimeout(400);

  // Sign in the second user (Bob) for this theme, when BOWRAIN_PEER_TOKEN is
  // set. The peer has a browser of its own, which is never recorded.
  let peer: PeerSession | undefined;
  let peerTeardown: (() => Promise<void>) | undefined;
  if (web && BOWRAIN_PEER_TOKEN) {
    try {
      const launched = await launchPeer(web.slug);
      peer = launched.peer;
      peerTeardown = launched.teardown;
    } catch (e) {
      console.warn(`  ! peer session failed to launch — recording single-user: ${(e as Error)?.message}`);
    }
  }

  // Every click's moment, so the composition can sound it where the ripple blooms.
  const clicks: number[] = [];
  setClickSink((atMs) => clicks.push(Number(((atMs - t0) / 1000).toFixed(3))));
  let beats: Beat[];
  try {
    const phone = web && PHONE_SIMULATOR ? await Phone.open(PHONE_SIMULATOR, outDir, theme, PHONE_DISPLAY) : undefined;
    beats = await runWalkthrough(page, t0, demoId, peer, phone, specs, holds, cues, view);
  } catch (e) {
    const shot = path.join(outDir, `_debug-${theme}.png`);
    await page.screenshot({ path: shot }).catch(() => {});
    console.log(`  [debug] the walk stopped; screenshot=${shot}`);
    throw e;
  } finally {
    setClickSink(null);
    if (peerTeardown) await peerTeardown();
  }
  await page.waitForTimeout(500);

  const video = page.video();
  await context.close(); // finalizes the webm
  const raw = video ? await video.path() : "";

  const webm = path.join(outDir, `screencast-${theme}.webm`);
  let ahead = 0;
  if (raw && fs.existsSync(raw)) {
    const shown = syncMarkTime(raw);
    if (shown === undefined) console.warn(`  ! ${demoId} (${theme}): the sync mark is not in the recording, so its beats keep the recorder's clock`);
    else ahead = (marked - t0) / 1000 - shown;
    console.log(`  · the recording runs ${ahead.toFixed(2)} s ahead of the recorder's clock`);
    reencodeDenseKeyframes(raw, webm);
  }
  fs.rmSync(videoDir, { recursive: true, force: true });
  return { webm: path.basename(webm), ...shiftTake(beats, clicks, ahead) };
}

/**
 * Paint the whole window magenta for a moment, off camera before the first
 * beat, and return when it was painted, as Date.now() gives it. The screencast
 * starts some tenths of a second after the page is asked for, more on a busy
 * machine, and the frame the colour shows in ties the two clocks together.
 */
async function paintSyncMark(page: Page): Promise<number> {
  const at = await page.evaluate(
    () =>
      new Promise<number>((resolve) => {
        const mark = document.createElement("div");
        mark.id = "pw-sync";
        mark.style.cssText = "position:fixed;inset:0;background:#ff00ff;z-index:2147483647";
        document.body.appendChild(mark);
        requestAnimationFrame(() => requestAnimationFrame(() => resolve(Date.now())));
      }),
  );
  await page.waitForTimeout(300);
  await page.evaluate(() => document.getElementById("pw-sync")?.remove());
  await page.waitForTimeout(300);
  return at;
}

/** The time in the recording at which the sync mark first shows, or undefined when it does not. */
function syncMarkTime(raw: string): number | undefined {
  const out = execFileSync(
    "ffmpeg",
    ["-v", "error", "-i", raw, "-vf", "scale=16:9,signalstats,metadata=mode=print:file=-", "-f", "null", "-"],
    { encoding: "utf8", maxBuffer: 1 << 28 },
  );
  let time: number | undefined;
  let u = 0;
  for (const line of out.split("\n")) {
    const t = /pts_time:([\d.]+)/.exec(line);
    if (t) time = Number(t[1]);
    const m = /signalstats\.([UV])AVG=([\d.]+)/.exec(line);
    if (m?.[1] === "U") u = Number(m[2]);
    if (m?.[1] === "V" && u > 180 && Number(m[2]) > 180) return time;
  }
  return undefined;
}

/** Move a take's beats and clicks from the recorder's clock to the recording's own time. */
function shiftTake(beats: Beat[], clicks: number[], by: number): { beats: Beat[]; clicks: number[] } {
  const at = (sec: number) => Number(Math.max(0, sec - by).toFixed(3));
  return {
    // A beat filmed on the phone counts in its own clip.
    beats: beats.map((b) => (b.clip ? b : { ...b, tStart: at(b.tStart), tEnd: at(b.tEnd), ...(b.zoomAt !== undefined ? { zoomAt: at(b.zoomAt) } : {}) })),
    clicks: clicks.map(at),
  };
}

/**
 * Playwright records the screencast as a VP8 webm with sparse keyframes, so when
 * Remotion's OffthreadVideo seeks to an arbitrary beat time it must decode a long
 * run of inter-frames — under render concurrency this intermittently blows past
 * the delayRender timeout and fails a frame. Re-encode to VP9 with a keyframe
 * every ~0.4s (-g 12) so any seek decodes a bounded, short GOP. High quality
 * (crf 18) since this is the source the final video is composited from.
 */
function reencodeDenseKeyframes(raw: string, webm: string): void {
  try {
    execFileSync(
      "ffmpeg",
      ["-y", "-i", raw, "-an", "-c:v", "libvpx-vp9", "-crf", "18", "-b:v", "0",
       "-g", "12", "-keyint_min", "12", "-deadline", "good", "-cpu-used", "3",
       "-row-mt", "1", "-pix_fmt", "yuv420p", webm],
      { stdio: "ignore" },
    );
  } catch {
    // ffmpeg unavailable or failed — fall back to the raw copy so capture still works.
    fs.copyFileSync(raw, webm);
  }
}

/**
 * The measured length of the narration over each beat, from a narration.json
 * that was synthesized before this recording (narrate first, then record):
 * beat id → seconds. Empty when there is none, so the walk's own waits stand.
 */
function narrationHolds(outDir: string, uiLocale?: string): Record<string, number> {
  const file = path.join(outDir, `narration${uiLocale ? `-${uiLocale}` : ""}.json`);
  if (!fs.existsSync(file)) return {};
  try {
    const n = JSON.parse(fs.readFileSync(file, "utf8")) as { scenes?: Array<{ kind: string; beat?: string; durationSec?: number }> };
    const out: Record<string, number> = {};
    for (const s of n.scenes ?? []) {
      if (s.kind === "desktop" && s.beat && s.durationSec && s.durationSec > 0) out[s.beat] = s.durationSec;
    }
    return out;
  } catch {
    return {};
  }
}

export interface RecordOptions {
  force?: boolean;
  /** The width of the Kapi Desktop window, in the app's own pixels (default: the full frame). */
  windowWidth?: number;
  /** Record the real bowrain WEB app (external running stack) instead of the
   *  kapi-desktop wbridge: cookie auth + workspace-slug navigation. */
  web?: boolean;
  /** Record the real Bowrain Desktop app via its own wbridge, auto-connected to
   *  a running bowrain-server (BOWRAIN_BACKEND_URL + BOWRAIN_SESSION_TOKEN). */
  bowrainDesktop?: boolean;
  /**
   * What the manifest asks of each beat, by beat id: hold, crop and highlight
   * selectors (see BeatSpec). A beat with no entry records as the walk wrote it.
   */
  beats?: Record<string, BeatSpec>;
  /**
   * UI language for the recorded kapi-desktop app (default "en"; ignored for
   * the web/bowrain-desktop targets for now). How the app picks its locale
   * (@neokapi/i18n-react runtime):
   *
   *   - the production entry (src/main.tsx) reads the persisted backend
   *     setting via api.getUILanguage() (wbridge: GetUILanguage, stored as
   *     `ui_language` in KAPI_DESKTOP_CONFIG_DIR/settings) and boots with
   *     loadTranslations(lang, `/translations/<lang>.json`);
   *   - the compiled dictionaries live in frontend/public/translations/
   *     (qps.json today), produced by `vpx neokapi-i18n compile`.
   *
   * What this option does (the recorder-side plumbing):
   *   1. persists the language on the recording backend via the wbridge
   *      (SetUILanguage), so the genuine app setting matches the pass, and
   *   2. appends `&lang=<locale>` to the recording URL next to `?theme=`.
   *
   * What a recording in another UI language still needs (owned by apps/kapi-desktop):
   *   - the recorder entry (src/demo/real-main.tsx) mounts App directly and
   *     skips main.tsx's translation bootstrap — it must honor `?lang=`
   *     (mirroring `?theme=`) by calling
   *     loadTranslations(lang, `/translations/<lang>.json`), and
   *   - a compiled catalog for the locale must exist, e.g.
   *     frontend/public/translations/nb.json (neokapi-i18n extract + compile).
   * Until both land, a pass in another language records the English UI; the
   * narration, captions and published filenames are in that language.
   */
  uiLocale?: string;
}

/** Record the desktop walkthrough for demo <id> → public/<id>/screencast.json + webms. */
export async function recordDesktop(id: string, opts: RecordOptions = {}): Promise<Screencast> {
  const outDir = ensureDir(publicDemoDir(id));
  const jsonPath = path.join(outDir, "screencast.json");
  if (!opts.force && fs.existsSync(jsonPath) && fs.existsSync(path.join(outDir, "screencast-light.webm"))) {
    console.log(`  · screencast exists for ${id} (use --force to re-record)`);
    return JSON.parse(fs.readFileSync(jsonPath, "utf8"));
  }
  // UI language pass-through (kapi-desktop target only; see RecordOptions.uiLocale).
  const uiLocale = opts.uiLocale && opts.uiLocale !== "en" ? opts.uiLocale : undefined;
  if (uiLocale && (opts.web || opts.bowrainDesktop)) {
    console.warn(`  ! uiLocale=${uiLocale} is not wired for the ${opts.web ? "web" : "bowrain-desktop"} target; recording the default UI language`);
  }
  const specs = opts.beats ?? {};
  const holds = narrationHolds(outDir, uiLocale);
  const cues = narrationCues(outDir, uiLocale);
  const heldIds = Object.keys(specs).filter((id) => specs[id]?.hold !== undefined);
  if (heldIds.length || Object.keys(holds).length) {
    console.log(`  · beat holds: ${heldIds.length} from demo.yaml, ${Object.keys(holds).filter((id) => !heldIds.includes(id)).length} from the narration`);
  }

  // Web target: record the real bowrain web app at BOWRAIN_BACKEND_URL with the
  // session cookie — no wbridge, no local stack to manage here.
  if (opts.web) {
    if (!BOWRAIN_TOKEN) throw new Error("bowrain web record: set BOWRAIN_SESSION_TOKEN (device-flow JWT)");
    const slug = await bowrainWorkspaceSlug();
    const browser = await chromium.launch();
    try {
      console.log(`  · recording bowrain web (light) @ ${BOWRAIN_BASE}/${slug}`);
      const light = await recordTheme(browser, BOWRAIN_BASE, "light", outDir, id, { web: { slug }, specs, holds, cues });
      console.log("  · recording bowrain web (dark)");
      const dark = await recordTheme(browser, BOWRAIN_BASE, "dark", outDir, id, { web: { slug }, specs, holds, cues });
      const screencast: Screencast = {
        width: WIDTH,
        height: HEIGHT,
        video: { light: light.webm, dark: dark.webm },
        beats: { light: light.beats, dark: dark.beats },
        clicks: { light: light.clicks, dark: dark.clicks },
      };
      fs.writeFileSync(jsonPath, JSON.stringify(screencast, null, 2));
      console.log(`  ✓ recorded ${id}: ${light.beats.length} beats, light+dark`);
      return screencast;
    } finally {
      await browser.close();
    }
  }

  // Bowrain Desktop target: host the real desktop backend over its wbridge,
  // auto-connected to a running bowrain-server, and drive the real frontend.
  if (opts.bowrainDesktop) {
    const stack = await startBowrainStack();
    const browser = await chromium.launch();
    // App-shell-loaded markers on the desktop dashboard/projects view. The
    // desktop mounts the shared @neokapi/bowrain-app, so these are the shared
    // ProjectDashboard and AppSidebar testids; scripts/check-walk-selectors.sh
    // keeps them honest.
    const ready =
      '[data-testid^="project-card"], [data-testid="empty-projects"], [data-testid="new-project-btn"], [data-testid="nav-home"]';
    try {
      console.log(`  · recording bowrain desktop (light) @ ${stack.url}`);
      const light = await recordTheme(browser, stack.url, "light", outDir, id, { ready, specs, holds, cues });
      console.log("  · recording bowrain desktop (dark)");
      const dark = await recordTheme(browser, stack.url, "dark", outDir, id, { ready, specs, holds, cues });
      const screencast: Screencast = {
        width: WIDTH,
        height: HEIGHT,
        video: { light: light.webm, dark: dark.webm },
        beats: { light: light.beats, dark: dark.beats },
        clicks: { light: light.clicks, dark: dark.clicks },
      };
      fs.writeFileSync(jsonPath, JSON.stringify(screencast, null, 2));
      console.log(`  ✓ recorded ${id}: ${light.beats.length} beats, light+dark`);
      return screencast;
    } finally {
      await browser.close();
      await stack.teardown();
    }
  }

  // DEMO_URL points at an already-running stack (debugging), which is recorded
  // as it stands; otherwise start the real app stack ourselves, isolated from
  // user data, and start it over for each theme.
  const externalUrl = process.env.DEMO_URL;
  const stack = externalUrl ? undefined : await startRealStack();
  const url = externalUrl ?? stack!.url;
  const view = windowOfWidth(opts.windowWidth);

  // The app at its first start, with what the film needs in it.
  const prepare = async () => {
    if (!stack) return;
    await stack.fresh();
    // Persist the UI language on the recording backend so the genuine setting
    // (Settings → General → UI language) matches the pass. The visible effect
    // also needs the app entry to honor `?lang=` (see RecordOptions.uiLocale).
    if (uiLocale) await callBridge("SetUILanguage", [uiLocale]);
    await SETUPS[id]?.();
  };

  const browser = await chromium.launch(
    view === FULL_WINDOW ? {} : { args: [`--force-device-scale-factor=${WIDTH / view.width}`, `--window-size=${view.width},${view.height}`] },
  );
  try {
    console.log(`  · recording light theme${uiLocale ? ` (ui ${uiLocale})` : ""}`);
    await prepare();
    const light = await recordTheme(browser, url, "light", outDir, id, { uiLocale, specs, holds, cues, view });
    console.log(`  · recording dark theme${uiLocale ? ` (ui ${uiLocale})` : ""}`);
    await prepare();
    const dark = await recordTheme(browser, url, "dark", outDir, id, { uiLocale, specs, holds, cues, view });

    const screencast: Screencast = {
      width: view.width,
      height: view.height,
      video: { light: light.webm, dark: dark.webm },
      beats: { light: light.beats, dark: dark.beats },
      clicks: { light: light.clicks, dark: dark.clicks },
    };
    fs.writeFileSync(jsonPath, JSON.stringify(screencast, null, 2));
    console.log(`  ✓ recorded ${id}: ${light.beats.length} beats, light+dark`);
    return screencast;
  } finally {
    await browser.close();
    if (stack) await stack.teardown();
  }
}

// Allow direct invocation: tsx src/driver/record-desktop.ts <id>
if (import.meta.url === `file://${process.argv[1]}`) {
  const id = process.argv[2] || "kapi-desktop-projects";
  const force = process.argv.includes("--force");
  recordDesktop(id, { force }).catch((e) => {
    console.error("record-desktop error:", e?.stack || e?.message || e);
    process.exit(1);
  });
}
