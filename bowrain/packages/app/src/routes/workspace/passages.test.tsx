// @vitest-environment jsdom
import { describe, it, expect, vi } from "vite-plus/test";
import { act, render, renderHook, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRouter,
  useNavigate,
} from "@tanstack/react-router";
import type { ReactNode } from "react";
import {
  ApiProvider,
  RestApiAdapter,
  WorkspaceProvider,
  type ApiAdapter,
  type Workspace,
} from "@neokapi/ui";
import { PassageRefused } from "@neokapi/ui-primitives/passage";
import { QuestionScreen } from "@neokapi/project-screens";
import {
  DECIDE_IDS,
  DECIDE_VIEW,
  UNCOUNTED_VIEW,
  readKapiMart,
  reportedIn,
} from "@neokapi/project-screens/fixtures";
import { passagePage } from "../../passage-link";
import { passageReader, useStreamPassages } from "./passages";
import { restScreensPort, useProjectScreensPort } from "./project-screens-port";

const SCOPE = { ws: "acme", projectId: "p1", stream: "main" };
const WORKSPACE = { id: "w1", slug: "acme", name: "Acme" } as Workspace;
const [SHOP] = reportedIn("shop").places;

/** A server over the KapiMart fixtures, and every URL it was asked for. */
function server(passage: (body: string) => Promise<Response>) {
  const urls: string[] = [];
  const api = new RestApiAdapter("", null, async (url, init) => {
    urls.push(decodeURIComponent(url.replace(/\+/g, " ")));
    if (url.endsWith("/passages/read")) return passage(String(init?.body));
    if (url.endsWith("/decide?counts=false")) return Response.json(UNCOUNTED_VIEW);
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

describe("the port of a project stream", () => {
  async function ports(permissions: string[]) {
    const client = new QueryClient();
    const getCallerPermissions = vi.fn(async () => ({ permissions, languages: [] }));
    const api = { getCallerPermissions, listMembers: async () => [] } as unknown as ApiAdapter;
    const { result } = renderHook(() => useProjectScreensPort({ ...SCOPE }), {
      wrapper: ({ children }: { children: ReactNode }) => (
        <QueryClientProvider client={client}>
          <ApiProvider adapter={api}>
            <WorkspaceProvider initialWorkspace={WORKSPACE}>{children}</WorkspaceProvider>
          </ApiProvider>
        </QueryClientProvider>
      ),
    });
    const before = result.current;
    await waitFor(() => expect(getCallerPermissions).toHaveBeenCalled());
    await waitFor(() => expect(client.isFetching()).toBe(0));
    return { before, after: result.current };
  }

  // A screen reads its data again on another port.
  it("stays the same when the member may do what was assumed", async () => {
    const { before, after } = await ports(["view_content", "review", "manage_terms"]);
    expect(after).toBe(before);
  });

  it("drops the actions the member turns out not to have", async () => {
    const { before, after } = await ports(["view_content"]);
    expect(before.decide).toBeDefined();
    expect(after.decide).toBeUndefined();
    expect(after.runChecks).toBeUndefined();
  });
});

describe("the words of the content on a question in Review", () => {
  const WORDS = /quick\s?-?cast|shop|studio|store/i;

  async function openName(passage: (body: string) => Promise<Response>) {
    const { api, urls } = server(passage);
    const logged = vi.spyOn(console, "error").mockImplementation(() => {});
    const port = restScreensPort(api, SCOPE);
    function Page() {
      const navigate = useNavigate();
      return (
        <QuestionScreen
          port={port}
          id={DECIDE_IDS.quickcast}
          onAnswered={vi.fn()}
          onOpenDocument={(at) => void navigate(passagePage(SCOPE, at) as never)}
          gone={null}
        />
      );
    }
    const router = createRouter({
      routeTree: createRootRoute({ component: Page }),
      history: createMemoryHistory({ initialEntries: ["/acme/review"] }),
      defaultNotFoundComponent: Page,
    });
    const { container } = render(<RouterProvider router={router as never} />);
    await screen.findByRole("button", { name: /^Keep/ });
    return { urls, logged, router, container };
  }

  it("reach the server in a request's body and never in an address", async () => {
    const { urls, router, container } = await openName(async (body) =>
      Response.json(await readKapiMart(JSON.parse(body))),
    );
    await waitFor(() => expect(container.querySelector("[data-passage-words]")).not.toBeNull());
    // A session recording masks what is under this attribute (apps/web posthog.ts).
    expect(
      container.querySelector("[data-passage-words]")!.closest("[data-sensitive]"),
    ).not.toBeNull();
    await userEvent.type(screen.getByRole("textbox", { name: "Form to write" }), "Quick-cast");
    await waitFor(() => expect(urls.some((u) => u.includes("/consequence"))).toBe(true));
    await userEvent.click(await screen.findByRole("button", { name: /Open the document/ }));

    expect(urls.length).toBeGreaterThan(3);
    for (const url of urls) expect(url).not.toMatch(WORDS);
    // The address the app opens names the document and the block alone. The
    // words go with the history entry, which stays in the browser.
    const { href, state } = router.state.location;
    expect(href).toMatch(/^\/acme\/p\/p1\/s\/main\/at\//);
    expect(decodeURIComponent(href)).not.toMatch(WORDS);
    expect(state.exactWords?.words).toBeTruthy();
  });

  it("stay out of what is said and logged when a passage cannot be read", async () => {
    const { logged } = await openName(async () => new Response("upstream failed", { status: 502 }));
    const notice = await screen.findByText("The text could not be read");
    expect(notice.closest("[role='alert']")!.textContent).not.toMatch(WORDS);
    expect(JSON.stringify(logged.mock.calls)).not.toMatch(WORDS);
  });
});
