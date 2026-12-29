// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  ApiProvider,
  AuthProvider,
  WorkspaceProvider,
  type ApiAdapter,
  type NotificationPreference,
  type NotificationPreferenceChange,
  type Workspace,
} from "@neokapi/ui";
import { PlatformProvider, webPlatform } from "../../platform";
import { UserSettingsRoute } from "./user-settings";

const acme = { id: "w1", slug: "acme", name: "Acme", role: "owner" } as Workspace;
const fernwell = { id: "w2", slug: "fernwell", name: "Fernwell", role: "member" } as Workspace;

let search: { show?: string } = {};
vi.mock("@tanstack/react-router", async (original) => ({
  ...(await original<object>()),
  useNavigate: () => vi.fn(),
  useSearch: () => search,
  useRouteContext: () => ({ serverMode: "server" }),
}));

/** A server whose switches start on, and that saves as `save` does. */
function server({ save, sends = true }: { save?: () => Promise<never>; sends?: boolean } = {}) {
  let preferences: NotificationPreference[] = ["task", "quality"].map((category) => ({
    category,
    channels: { web: true, email: true, push: true, desktop: true },
    sends_email: sends,
  }));
  const answers: Record<string, (...args: never[]) => Promise<unknown>> = {
    getNotificationPreferences: async () => ({ preferences }),
    updateNotificationPreferences: async (_ws: string, changes: NotificationPreferenceChange[]) => {
      await save?.();
      preferences = preferences.map((p) => {
        const change = changes.find((c) => c.category === p.category);
        return { ...p, channels: { ...p.channels, ...change?.channels } };
      });
      return { preferences };
    },
  };
  const calls = vi.fn();
  const api = new Proxy({} as ApiAdapter, {
    get:
      (_, name: string) =>
      (...args: never[]) => {
        calls(name, ...args);
        return answers[name]?.(...args) ?? new Promise(() => undefined);
      },
  });
  return { api, calls };
}

function open(api: ApiAdapter, workspaces = [acme], platform = webPlatform()) {
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <PlatformProvider platform={platform}>
        <ApiProvider adapter={api}>
          <AuthProvider>
            <WorkspaceProvider initialWorkspace={acme} initialWorkspaces={workspaces}>
              <UserSettingsRoute />
            </WorkspaceProvider>
          </AuthProvider>
        </ApiProvider>
      </PlatformProvider>
    </QueryClientProvider>,
  );
}

describe("the emails of a workspace", () => {
  beforeEach(() => {
    search = {};
  });

  it("turns one kind off in the workspace on screen, and leaves the rest", async () => {
    const { api, calls } = server();
    open(api);
    await userEvent.click(await screen.findByRole("switch", { name: "Quality gates" }));
    expect(calls).toHaveBeenCalledWith("updateNotificationPreferences", "acme", [
      { category: "quality", channels: { email: false } },
    ]);
    await waitFor(() =>
      expect(screen.getByRole("switch", { name: "Quality gates" })).not.toBeChecked(),
    );
    expect(screen.getByRole("switch", { name: /Changes to approve/ })).toBeChecked();
  });

  it("keeps two changes made one after the other", async () => {
    const { api } = server();
    open(api);
    const quality = await screen.findByRole("switch", { name: "Quality gates" });
    const tasks = screen.getByRole("switch", { name: /Changes to approve/ });
    fireEvent.click(quality);
    fireEvent.click(tasks);
    await waitFor(() => expect(tasks).not.toBeChecked());
    expect(quality).not.toBeChecked();
    const saved = await api.getNotificationPreferences("acme");
    expect(saved.preferences.map((p) => p.channels.email)).toEqual([false, false]);
  });

  it("puts the switch back and says why when the server does not save it", async () => {
    const { api } = server({ save: () => Promise.reject(new Error("the server is away")) });
    open(api);
    await userEvent.click(await screen.findByRole("switch", { name: "Quality gates" }));
    expect(await screen.findByText("Couldn't save the change")).toBeTruthy();
    await waitFor(() =>
      expect(screen.getByRole("switch", { name: "Quality gates" })).toBeChecked(),
    );
  });

  it("names the workspace, and says so when the person has more than one", async () => {
    open(server().api, [acme, fernwell]);
    expect(screen.getByRole("heading", { name: "Emails from Acme" })).toBeTruthy();
    expect(screen.getByText("Each workspace has its own settings.")).toBeTruthy();
  });

  it("has nothing to turn off on a server that sends no emails", async () => {
    open(server({ sends: false }).api);
    expect(await screen.findByText("This server sends no emails.")).toBeTruthy();
    expect(screen.queryByRole("switch")).toBeNull();
    expect(screen.queryByText(/Loading notification settings/)).toBeNull();
  });

  it("scrolls to the switches for the link in an email", async () => {
    const scrolled = vi.fn();
    Element.prototype.scrollIntoView = scrolled;
    search = { show: "emails" };
    open(server().api);
    await screen.findByRole("switch", { name: "Quality gates" });
    const heading = screen.getByRole("heading", { name: "Emails from Acme" });
    expect(scrolled.mock.instances).toEqual([heading.closest("section")]);
  });
});

describe("the licenses", () => {
  it("are shown by the desktop app, which holds the texts", async () => {
    vi.stubGlobal("fetch", async () => new Response("Bowrain\n\nits terms"));
    open(server().api, [acme], { ...webPlatform(), kind: "desktop" });
    await userEvent.click(screen.getByRole("button", { name: "Show licenses" }));
    expect((await screen.findByLabelText("License texts")).textContent).toContain("its terms");
    vi.unstubAllGlobals();
  });

  it("are not a part of the web app's settings", () => {
    open(server().api);
    expect(screen.queryByRole("button", { name: "Show licenses" })).toBeNull();
  });
});
