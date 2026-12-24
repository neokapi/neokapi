// @vitest-environment jsdom
import { readFileSync } from "node:fs";
import { afterAll, beforeAll, expect, it, vi } from "vite-plus/test";

// A session's recording shows how a page is laid out and what a person did, and
// never the words of a document or the name of a file or a project. This drives
// the library's own recorder with the settings the app starts it with.

vi.mock("posthog-js", () => ({
  default: { init: vi.fn(), identify: vi.fn(), register: vi.fn() },
}));

const NAME = "merger-plan";

interface Recorder {
  record(options: Record<string, unknown> & { emit: (event: unknown) => void }): () => void;
}

const events: unknown[] = [];
const recorded = () => JSON.stringify(events);
let stop: (() => void) | undefined;

beforeAll(async () => {
  vi.stubEnv("VITE_POSTHOG_KEY", "phc_test");
  const posthog = (await import("posthog-js")).default;
  const { identifyUser } = await import("../posthog");
  identifyUser("user-1");
  const settings = vi.mocked(posthog.init).mock.calls[0][1]!.session_recording!;

  document.documentElement.innerHTML = readFileSync("index.html", "utf8");
  document.title = `${NAME}.md · Bowrain`;
  document.body.innerHTML = `
    <nav aria-label="Places">Review</nav>
    <main data-sensitive="">
      <h1 title="${NAME}.md">${NAME}</h1>
      <button aria-label="Open ${NAME}" data-document="${NAME}.md" data-state="open">${NAME}</button>
    </main>
    <iframe srcdoc="<p>${NAME}</p>"></iframe>`;

  const recorder = "posthog-js/dist/posthog-recorder.js";
  await import(/* @vite-ignore */ recorder);
  const { rrweb } = (window as unknown as { __PosthogExtensions__: { rrweb: Recorder } })
    .__PosthogExtensions__;
  stop = rrweb.record({ ...settings, emit: (event) => events.push(event) });
}, 30_000);

afterAll(() => {
  stop?.();
  vi.unstubAllEnvs();
});

it("shows the page, with the words of its marked parts masked", () => {
  expect(recorded()).toContain('"Review"');
  expect(recorded()).toContain('"aria-label":"Places"');
  expect(recorded()).toContain('"data-state":"open"');
  expect(recorded()).toContain(`"title":"${"*".repeat(`${NAME}.md`.length)}"`);
  expect(recorded()).not.toContain(NAME);
});

it("masks what changes on the page as well", async () => {
  const before = events.length;
  document.title = `${NAME}-2.md · Bowrain`;
  document.querySelector("button")!.setAttribute("aria-label", `Close ${NAME}`);
  document.querySelector("main")!.insertAdjacentHTML("beforeend", `<p title="${NAME}">${NAME}</p>`);
  await vi.waitFor(() => expect(events.length).toBeGreaterThan(before));
  expect(recorded()).toContain("***** ***********");
  expect(recorded()).not.toContain(NAME);
});
