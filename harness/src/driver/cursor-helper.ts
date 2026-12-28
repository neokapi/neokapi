/**
 * A visible, human-like cursor for Playwright screen recordings.
 *
 * Adapted from the bowrain e2e cursor helper (bowrain/apps/web/e2e/helpers):
 * injects an SVG pointer that follows the mouse with eased motion, and a click
 * ripple. The ripple is tinted kapi-orange so clicks read clearly on the
 * recorded video. Everything lives in the page DOM, so it is captured by
 * Playwright's recordVideo.
 */
import type { Page, Locator } from "playwright";

/** kapi accent used for the click ripple (matches the harness KAPI orange). */
const KAPI_ORANGE = "255,122,69";

export async function injectCursor(page: Page): Promise<void> {
  await page.addStyleTag({
    content: `
      #pw-cursor {
        width: 26px; height: 26px; position: fixed; top: 0; left: 0;
        z-index: 2147483647; pointer-events: none; will-change: transform;
      }
      #pw-cursor svg { width: 100%; height: 100%;
        filter: drop-shadow(1px 2px 3px rgba(0,0,0,0.35)); }
      #pw-cursor.down { transform: scale(0.82); }
      .pw-ripple {
        position: fixed; pointer-events: none; z-index: 2147483646;
        width: 40px; height: 40px; border-radius: 50%;
        background: radial-gradient(circle, rgba(${KAPI_ORANGE},0.55) 0%, rgba(${KAPI_ORANGE},0.22) 50%, rgba(${KAPI_ORANGE},0) 70%);
        border: 2px solid rgba(${KAPI_ORANGE},0.5);
        transform: translate(-50%, -50%) scale(0);
        animation: pw-ripple 0.55s ease-out forwards;
      }
      @keyframes pw-ripple {
        0%   { transform: translate(-50%,-50%) scale(0);   opacity: 1; }
        60%  { opacity: 0.7; }
        100% { transform: translate(-50%,-50%) scale(2.2); opacity: 0; }
      }
    `,
  });

  await page.evaluate(() => {
    const c = document.createElement("div");
    c.id = "pw-cursor";
    c.innerHTML = `<svg viewBox="0 0 24 24" fill="none" xmlns="http://www.w3.org/2000/svg">
      <path d="M5.5 3.21V20.8c0 .45.54.67.85.35l4.86-4.86a.5.5 0 0 1 .35-.15h6.87a.5.5 0 0 0 .35-.85L6.35 2.86a.5.5 0 0 0-.85.35z" fill="#fff" stroke="#1a1a1a" stroke-width="1.3"/>
    </svg>`;
    document.body.appendChild(c);
    const w = window as unknown as { __pw: { x: number; y: number } };
    w.__pw = { x: 120, y: 120 };
    c.style.transform = "translate(120px,120px)";
    (window as unknown as { __pwMove: (x: number, y: number) => void }).__pwMove = (x, y) => {
      w.__pw.x = x;
      w.__pw.y = y;
      c.style.transform = `translate(${x}px,${y}px)`;
    };
    (window as unknown as { __pwDown: (d: boolean) => void }).__pwDown = (d) =>
      c.classList.toggle("down", d);
    (window as unknown as { __pwRipple: (x: number, y: number) => void }).__pwRipple = (x, y) => {
      const r = document.createElement("div");
      r.className = "pw-ripple";
      r.style.left = x + "px";
      r.style.top = y + "px";
      document.body.appendChild(r);
      setTimeout(() => r.remove(), 600);
    };
  });
}

/**
 * Where a click's moment goes. The desktop recorder sets a sink for the
 * duration of a take and logs each click's time into screencast.json, so the
 * composition can put the sound of a click where the ripple blooms.
 */
let clickSink: ((atMs: number) => void) | null = null;
export function setClickSink(sink: ((atMs: number) => void) | null): void {
  clickSink = sink;
}

async function pos(page: Page): Promise<{ x: number; y: number }> {
  return page.evaluate(
    () => (window as unknown as { __pw?: { x: number; y: number } }).__pw ?? { x: 120, y: 120 },
  );
}

/** Draw a folder with its name under the cursor, as macOS does for one dragged from Finder; null takes it away. */
export async function carryFolder(page: Page, name: string | null): Promise<void> {
  await page.evaluate((label) => {
    document.getElementById("pw-folder")?.remove();
    if (label === null) return;
    const f = document.createElement("div");
    f.id = "pw-folder";
    f.style.cssText = "position:absolute;left:-26px;top:6px;width:84px;text-align:center;opacity:.92;z-index:-1";
    f.innerHTML = `<svg viewBox="0 0 64 52" style="width:64px;height:52px;display:block;margin:0 auto">
      <path d="M4 10a5 5 0 0 1 5-5h14l6 6h26a5 5 0 0 1 5 5v28a5 5 0 0 1-5 5H9a5 5 0 0 1-5-5z" fill="#3a9fe0"/>
      <path d="M4 19h56v25a5 5 0 0 1-5 5H9a5 5 0 0 1-5-5z" fill="#6cc3f7"/>
    </svg>`;
    const caption = document.createElement("span");
    caption.textContent = label;
    caption.style.cssText = "font:500 12px -apple-system,system-ui,sans-serif;color:#fff;background:#0a63d8;border-radius:4px;padding:1px 6px;white-space:nowrap";
    f.appendChild(caption);
    document.getElementById("pw-cursor")?.appendChild(f);
  }, name);
}

/** Move the cursor to (x,y) with eased, slightly-curved human motion. */
export async function moveTo(page: Page, x: number, y: number, durationMs = 600): Promise<void> {
  const start = await pos(page);
  // A small perpendicular arc makes the path feel hand-driven rather than linear.
  const dx = x - start.x;
  const dy = y - start.y;
  const dist = Math.hypot(dx, dy);
  if (dist < 1) return;
  const arc = Math.min(60, dist * 0.12);
  const nx = -dy / dist;
  const ny = dx / dist;
  // The path follows the clock rather than a count of steps, so on a busy
  // machine fewer points are drawn and the cursor still arrives on time.
  const began = Date.now();
  for (let t = 0; t < 1; ) {
    t = Math.min(1, (Date.now() - began + 16) / Math.max(durationMs, 16));
    const ease = t < 0.5 ? 4 * t * t * t : 1 - Math.pow(-2 * t + 2, 3) / 2; // easeInOutCubic
    const bump = Math.sin(t * Math.PI) * arc;
    const cx = start.x + dx * ease + nx * bump;
    const cy = start.y + dy * ease + ny * bump;
    await page.mouse.move(cx, cy);
    await page.evaluate(
      ([px, py]) => (window as unknown as { __pwMove: (a: number, b: number) => void }).__pwMove(px, py),
      [cx, cy],
    );
    await page.waitForTimeout(16);
  }
}

/** The point halfway down an element, and `across` of its width from the left. */
async function pointOn(locator: Locator, across: number): Promise<{ x: number; y: number; position: { x: number; y: number } }> {
  const box = await locator.boundingBox();
  if (!box) throw new Error("element has no bounding box");
  const position = { x: box.width * across, y: box.height / 2 };
  return { x: box.x + position.x, y: box.y + position.y, position };
}

/** How long the cursor takes to an element, and rests on it, before a click. */
export const CLICK_TRAVEL_MS = 650;
const CLICK_SETTLE_MS = 240;
/** From the call of humanClick to the click itself. */
export const CLICK_LEAD_MS = CLICK_TRAVEL_MS + CLICK_SETTLE_MS;

/**
 * Move to an element, settle (mouse held still), then fire the ripple AT the
 * moment of the click (not before — that reads oddly) and click without moving.
 * With `atMs` the cursor rests until that moment, a time as Date.now() gives it.
 * `across` is where on the element, from its left edge (0) to its right (1).
 */
export async function humanClick(page: Page, locator: Locator, { atMs, across = 0.5 }: { atMs?: number; across?: number } = {}): Promise<void> {
  await locator.scrollIntoViewIfNeeded().catch(() => {});
  const { x, y, position } = await pointOn(locator, across);
  await moveTo(page, x, y, CLICK_TRAVEL_MS);
  // Settle: the cursor is now stationary over the target.
  await page.waitForTimeout(atMs === undefined ? CLICK_SETTLE_MS : Math.max(CLICK_SETTLE_MS / 2, atMs - Date.now()));
  // Ripple + press fire together with the click — same instant, same point — so
  // the press visibly lands where the ripple blooms, with no mouse movement.
  await page.evaluate(
    ([px, py]) => {
      const w = window as unknown as {
        __pwDown: (d: boolean) => void;
        __pwRipple: (a: number, b: number) => void;
      };
      w.__pwDown(true);
      w.__pwRipple(px, py);
    },
    [x, y],
  );
  clickSink?.(Date.now());
  await locator.click({ position });
  await page.evaluate(() =>
    (window as unknown as { __pwDown: (d: boolean) => void }).__pwDown(false),
  );
  await page.waitForTimeout(300);
}

/**
 * Move to a text field and type key-by-key, like a person. Set `submit` to press
 * Enter afterwards — both the terms store filter bar and the content-memory search bar execute on
 * Enter (not as-you-type), so a typed query needs a submit to actually run.
 */
export async function humanType(
  page: Page,
  locator: Locator,
  text: string,
  opts: { submit?: boolean } = {},
): Promise<void> {
  await humanClick(page, locator);
  await locator.pressSequentially(text, { delay: 95 });
  if (opts.submit) {
    await page.waitForTimeout(280);
    await locator.press("Enter");
  }
}

/** Idle nudge — a tiny cursor drift so static beats don't feel frozen. */
export async function idle(page: Page, ms: number): Promise<void> {
  const { x, y } = await pos(page);
  await moveTo(page, x + 14, y + 8, Math.min(500, ms / 2));
  await page.waitForTimeout(Math.max(0, ms - 500));
}
