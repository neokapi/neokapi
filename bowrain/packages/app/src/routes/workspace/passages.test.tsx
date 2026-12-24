// @vitest-environment jsdom
import { describe, it, expect, vi } from "vite-plus/test";
import { act, render, renderHook, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { ApiProvider, RestApiAdapter, type ApiAdapter } from "@neokapi/ui";
import { PassageRefused } from "@neokapi/ui-primitives/passage";
import {
  DECIDE_IDS,
  DECIDE_VIEW,
  readKapiMart,
  reportedIn,
} from "@neokapi/project-screens/fixtures";
import { passagePage } from "../../passage-link";
import { createBowrainRouter } from "..";
import { passageReader, useStreamPassages } from "./passages";
import { SuggestionsPage } from "./project-rules";
import { restScreensPort } from "./project-screens-port";

const SCOPE = { ws: "acme", projectId: "p1", stream: "main" };
const [SHOP] = reportedIn("shop").places;

/** A server over the KapiMart fixtures, and every URL it was asked for. */
function server(passage: (body: string) => Promise<Response>) {
  const urls: string[] = [];
  const api = new RestApiAdapter("", null, async (url, init) => {
    urls.push(decodeURIComponent(url.replace(/\+/g, " ")));
    if (url.endsWith("/passages/read")) return passage(String(init?.body));
    if (url.endsWith("/decide")) return Response.json(DECIDE_VIEW);
    if (url.includes("/decide/consequence")) {
      return Response.json({ consequence: "…", reported: reportedIn("Quickcast") });
    }
    return Response.json([]);
  });
  return { api, urls };
}

describe("passages of a project stream", () => {
  it("answers a place that is gone with the refusal, and any other failure as it came", async () => {
    const gone = { code: "not_found", field: "block", message: "no such block" };
    const { api } = server(async () => Response.json({ refusal: gone }, { status: 404 }));
    const refused = passageReader(api, SCOPE)({ ref: SHOP });
    await expect(refused).rejects.toBeInstanceOf(PassageRefused);
    await expect(refused).rejects.toMatchObject({ refusal: gone });

    const down = server(async () => new Response("bad gateway", { status: 502 }));
    await expect(passageReader(down.api, SCOPE)({ ref: SHOP })).rejects.toMatchObject({
      name: "ApiError",
      status: 502,
    });
  });

  it("is another function once the project's content has changed, and the same until then", async () => {
    const client = new QueryClient();
    const api = { readPassage: vi.fn() } as unknown as ApiAdapter;
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={client}>
        <ApiProvider adapter={api}>{children}</ApiProvider>
      </QueryClientProvider>
    );
    const { result, rerender } = renderHook(() => useStreamPassages({ ...SCOPE }), { wrapper });
    await waitFor(() => expect(client.isFetching()).toBe(0));
    const first = result.current;
    rerender();
    expect(result.current).toBe(first);

    vi.spyOn(Date, "now").mockReturnValue(Date.now() + 1000);
    await act(() => client.invalidateQueries({ queryKey: ["project", "acme", "p1"] }));
    await waitFor(() => expect(result.current).not.toBe(first));
    vi.restoreAllMocks();
  });
});

describe("the words of the content on Suggestions", () => {
  const WORDS = /quick\s?-?cast|shop|studio|store/i;

  async function openName(passage: (body: string) => Promise<Response>) {
    const { api, urls } = server(passage);
    const logged = vi.spyOn(console, "error").mockImplementation(() => {});
    const navigate = vi.fn();
    const { container } = render(
      <SuggestionsPage
        port={restScreensPort(api, SCOPE)}
        row={`suggested:${DECIDE_IDS.quickcast}`}
        navigate={navigate}
      />,
    );
    await screen.findByRole("listbox", { name: "Suggestions to decide" });
    return { urls, logged, navigate, container };
  }

  it("reach the server in a request's body and never in an address", async () => {
    const { urls, navigate, container } = await openName(async (body) =>
      Response.json(await readKapiMart(JSON.parse(body))),
    );
    await screen.findByText(/Try/);
    await userEvent.type(screen.getByRole("textbox", { name: "Form to write" }), "Quick-cast");
    await waitFor(() => expect(urls.some((u) => u.includes("/consequence"))).toBe(true));
    await userEvent.click(await screen.findByRole("button", { name: /Open the document/ }));

    expect(urls.length).toBeGreaterThan(3);
    for (const url of urls) expect(url).not.toMatch(WORDS);
    // The page of the document opens at the words, and its address names the
    // document and the block alone.
    const { at } = navigate.mock.lastCall![0];
    const router = createBowrainRouter({ queryClient: undefined!, api: undefined! });
    const { href, state } = router.buildLocation(passagePage(SCOPE, at));
    expect(href).toContain(`/at/${at.doc}?block=${at.block}`);
    expect(href).not.toMatch(WORDS);
    expect(state.exactWords?.words).toMatch(WORDS);
    // A session recording masks what is under this attribute (apps/web posthog.ts).
    expect(
      container.querySelector("[data-passage-words]")!.closest("[data-sensitive]"),
    ).not.toBeNull();
    for (const row of container.querySelectorAll("[data-slot='decide-item']")) {
      expect(row.closest("[data-sensitive]")).not.toBeNull();
    }
  });

  it("stay out of what is said and logged when a passage cannot be read", async () => {
    const { logged } = await openName(async () => new Response("upstream failed", { status: 502 }));
    const notice = await screen.findByText("The text could not be read");
    expect(notice.closest("[role='alert']")!.textContent).not.toMatch(WORDS);
    expect(JSON.stringify(logged.mock.calls)).not.toMatch(WORDS);
  });
});
