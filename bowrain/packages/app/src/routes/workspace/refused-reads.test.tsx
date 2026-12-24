// @vitest-environment jsdom
import { describe, expect, it, vi } from "vite-plus/test";
import { render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ComponentType } from "react";
import {
  ApiProvider,
  AuthProvider,
  WorkspaceProvider,
  type ApiAdapter,
  type Workspace,
} from "@neokapi/ui";
import { PlatformProvider, webPlatform } from "../../platform";
import { ActivitiesRoute } from "./activities";
import { ContextVoiceProfilesRoute } from "./context-voice-profiles";
import { SettingsBillingRoute } from "./settings-billing";
import { TasksRoute } from "./tasks";

const activeWorkspace = { id: "w1", slug: "acme", name: "Acme", role: "viewer" } as Workspace;

vi.mock("@tanstack/react-router", async (original) => ({
  ...(await original<object>()),
  useNavigate: () => vi.fn(),
  useParams: () => ({ workspace: "acme" }),
  useSearch: () => ({}),
  useRouteContext: () => ({ activeWorkspace }),
}));
/** An API that answers every request with `body` and `status`. */
function answering(status: number, body: object): ApiAdapter {
  const refusal = Object.assign(new Error(`${status}: ${JSON.stringify(body)}`), { status });
  return new Proxy({} as ApiAdapter, { get: () => () => Promise.reject(refusal) });
}

function open(Page: ComponentType, api: ApiAdapter) {
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <PlatformProvider platform={webPlatform()}>
        <ApiProvider adapter={api}>
          <AuthProvider>
            <WorkspaceProvider initialWorkspace={activeWorkspace}>
              <Page />
            </WorkspaceProvider>
          </AuthProvider>
        </ApiProvider>
      </PlatformProvider>
    </QueryClientProvider>,
  );
}

const refused = answering(403, {
  error: "insufficient project permissions",
  message: "Your role does not include this. Ask a workspace admin for access.",
});

describe("a page whose read is refused", () => {
  it.each([
    ["Tasks", TasksRoute, "The tasks could not be read", "No tasks in the projects you can view"],
    [
      "Activity",
      ActivitiesRoute,
      "The activity could not be read",
      "No activity in the projects you can view",
    ],
    [
      "Voice",
      ContextVoiceProfilesRoute,
      "The voice profiles could not be read",
      /No voice profiles/,
    ],
    ["Billing", SettingsBillingRoute, "The billing could not be read", /has no billing/],
  ] as const)("%s says what the member lacks", async (_name, Page, title, empty) => {
    open(Page, refused);
    const notice = await screen.findByRole("alert");
    expect(notice.textContent).toContain(title);
    expect(notice.textContent).toContain("You don't have permission to do that");
    expect(notice.textContent).not.toMatch(/insufficient/i);
    expect(screen.queryByText(empty)).toBeNull();
  });

  it("Billing says that a server without billing has none", async () => {
    open(SettingsBillingRoute, answering(503, { error: "billing not configured" }));
    expect(await screen.findByText("This server has no billing")).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
  });
});
