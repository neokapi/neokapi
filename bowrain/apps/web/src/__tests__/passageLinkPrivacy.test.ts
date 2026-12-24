// @vitest-environment jsdom
import { gunzipSync } from "node:zlib";
import { passageHistory, reopenWithoutWords, signIn } from "@neokapi/bowrain-app/passage-link.ts";
import { afterAll, beforeAll, describe, expect, it, vi } from "vite-plus/test";

// A link to a place in a document can hold words of the document, after the `#`.
// They reach no analytics event and no error report. This opens such a link the
// way the page does, signs in, and reads what posthog-js and Sentry send. The
// network is a stub, and the two libraries are the real ones.

const PLACE = "/acme/p/p1/s/main/at/docs/prices.md?block=u-1&edition=nb";
const WORDS = "hemmelig pris";
const LINK = `${PLACE}#words=${encodeURIComponent(WORDS)}&occurrence=2`;

interface Sent {
  to: string;
  body: string;
}

const sent: Sent[] = [];

async function read(body: unknown): Promise<string> {
  if (body == null) return "";
  if (typeof body === "string") return unwrapped(body);
  const bytes = Buffer.from(await new Response(body as BodyInit).arrayBuffer());
  const text = (bytes[0] === 0x1f ? gunzipSync(bytes) : bytes).toString("utf8");
  return unwrapped(text);
}

/** posthog-js sends some requests with the JSON in base64, alone or in a form. */
function unwrapped(body: string): string {
  const json = new URLSearchParams(body).get("data") ?? body;
  return json.startsWith("ey") ? Buffer.from(json, "base64").toString("utf8") : body;
}

/** What went to a host, with each percent escape decoded, however often it was encoded. */
function sentTo(host: string): string {
  let text = sent
    .filter(({ to }) => to.includes(host))
    .map(({ to, body }) => `${to}\n${body}`)
    .join("\n");
  for (let i = 0; i < 3; i++) {
    text = text.replace(/(?:%[0-9a-f]{2})+/giu, (escaped) => {
      try {
        return decodeURIComponent(escaped);
      } catch {
        return escaped;
      }
    });
  }
  return text;
}

describe("the words of a link that opens the app", () => {
  let history: ReturnType<typeof passageHistory>;
  let words: unknown;

  beforeAll(async () => {
    vi.stubEnv("VITE_POSTHOG_KEY", "phc_test");
    vi.stubEnv("VITE_POSTHOG_HOST", "https://ph.test");
    vi.stubEnv("VITE_SENTRY_DSN", "https://key@sentry.test/1");
    vi.stubGlobal("fetch", async (url: string | URL | Request, init?: RequestInit) => {
      const address = url instanceof Request ? url.url : String(url);
      sent.push({ to: address, body: await read(init?.body) });
      return new Response(JSON.stringify({ autocapture_opt_out: false }), { status: 200 });
    });

    document.body.innerHTML = `<button id="next">Next</button>`;
    const { initSentry, Sentry } = await import("../sentry");
    const { captureEvent, identifyUser } = await import("../posthog");

    /** Loads the page as main.tsx does, which opens it again when the link holds words. */
    const load = (address: string) => {
      window.history.replaceState(null, "", address);
      reopenWithoutWords();
      history = passageHistory();
      initSentry();
    };
    /** Reports where the page is in every way the app does. */
    const report = (step: string) => {
      captureEvent("$pageview", { path_pattern: "/$workspace/p/$projectId/s/$stream/at/$" });
      captureEvent("feature_entered", { feature: "at", step });
      Sentry.captureException(new Error(`failed at ${step}`));
    };

    // Opened with no session: the page can fail, and it leaves for sign-in.
    load(LINK);
    Sentry.captureException(new Error("failed at sign-in"));
    signIn();
    history.destroy();

    // Back from sign-in, at the path the cookie held.
    load(PLACE);
    words = history.location.state.exactWords;
    identifyUser("user-1", { email: "a@example.test" });
    report("the place");

    // The link again, typed over the address and from inside the app. Sentry
    // records where the page was and went, and the first time it asks the page.
    History.prototype.replaceState.call(window.history, null, "", LINK);
    window.dispatchEvent(new PopStateEvent("popstate"));
    report("a pasted link");
    history.push("/acme/content");
    history.flush();
    report("another page");
    history.push(LINK);
    history.flush();
    report("the place again");

    // posthog-js ignores clicks until it has read the project's settings, and
    // sends what it has gathered every few seconds.
    await vi.waitFor(
      () => {
        document.querySelector<HTMLElement>("#next")!.click();
        expect(sentTo("ph.test")).toContain('"$autocapture"');
      },
      { timeout: 25_000, interval: 500 },
    );
    window.dispatchEvent(new Event("pagehide"));
    await Sentry.flush(5000);
    await vi.waitFor(() => expect(sentTo("ph.test")).toContain('"$pageleave"'), {
      timeout: 10_000,
      interval: 250,
    });
  }, 60_000);

  afterAll(() => {
    history?.destroy();
    vi.unstubAllGlobals();
    vi.unstubAllEnvs();
  });

  it("survive sign-in on the device", () => {
    expect(words).toEqual({ words: WORDS, occurrence: 2 });
    expect(decodeURIComponent(document.cookie)).not.toContain("hemmelig");
  });

  it.each([
    [
      "analytics",
      "ph.test",
      ["$pageview", "$autocapture", "$pageleave", "$initial_current_url", "the place again"],
    ],
    [
      "error reports",
      "sentry.test",
      ["failed at sign-in", "failed at a pasted link", "failed at the place again"],
    ],
  ])("are not in %s, though the place is", (_name, host, reported) => {
    const text = sentTo(host);
    expect(text).toContain("/at/docs/prices.md");
    for (const what of reported) expect(text).toContain(what);
    expect(text).not.toContain("hemmelig");
    expect(text).not.toContain("#words");
  });
});
