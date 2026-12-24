// @vitest-environment jsdom
import { readFileSync } from "node:fs";
import { AppShell, TooltipProvider, type Workspace } from "@neokapi/ui";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterAll, beforeAll, describe, expect, it, vi } from "vite-plus/test";

// A session's recording shows how a page is laid out and what a person did, and
// never the words of a document or the name of a file, a project or a workspace.
// This drives the library's own recorder with the settings the app starts it
// with, over the app's shell and a page in it that marks nothing itself.

vi.mock("posthog-js", () => ({
  default: { init: vi.fn(), identify: vi.fn(), register: vi.fn() },
}));

const NAME = "merger-plan";
const FILE = `https://files.test/(draft) ${NAME}.png`;

const workspace = { id: "ws1", slug: "ws", name: `${NAME} Ltd` } as Workspace;

/** A page as anybody could write it, without a thought for recordings. */
const page = (
  <article id={NAME} aria-labelledby={NAME} data-document={NAME} title={NAME}>
    <h1>{NAME}</h1>
    <img src={FILE} srcSet={`${FILE} 2x`} alt={NAME} />
    <video poster={FILE} />
    <a href={FILE} download={`${NAME}.png`}>
      {NAME}
    </a>
    <label htmlFor={NAME}>{NAME}</label>
    <input name={NAME} placeholder={NAME} />
    <span style={{ backgroundImage: `url("${FILE}")`, width: "40px" }} />
    <button type="button" data-state="open" aria-label={`Open ${NAME}`} aria-expanded>
      {NAME}
    </button>
    <iframe title={NAME} srcDoc={`<p>${NAME}</p>`} />
  </article>
);

interface Recorder {
  record(options: Record<string, unknown> & { emit: (event: unknown) => void }): () => void;
}

const events: unknown[] = [];
const recorded = () => JSON.stringify(events);
let root: Root;
let stop: (() => void) | undefined;

/** Every value that the recording holds of an attribute. */
function valuesOf(attribute: string): unknown[] {
  const found: unknown[] = [];
  JSON.stringify(events, (key, value) => {
    if (key === "attributes" && value && attribute in value) found.push(value[attribute]);
    return value;
  });
  return found;
}

beforeAll(async () => {
  vi.stubEnv("VITE_POSTHOG_KEY", "phc_test");
  const posthog = (await import("posthog-js")).default;
  const { identifyUser } = await import("../posthog");
  identifyUser("user-1");
  const settings = vi.mocked(posthog.init).mock.calls[0][1]!.session_recording!;

  document.documentElement.innerHTML = readFileSync("index.html", "utf8");
  document.title = `${NAME}.md · Bowrain`;
  root = createRoot(document.querySelector("#root")!);
  await act(async () =>
    root.render(
      <TooltipProvider>
        <AppShell
          workspaces={[workspace]}
          activeWorkspace={workspace}
          onSelectWorkspace={vi.fn()}
          place="content"
          tab="documents"
          onOpen={vi.fn()}
          breadcrumbs={[{ label: "Documents" }, { label: `${NAME}.md` }]}
        >
          {page}
        </AppShell>
      </TooltipProvider>,
    ),
  );

  const recorder = "posthog-js/dist/posthog-recorder.js";
  await import(/* @vite-ignore */ recorder);
  const { rrweb } = (window as unknown as { __PosthogExtensions__: { rrweb: Recorder } })
    .__PosthogExtensions__;
  stop = rrweb.record({ ...settings, emit: (event) => events.push(event) });
}, 30_000);

afterAll(async () => {
  stop?.();
  await act(async () => root.unmount());
  vi.unstubAllEnvs();
});

describe("a session's recording", () => {
  it("shows the places, the tabs and the state of a page", () => {
    for (const label of ["Review", "Languages"]) expect(recorded()).toContain(`"${label}"`);
    expect(valuesOf("data-state")).toContain("open");
    expect(valuesOf("aria-expanded")).toContain("true");
    expect(valuesOf("style")).toContain("background-image: none; width: 40px;");
  });

  it("holds no word of a page that marks nothing itself", () => {
    expect(recorded()).toContain("*".repeat(NAME.length));
    expect(recorded()).not.toContain(NAME);
  });

  it.each([
    "src",
    "srcset",
    "poster",
    "href",
    "download",
    "srcdoc",
    "title",
    "aria-label",
    "data-document",
    "id",
    "name",
    "for",
    "aria-labelledby",
  ])("leaves out the %s of a part of the page", (attribute) => {
    expect(valuesOf(attribute)).toContain("");
    expect(String(valuesOf(attribute))).not.toContain(NAME);
  });

  it("masks what changes on the page as well", async () => {
    const before = events.length;
    document.title = `${NAME}-2.md · Bowrain`;
    const button = document.querySelector("article button")!;
    button.setAttribute("aria-label", `Close ${NAME}`);
    button.insertAdjacentHTML("afterend", `<p title="${NAME}">${NAME}</p>`);
    await vi.waitFor(() => expect(events.length).toBeGreaterThan(before));
    expect(events.length).toBeGreaterThan(before);
    expect(recorded()).not.toContain(NAME);
  });
});
