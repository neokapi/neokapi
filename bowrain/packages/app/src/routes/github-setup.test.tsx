import { describe, it, expect, vi, afterEach } from "vite-plus/test";
import { act, render, screen, fireEvent, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  AnalyticsProvider,
  ApiProvider,
  AuthProvider,
  apiErrorFromResponse,
  type ApiAdapter,
  type ConvergePolicy,
  type User,
  type Workspace,
} from "@neokapi/ui";
import { GithubSetupRoute } from "./github-setup";

// The route reads its search params from the router and navigates on import
// completion; neither needs a real router instance. `search.value` is
// mutable so individual tests can drop the id or add setup_action.
const search = vi.hoisted(() => ({
  value: { installation_id: 147350515 } as Record<string, unknown>,
}));
const router = vi.hoisted(() => ({ navigate: vi.fn() }));
vi.mock("@tanstack/react-router", () => ({
  useSearch: () => search.value,
  useNavigate: () => router.navigate,
  useLocation: () => ({ pathname: "/github/setup" }),
  Link: ({
    to,
    params,
    children,
  }: {
    to: string;
    params?: { workspace: string };
    children?: React.ReactNode;
  }) => <a href={to.replace("$workspace", params?.workspace ?? "$workspace")}>{children}</a>,
}));

afterEach(() => {
  search.value = { installation_id: 147350515 };
  router.navigate.mockClear();
});

const user: User = {
  id: "user-1",
  email: "ada@example.com",
  name: "Ada Lovelace",
  avatar_url: "",
  onboarded_at: "2026-01-01T00:00:00Z",
};

function ws(slug: string, name: string): Workspace {
  return {
    id: `ws-${slug}`,
    name,
    slug,
    description: "",
    logo_url: "",
    type: "personal",
    role: "owner",
  };
}

const repo = {
  full_name: "acme/website",
  default_branch: "main",
  private: false,
};

/** What the detect endpoint reports for the default single-repo fixture. */
const detection = {
  monorepo_markers: [] as string[],
  workspaces: [] as string[],
  signals: [{ id: "locale-dir", label: "locale catalogs", dir: "src/locales", files: 2 }],
  proposed_patterns: "src/locales/**/*.json",
  match_count: 2,
  match_preview: ["src/locales/en.json", "src/locales/fr.json"],
  truncated: false,
};

/** What the translation of the import takes, in a workspace that has the credits for it. */
const estimate = {
  counted_at: "2026-12-28T10:00:00Z",
  locales: [{ locale: "de" }, { locale: "fr" }, { locale: "nb" }],
  source: { total: 9200, ready: 9200, held: 0 },
  totals: { pending: 27600, via_memory: 1300, via_ai: 26300, token_estimate: 610000 },
  credits: {
    estimated_credits: 610000,
    balance: 1000000,
    covers_all_ai: true,
    covers_ai_units: 26300,
  },
};

/** The exact error the founder drill hit: the initial clone failed server-side. */
const CLONE_FAILURE =
  "git clone: fatal: could not read Username for 'https://github.com': terminal prompts disabled\n: exit status 128";

function setup({
  workspaces = [ws("ada", "Ada Lovelace")],
  projects = [] as { id: string; name: string; converge_policy?: ConvergePolicy }[],
  overrides = {} as Partial<Record<keyof ApiAdapter, unknown>>,
  capture = undefined as ((event: string, props?: Record<string, unknown>) => void) | undefined,
} = {}) {
  // Mutable backing list so a createWorkspace + refetch round-trip keeps the
  // new workspace, as the server would.
  const workspaceList = [...workspaces];
  const api = {
    listWorkspaces: vi.fn().mockImplementation(() => Promise.resolve([...workspaceList])),
    listProjects: vi.fn().mockImplementation(() => Promise.resolve(projects)),
    getWorkspacePermissions: vi.fn().mockResolvedValue({ permissions: [], languages: [] }),
    githubSignInUrl: vi
      .fn()
      .mockResolvedValue({ url: "https://github.com/login/oauth/authorize?x" }),
    githubSignIn: vi.fn().mockResolvedValue({
      github_login: "ada",
      connected: [{ installation_id: 147350515, account: "ada" }],
      held_elsewhere: [],
      not_connected: [],
    }),
    listInstallationRepos: vi.fn().mockResolvedValue([repo]),
    detectInstallationRepo: vi.fn().mockResolvedValue(detection),
    createWorkspace: vi.fn().mockImplementation((name: string, slug: string) => {
      const created = ws(slug, name);
      workspaceList.push(created);
      return Promise.resolve(created);
    }),
    createProject: vi.fn().mockResolvedValue({ id: "p-9", name: "website" }),
    bindInstallationRepo: vi.fn().mockResolvedValue({ connector_id: "c-1", project_id: "p-9" }),
    getConnectorStatus: vi.fn().mockResolvedValue({ lastSync: "", errors: [] }),
    fetchConnector: vi.fn().mockResolvedValue({ items_fetched: 0 }),
    getCallerPermissions: vi.fn().mockResolvedValue({ permissions: ["translate"], languages: [] }),
    getFirstImport: vi.fn().mockResolvedValue({ files: 512, files_to_read: 512 }),
    estimateConvergence: vi.fn().mockResolvedValue(estimate),
    translateFirstImport: vi.fn().mockResolvedValue({ files: 512, files_read: 512 }),
    billingGetPlans: vi.fn().mockResolvedValue({ plans: [], credit_pack: { purchasable: false } }),
    ...overrides,
  } as unknown as ApiAdapter;
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={queryClient}>
      <ApiProvider adapter={api}>
        <AuthProvider initialUser={user}>
          <AnalyticsProvider capture={capture}>
            <GithubSetupRoute />
          </AnalyticsProvider>
        </AuthProvider>
      </ApiProvider>
    </QueryClientProvider>,
  );
  return { api, queryClient };
}

describe("GithubSetupRoute missing installation id", () => {
  it("offers the GitHub sign-in and the install link", async () => {
    search.value = { setup_action: "install" };
    setup();

    await screen.findByTestId("github-sign-in");
    expect(screen.getByRole("link", { name: "Install the Bowrain app" })).toHaveAttribute(
      "href",
      "https://github.com/apps/bowrain-cloud/installations/new",
    );
  });

  it("emits github_setup_installation_missing when setup_action arrives without an id", async () => {
    search.value = { setup_action: "update" };
    const capture = vi.fn();
    setup({ capture });

    await screen.findByTestId("github-sign-in");
    expect(capture).toHaveBeenCalledWith("github_setup_installation_missing", {
      setup_action: "update",
    });
  });

  it("does not emit the missing-id event on a normal redirect or a plain visit", async () => {
    const capture = vi.fn();
    search.value = { installation_id: 147350515, setup_action: "install" };
    setup({ capture });
    await screen.findByTestId("workspace-card-ada");

    search.value = {};
    setup({ capture });
    await waitFor(() => expect(screen.getAllByTestId("github-sign-in")[0]).toBeVisible());

    expect(capture).not.toHaveBeenCalledWith(
      "github_setup_installation_missing",
      expect.anything(),
    );
  });
});

describe("GithubSetupRoute setup_action=update", () => {
  it("behaves exactly like install: repos load for the id and bind normally", async () => {
    search.value = { installation_id: 147350515, setup_action: "update" };
    const { api } = setup({ projects: [{ id: "p-1", name: "Website" }] });

    await waitFor(() => expect(api.listInstallationRepos).toHaveBeenCalledWith("ada", "147350515"));
    const select = await screen.findByTestId("project-select-acme/website");
    fireEvent.change(select, { target: { value: "p-1" } });
    fireEvent.click(screen.getByRole("button", { name: "Connect" }));
    await waitFor(() =>
      expect(api.bindInstallationRepo).toHaveBeenCalledWith(
        "ada",
        "147350515",
        expect.objectContaining({
          repository: "acme/website",
          project_id: "p-1",
        }),
      ),
    );
  });
});

describe("GithubSetupRoute in a read-only workspace", () => {
  it("connects no repository, and shows why until another workspace is picked", async () => {
    const { api } = setup({
      workspaces: [ws("ada", "Ada Lovelace"), ws("acme", "Acme")],
      overrides: {
        getWorkspacePermissions: vi.fn().mockImplementation((slug: string) =>
          Promise.resolve({
            permissions: [],
            languages: [],
            ...(slug === "ada" && { read_only: { reason: "trial_ended" } }),
          }),
        ),
      },
    });
    const connect = await screen.findByTestId("create-and-connect-acme/website");
    await waitFor(() => expect(connect).toBeDisabled());
    expect(connect).toHaveAttribute("title", "The trial of this workspace has ended");
    expect(screen.getByTestId("read-only-notice")).toBeInTheDocument();
    fireEvent.click(connect);
    expect(api.createProject).not.toHaveBeenCalled();

    fireEvent.click(screen.getByTestId("workspace-card-acme"));
    await waitFor(() =>
      expect(screen.getByTestId("create-and-connect-acme/website")).toBeEnabled(),
    );
    expect(screen.queryByTestId("read-only-notice")).toBeNull();
  });
});

describe("GithubSetupRoute, what new content starts", () => {
  const repoRow = "acme/website";
  const atOnce = () => screen.getByTestId<HTMLInputElement>(`converge-on-push-${repoRow}`);
  const wait = () => screen.getByTestId<HTMLInputElement>(`converge-manual-${repoRow}`);
  const bound = (api: ApiAdapter) => vi.mocked(api.bindInstallationRepo).mock.calls[0]?.[2];
  const existing = { id: "p-1", name: "Website" };

  it("drafts at once in a new project", async () => {
    const { api } = setup();

    await screen.findByTestId(`detect-conclusion-${repoRow}`);
    expect(atOnce()).toBeChecked();
    fireEvent.click(screen.getByTestId(`create-and-connect-${repoRow}`));

    await waitFor(() => expect(bound(api)).toMatchObject({ converge: "on-push" }));
  });

  it("waits in a new project when the person picks that", async () => {
    const { api } = setup();

    await screen.findByTestId(`detect-conclusion-${repoRow}`);
    fireEvent.click(wait());
    fireEvent.click(screen.getByTestId(`create-and-connect-${repoRow}`));

    await waitFor(() => expect(bound(api)).toMatchObject({ converge: "manual" }));
  });

  it.each(["manual", "on-push"] as const)(
    "shows the setting of an existing project and leaves it (%s)",
    async (converge_policy) => {
      const { api } = setup({ projects: [{ ...existing, converge_policy }] });

      const select = await screen.findByTestId(`project-select-${repoRow}`);
      fireEvent.change(select, { target: { value: "p-1" } });
      expect(converge_policy === "manual" ? wait() : atOnce()).toBeChecked();
      fireEvent.click(screen.getByRole("button", { name: "Connect" }));

      await waitFor(() => expect(bound(api)).toMatchObject({ project_id: "p-1" }));
      expect(bound(api)).not.toHaveProperty("converge");
    },
  );

  it("changes an existing project when the person picks another setting", async () => {
    const { api } = setup({ projects: [{ ...existing, converge_policy: "manual" }] });

    const select = await screen.findByTestId(`project-select-${repoRow}`);
    fireEvent.change(select, { target: { value: "p-1" } });
    fireEvent.click(atOnce());
    fireEvent.click(screen.getByRole("button", { name: "Connect" }));

    await waitFor(() =>
      expect(bound(api)).toMatchObject({ project_id: "p-1", converge: "on-push" }),
    );
  });

  it("drops a pick with the project it was for", async () => {
    setup({ projects: [{ ...existing, converge_policy: "on-push" }] });

    const select = await screen.findByTestId(`project-select-${repoRow}`);
    fireEvent.click(wait());
    fireEvent.change(select, { target: { value: "p-1" } });
    expect(atOnce()).toBeChecked();
  });

  it("can be picked when the repository cannot be scanned", async () => {
    setup({
      overrides: { detectInstallationRepo: vi.fn().mockRejectedValue(new Error("no answer")) },
    });

    await screen.findByTestId(`detect-error-${repoRow}`);
    fireEvent.click(wait());
    expect(wait()).toBeChecked();
  });

  it("is shown on a closed row, which opens to change it", async () => {
    setup({
      overrides: {
        listInstallationRepos: vi
          .fn()
          .mockResolvedValue([repo, { ...repo, full_name: "acme/handbook" }]),
      },
    });

    const shown = await screen.findByTestId(`converge-now-${repoRow}`);
    expect(shown).toHaveTextContent("new content: drafted at once");
    expect(screen.queryByTestId(`detect-panel-${repoRow}`)).toBeNull();
    fireEvent.click(shown);
    fireEvent.click(wait());
    fireEvent.click(screen.getByTestId(`detect-toggle-${repoRow}`));
    expect(screen.getByTestId(`converge-now-${repoRow}`)).toHaveTextContent(
      "new content: waits for a run",
    );
  });
});

describe("GithubSetupRoute installation ownership", () => {
  it("spends the GitHub sign-in code before reading the installation", async () => {
    sessionStorage.setItem(
      "bowrain.github-sign-in",
      JSON.stringify({ slug: "ada", installationId: "147350515" }),
    );
    search.value = { code: "gh-code", state: "signed-state" };
    const { api } = setup();

    await waitFor(() =>
      expect(api.githubSignIn).toHaveBeenCalledWith("ada", "gh-code", "signed-state"),
    );
    // Only once the installation belongs to the workspace is it read.
    await waitFor(() => expect(api.listInstallationRepos).toHaveBeenCalledWith("ada", "147350515"));
    // The single-use code leaves the address.
    expect(router.navigate).toHaveBeenCalledWith(
      expect.objectContaining({
        search: expect.objectContaining({ installation_id: "147350515", code: undefined }),
        replace: true,
      }),
    );
  });

  it("says what the sign-in connected and why the rest was left out", async () => {
    sessionStorage.setItem(
      "bowrain.github-sign-in",
      JSON.stringify({ slug: "ada", installationId: "191440240" }),
    );
    search.value = { code: "gh-code", state: "signed-state" };
    setup({
      overrides: {
        githubSignIn: vi.fn().mockResolvedValue({
          github_login: "ada",
          connected: [{ installation_id: 147350515, account: "ada" }],
          held_elsewhere: [],
          not_connected: [
            { installation_id: 191440240, account: "acme", reason: "membership_unreadable" },
          ],
        }),
      },
    });

    const outcome = await screen.findByTestId("sign-in-outcome");
    expect(outcome).toHaveTextContent("ada");
    expect(screen.getByTestId("sign-in-row-ada")).toHaveTextContent("connected to ada");
    expect(screen.getByTestId("sign-in-row-acme")).toHaveTextContent("Members (read)");
  });

  it("never connects from an installation id alone", async () => {
    search.value = { installation_id: 147350515, setup_action: "install", state: "anything" };
    const { api } = setup();

    await waitFor(() => expect(api.listInstallationRepos).toHaveBeenCalled());
    expect(api.githubSignIn).not.toHaveBeenCalled();
  });

  it("offers the GitHub sign-in when the installation is not this workspace's", async () => {
    search.value = { installation_id: 147350515 };
    const { api } = setup({
      overrides: {
        listInstallationRepos: vi
          .fn()
          .mockRejectedValue(
            apiErrorFromResponse(404, JSON.stringify({ error: "installation not found" }), null),
          ),
      },
    });

    const notice = await screen.findByTestId("installation-not-connected");
    expect(notice).toHaveTextContent("not connected to");
    fireEvent.click(screen.getByTestId("github-sign-in"));
    await waitFor(() => expect(api.githubSignInUrl).toHaveBeenCalledWith("ada"));
    expect(JSON.parse(sessionStorage.getItem("bowrain.github-sign-in") ?? "{}")).toEqual({
      slug: "ada",
      installationId: "147350515",
    });
  });
});

describe("GithubSetupRoute workspace chooser", () => {
  it("renders a card per workspace and switches the selection on click", async () => {
    const { api } = setup({
      workspaces: [ws("ada", "Ada Lovelace"), ws("acme", "Acme Corp")],
    });

    const first = await screen.findByTestId("workspace-card-ada");
    const second = screen.getByTestId("workspace-card-acme");
    expect(first).toHaveAttribute("aria-pressed", "true");
    expect(second).toHaveAttribute("aria-pressed", "false");

    fireEvent.click(second);

    await waitFor(() =>
      expect(screen.getByTestId("workspace-card-acme")).toHaveAttribute("aria-pressed", "true"),
    );
    expect(screen.getByTestId("workspace-card-ada")).toHaveAttribute("aria-pressed", "false");
    await waitFor(() => expect(api.listProjects).toHaveBeenCalledWith("acme"));
    await waitFor(() =>
      expect(api.listInstallationRepos).toHaveBeenCalledWith("acme", "147350515"),
    );
  });

  it("shows a single workspace as the selected card", async () => {
    setup({ workspaces: [ws("ada", "Ada Lovelace")] });

    const card = await screen.findByTestId("workspace-card-ada");
    expect(card).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByText("ada")).toBeInTheDocument();
  });

  it("creates a workspace inline, selects it, and collapses the form", async () => {
    const { api } = setup();

    fireEvent.click(await screen.findByTestId("workspace-card-new"));
    fireEvent.change(screen.getByTestId("new-workspace-name"), {
      target: { value: "Team Rocket" },
    });
    // The handle is suggested from the name.
    expect(screen.getByTestId("new-workspace-slug")).toHaveValue("team-rocket");

    fireEvent.click(screen.getByTestId("new-workspace-create"));

    await waitFor(() =>
      expect(api.createWorkspace).toHaveBeenCalledWith("Team Rocket", "team-rocket"),
    );
    const created = await screen.findByTestId("workspace-card-team-rocket");
    expect(created).toHaveAttribute("aria-pressed", "true");
    expect(screen.queryByTestId("new-workspace-name")).not.toBeInTheDocument();
  });

  it("surfaces a server error inline and keeps the form open", async () => {
    const { api } = setup({
      overrides: {
        createWorkspace: vi.fn().mockRejectedValue(new Error("slug already taken")),
      },
    });

    fireEvent.click(await screen.findByTestId("workspace-card-new"));
    fireEvent.change(screen.getByTestId("new-workspace-name"), {
      target: { value: "Team Rocket" },
    });
    fireEvent.click(screen.getByTestId("new-workspace-create"));

    const notice = await screen.findByTestId("new-workspace-error");
    expect(notice).toHaveTextContent(/slug already taken/i);
    expect(api.createWorkspace).toHaveBeenCalled();
    expect(screen.getByTestId("new-workspace-name")).toBeInTheDocument();
  });
});

describe("GithubSetupRoute project path", () => {
  it("creates and binds a project inline with the repo's short name prefilled", async () => {
    const { api } = setup();

    const nameInput = await screen.findByTestId("new-project-name-acme/website");
    expect(nameInput).toHaveValue("website");

    fireEvent.click(screen.getByTestId("create-and-connect-acme/website"));

    await waitFor(() =>
      expect(api.createProject).toHaveBeenCalledWith("ada", "website", "en", ["fr"]),
    );
    await waitFor(() =>
      expect(api.bindInstallationRepo).toHaveBeenCalledWith(
        "ada",
        "147350515",
        expect.objectContaining({
          repository: "acme/website",
          project_id: "p-9",
        }),
      ),
    );
    // The row hands over to the import tracker.
    await screen.findByTestId("importing-acme/website");
  });

  it("binds an existing project chosen from the native select", async () => {
    const { api } = setup({ projects: [{ id: "p-1", name: "Website" }] });

    const select = await screen.findByTestId("project-select-acme/website");
    // "+ New project…" is the default: the inline create form is showing.
    expect(select).toHaveValue("__new__");
    expect(screen.getByTestId("new-project-name-acme/website")).toBeInTheDocument();

    fireEvent.change(select, { target: { value: "p-1" } });
    expect(screen.queryByTestId("new-project-name-acme/website")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Connect" }));

    await waitFor(() =>
      expect(api.bindInstallationRepo).toHaveBeenCalledWith(
        "ada",
        "147350515",
        expect.objectContaining({
          repository: "acme/website",
          project_id: "p-1",
        }),
      ),
    );
    expect(api.createProject).not.toHaveBeenCalled();
    await screen.findByTestId("importing-acme/website");
  });

  it("shows why the server rejected Create & connect, with the reference", async () => {
    setup({
      overrides: {
        createProject: vi.fn().mockRejectedValue(
          apiErrorFromResponse(
            403,
            JSON.stringify({
              error: "The trial of this workspace has ended.",
              code: "workspace_read_only",
              reason: "trial_ended",
              reference: "req-read-only-1",
            }),
          ),
        ),
      },
    });

    fireEvent.click(await screen.findByTestId("create-and-connect-acme/website"));

    const notice = await screen.findByTestId("connect-error-acme/website");
    expect(notice).toHaveTextContent("The trial of this workspace has ended");
    expect(notice).toHaveTextContent("The owner can subscribe under Settings, Billing.");
    expect(screen.getByTestId("connect-error-acme/website-reference")).toHaveTextContent(
      "req-read-only-1",
    );
    // Never the raw JSON the incident showed.
    expect(notice.textContent).not.toContain('{"error"');
  });
});

/**
 * This route is covered here rather than in `bowrain/apps/web/e2e` because the
 * e2e stack cannot reach GitHub: it configures no GitHub App, and every
 * installation endpoint mints a token against api.github.com. Issue #1972 names
 * the two pieces that would make the flow drivable end-to-end.
 */
describe("GithubSetupRoute starter prompt", () => {
  /** What the connector reports once the initial import has landed. */
  const importedStatus = { lastSync: "2026-08-11T09:00:00Z", errors: [] as string[] };

  it("offers the assistant prompt with the repository folded in, the moment it binds", async () => {
    setup();

    fireEvent.click(await screen.findByTestId("create-and-connect-acme/website"));

    const panel = await screen.findByTestId("github-setup-connected");
    expect(panel).toHaveTextContent("Build your brand starter pack with your AI");
    const prompt = screen.getByTestId("starter-prompt").textContent ?? "";
    expect(prompt).toContain("Install the kapi skill");
    expect(prompt).toContain("read https://github.com/acme/website");
    expect(prompt).toContain("the Ada Lovelace workspace");
    // The import is still running, and the prompt does not wait for it.
    expect(screen.getByTestId("importing-acme/website")).toBeInTheDocument();
  });

  it("keeps the user on the hand-over screen and offers the project explicitly", async () => {
    setup({ overrides: { getConnectorStatus: vi.fn().mockResolvedValue(importedStatus) } });

    fireEvent.click(await screen.findByTestId("create-and-connect-acme/website"));

    const open = await screen.findByTestId("github-setup-open-project");
    expect(screen.getByTestId("imported-acme/website")).toHaveTextContent("imported");
    // Nothing navigated on its own — the prompt would have gone unread.
    expect(router.navigate).not.toHaveBeenCalled();

    fireEvent.click(open);
    expect(router.navigate).toHaveBeenCalledWith({
      to: "/$workspace/content",
      params: { workspace: "ada" },
      search: { project: "p-9" },
    });
  });

  it("offers nothing before a repository is connected", async () => {
    setup();

    await screen.findByTestId("create-and-connect-acme/website");
    expect(screen.queryByTestId("github-setup-connected")).not.toBeInTheDocument();
  });

  it("copies the prompt to the clipboard", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      value: { writeText },
      configurable: true,
    });
    setup();

    fireEvent.click(await screen.findByTestId("create-and-connect-acme/website"));
    fireEvent.click(await screen.findByTestId("copy-starter-prompt"));

    await waitFor(() => expect(writeText).toHaveBeenCalledTimes(1));
    expect(writeText.mock.calls[0][0]).toContain("read https://github.com/acme/website");
  });
});

describe("GithubSetupRoute content detection", () => {
  it("auto-expands the single repo, shows the conclusion, proposal, and preview", async () => {
    const { api } = setup();

    const conclusion = await screen.findByTestId("detect-conclusion-acme/website");
    expect(conclusion).toHaveTextContent(
      "Detected: locale catalogs in src/locales · 2 files match",
    );
    expect(api.detectInstallationRepo).toHaveBeenCalledWith("ada", "147350515", "acme/website", {
      scope: undefined,
      patterns: undefined,
    });

    // The proposal pre-fills the editable patterns input.
    expect(screen.getByTestId("detect-patterns-acme/website")).toHaveValue("src/locales/**/*.json");
    const preview = screen.getByTestId("detect-preview-acme/website");
    expect(preview).toHaveTextContent("src/locales/en.json");
    expect(preview).toHaveTextContent("src/locales/fr.json");
    expect(screen.queryByTestId("detect-zero-match-acme/website")).not.toBeInTheDocument();
  });

  it("sends the detected proposal as the bind's patterns", async () => {
    const { api } = setup();

    await screen.findByTestId("detect-conclusion-acme/website");
    fireEvent.click(screen.getByTestId("create-and-connect-acme/website"));

    await waitFor(() =>
      expect(api.bindInstallationRepo).toHaveBeenCalledWith("ada", "147350515", {
        repository: "acme/website",
        project_id: "p-9",
        patterns: "src/locales/**/*.json",
        converge: "on-push",
      }),
    );
  });

  it("lets the user edit the patterns and binds with the edited value", async () => {
    const { api } = setup();

    await screen.findByTestId("detect-conclusion-acme/website");
    fireEvent.change(screen.getByTestId("detect-patterns-acme/website"), {
      target: { value: "docs/**/*.md,docs/**/*.mdx" },
    });
    fireEvent.click(screen.getByTestId("create-and-connect-acme/website"));

    await waitFor(() =>
      expect(api.bindInstallationRepo).toHaveBeenCalledWith("ada", "147350515", {
        repository: "acme/website",
        project_id: "p-9",
        patterns: "docs/**/*.md,docs/**/*.mdx",
        converge: "on-push",
      }),
    );
  });

  it("shows a plain warning when nothing matches instead of a silent empty import", async () => {
    setup({
      overrides: {
        detectInstallationRepo: vi.fn().mockResolvedValue({
          ...detection,
          signals: [],
          proposed_patterns: "**/*.json",
          match_count: 0,
          match_preview: [],
        }),
      },
    });

    const warning = await screen.findByTestId("detect-zero-match-acme/website");
    expect(warning).toHaveTextContent(/No translatable files match/);
    expect(screen.getByTestId("detect-conclusion-acme/website")).toHaveTextContent(
      "No known catalogs detected · 0 files match",
    );
  });

  it("offers a subdirectory scope for a monorepo and re-detects on selection", async () => {
    const scoped = {
      ...detection,
      monorepo_markers: ["pnpm-workspace.yaml"],
      workspaces: ["apps/api", "apps/web"],
      signals: [
        {
          id: "react-i18next",
          label: "i18next catalogs",
          dir: "apps/web/public/locales",
          files: 3,
        },
      ],
      proposed_patterns: "apps/web/public/locales/**/*.json",
      match_count: 3,
      match_preview: ["apps/web/public/locales/en/common.json"],
    };
    const { api } = setup({
      overrides: { detectInstallationRepo: vi.fn().mockResolvedValue(scoped) },
    });

    const conclusion = await screen.findByTestId("detect-conclusion-acme/website");
    expect(conclusion).toHaveTextContent(
      "Detected: pnpm monorepo · i18next catalogs in apps/web/public/locales · 3 files match",
    );

    fireEvent.change(screen.getByTestId("detect-scope-acme/website"), {
      target: { value: "apps/web" },
    });
    await waitFor(() =>
      expect(api.detectInstallationRepo).toHaveBeenCalledWith("ada", "147350515", "acme/website", {
        scope: "apps/web",
        patterns: undefined,
      }),
    );
  });
});

describe("GithubSetupRoute import lockout", () => {
  const docsRepo = { full_name: "acme/docs", default_branch: "main", private: false };

  it("locks the rest of the wizard while an import is in flight", async () => {
    setup({
      overrides: {
        listInstallationRepos: vi.fn().mockResolvedValue([repo, docsRepo]),
      },
    });

    fireEvent.click(await screen.findByTestId("create-and-connect-acme/website"));
    await screen.findByTestId("importing-acme/website");

    // The workspace cards lock…
    expect(screen.getByTestId("workspace-card-ada")).toBeDisabled();
    expect(screen.getByTestId("workspace-card-ada")).toHaveAttribute("aria-disabled", "true");
    expect(screen.getByTestId("workspace-card-new")).toBeDisabled();
    // …and so do the other row's controls.
    expect(screen.getByTestId("create-and-connect-acme/docs")).toBeDisabled();
    expect(screen.getByTestId("create-and-connect-acme/docs")).toHaveAttribute(
      "aria-disabled",
      "true",
    );
    expect(screen.getByTestId("new-project-name-acme/docs")).toBeDisabled();
    expect(screen.getByTestId("detect-toggle-acme/docs")).toBeDisabled();
  });

  it("keeps the lockout on failure but the importing row's Retry stays active", async () => {
    setup({
      overrides: {
        listInstallationRepos: vi.fn().mockResolvedValue([repo, docsRepo]),
        getConnectorStatus: vi.fn().mockResolvedValue({
          lastSync: "0001-01-01T00:00:00Z",
          errors: [CLONE_FAILURE],
        }),
      },
    });

    fireEvent.click(await screen.findByTestId("create-and-connect-acme/website"));

    const retry = await screen.findByTestId("retry-import-acme/website");
    expect(retry).toBeEnabled();
    expect(screen.getByTestId("create-and-connect-acme/docs")).toBeDisabled();
    expect(screen.getByTestId("workspace-card-ada")).toBeDisabled();
  });

  it("releases the lock when the connect itself fails", async () => {
    setup({
      overrides: {
        listInstallationRepos: vi.fn().mockResolvedValue([repo, docsRepo]),
        bindInstallationRepo: vi.fn().mockRejectedValue(new Error("boom")),
        createProject: vi.fn().mockRejectedValue(new Error("boom")),
      },
    });

    fireEvent.click(await screen.findByTestId("create-and-connect-acme/website"));

    await screen.findByTestId("connect-error-acme/website");
    expect(screen.getByTestId("create-and-connect-acme/docs")).toBeEnabled();
    expect(screen.getByTestId("workspace-card-ada")).toBeEnabled();
  });
});

describe("GithubSetupRoute import failure and progress", () => {
  it("shows the whole reason when the server stopped the import", async () => {
    const reason =
      "Nothing new was stored. kapi.yaml has redaction rules (defaults.redaction), and Bowrain stores text without applying them. " +
      "If Bowrain may store the text, remove the rules. If not, remove the connector and use kapi without the server for this project. " +
      "Anything an earlier sync stored is still on the server.";
    setup({
      overrides: {
        getConnectorStatus: vi.fn().mockResolvedValue({
          lastSync: "0001-01-01T00:00:00Z",
          errors: [reason],
        }),
      },
    });

    fireEvent.click(await screen.findByTestId("create-and-connect-acme/website"));

    const notice = await screen.findByTestId("import-error-acme/website");
    expect(notice).toHaveTextContent("The import failed");
    expect(notice).toHaveTextContent(reason);
  });

  it("surfaces the recorded server-side failure (production clone-error shape)", async () => {
    setup({
      overrides: {
        getConnectorStatus: vi.fn().mockResolvedValue({
          lastSync: "0001-01-01T00:00:00Z",
          errors: [CLONE_FAILURE],
        }),
      },
    });

    fireEvent.click(await screen.findByTestId("create-and-connect-acme/website"));

    // Never an endless "Importing…": the recorded error shows, with Retry and
    // a link to the project's connections.
    const failed = await screen.findByTestId("import-failed-acme/website");
    expect(screen.getByTestId("import-error-acme/website")).toHaveTextContent("exit status 128");
    expect(within(failed).getByRole("link", { name: "project's connections" })).toHaveAttribute(
      "href",
      expect.stringContaining("/settings/connections"),
    );
    expect(screen.getByTestId("retry-import-acme/website")).toBeEnabled();
    expect(screen.queryByTestId("importing-acme/website")).not.toBeInTheDocument();
  });

  it("retries through the connectors fetch and returns to the pending state", async () => {
    const status = vi.fn().mockResolvedValue({
      lastSync: "0001-01-01T00:00:00Z",
      errors: [CLONE_FAILURE],
    });
    const { api } = setup({
      overrides: {
        getConnectorStatus: status,
        fetchConnector: vi.fn(
          () =>
            new Promise(() => {
              // Keeps the retry pending, pinning the row back on "Importing…".
            }),
        ),
      },
    });

    fireEvent.click(await screen.findByTestId("create-and-connect-acme/website"));
    fireEvent.click(await screen.findByTestId("retry-import-acme/website"));

    await screen.findByTestId("importing-acme/website");
    expect(api.fetchConnector).toHaveBeenCalledWith("ada", "c-1", "p-9");
  });

  it("shows elapsed seconds and admits slowness after 45s (fake timers)", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      setup();

      fireEvent.click(await screen.findByTestId("create-and-connect-acme/website"));
      await screen.findByTestId("importing-acme/website");
      expect(screen.queryByTestId("import-slow-acme/website")).not.toBeInTheDocument();

      await act(async () => {
        await vi.advanceTimersByTimeAsync(46_000);
      });

      const elapsed = screen.getByTestId("import-elapsed-acme/website").textContent ?? "";
      expect(Number.parseInt(elapsed, 10)).toBeGreaterThanOrEqual(45);
      expect(screen.getByTestId("import-slow-acme/website")).toHaveTextContent(
        /Taking longer than expected/,
      );
    } finally {
      vi.useRealTimers();
    }
  });

  it("stops pretending when the status poll itself keeps failing", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      setup({
        overrides: {
          getConnectorStatus: vi.fn().mockRejectedValue(new Error("connector not found")),
        },
      });

      fireEvent.click(await screen.findByTestId("create-and-connect-acme/website"));
      await screen.findByTestId("importing-acme/website");

      // Three failed polls at the 2s interval flip the row to failed.
      await act(async () => {
        await vi.advanceTimersByTimeAsync(10_000);
      });

      await screen.findByTestId("import-failed-acme/website");
      expect(screen.getByTestId("retry-import-acme/website")).toBeEnabled();
    } finally {
      vi.useRealTimers();
    }
  });
});

describe("GithubSetupRoute account link", () => {
  it("links the member's GitHub account when the state is a link's", async () => {
    search.value = { code: "gh-code", state: "link.signed" };
    const { api } = setup({
      overrides: {
        linkGitHubAccount: vi
          .fn()
          .mockResolvedValue({ available: true, linked: true, login: "ada-gh" }),
      },
    });

    await screen.findByText("@ada-gh");
    expect(api.linkGitHubAccount).toHaveBeenCalledWith("gh-code", "link.signed");
    expect(api.githubSignIn).not.toHaveBeenCalled();
    expect(api.listInstallationRepos).not.toHaveBeenCalled();
  });

  it.each([
    ["their own workspace", "ada", "ada"],
    ["the first workspace of a person without one", undefined, "sam"],
  ])("leads back to the settings under %s", async (_, handle, slug) => {
    search.value = { code: "gh-code", state: "link.signed" };
    setup({
      overrides: {
        linkGitHubAccount: vi
          .fn()
          .mockResolvedValue({ available: true, linked: true, login: "ada-gh" }),
        getCurrentUser: vi
          .fn()
          .mockResolvedValue({ id: "u-ada", email: "ada@example.com", avatar_url: "", handle }),
        listWorkspaces: vi.fn().mockResolvedValue([
          { id: "w-sam", slug: "sam", name: "Sam", type: "personal", role: "owner" },
          { id: "w-ada", slug: "ada", name: "Ada", type: "personal", role: "owner" },
        ]),
      },
    });

    const back = await screen.findByText("Back to account settings");
    expect(back).toHaveAttribute("href", `/${slug}/user-settings`);
  });

  it("says when the account is not linked", async () => {
    search.value = { code: "gh-code", state: "link.signed" };
    setup({
      overrides: {
        linkGitHubAccount: vi.fn().mockRejectedValue(new Error("linked to another person")),
      },
    });

    await screen.findByText("Your GitHub account is not linked");
  });
});

describe("GithubSetupRoute first import", () => {
  /** The import is complete, and 512 files wait for their translation. */
  const imported = { lastSync: "2026-12-28T09:00:00Z", errors: [], filesNotTranslated: 512 };
  const lines = (el: HTMLElement) =>
    [...el.querySelectorAll("dl > div")].map((line) => line.textContent);

  async function connect(options: Parameters<typeof setup>[0] = {}) {
    const { overrides, ...rest } = options;
    const opened = setup({
      ...rest,
      overrides: { getConnectorStatus: vi.fn().mockResolvedValue(imported), ...overrides },
    });
    fireEvent.click(await screen.findByTestId("create-and-connect-acme/website"));
    return opened;
  }

  it("asks with the files at once, and with the credits when they are calculated", async () => {
    let answer: (e: typeof estimate) => void = () => {};
    const { api } = await connect({
      overrides: {
        estimateConvergence: vi.fn(() => new Promise((resolve) => (answer = resolve))),
      },
    });
    const question = await screen.findByTestId("first-import-question");
    expect(within(question).getByRole("heading")).toHaveTextContent("Translate the first import?");
    await waitFor(() =>
      expect(lines(question)).toEqual([
        "FilesAlso read for names and terms512",
        "CreditsBeing calculated",
      ]),
    );
    const start = within(question).getByRole("button", { name: "Translate now" });
    expect(start).toBeDisabled();

    act(() => answer(estimate));
    await waitFor(() =>
      expect(lines(question)).toEqual([
        "FilesAlso read for names and terms512",
        "Blocks to translateIn 3 languages, 1,300 from content memory27,600",
        "CreditsYou have 1,000,000About 610,000",
      ]),
    );
    fireEvent.click(start);
    expect(await screen.findByText("Bowrain translates the files now")).toBeInTheDocument();
    expect(api.translateFirstImport).toHaveBeenCalledExactlyOnceWith("ada", "p-9");
  });

  it("keeps showing that the translation started when no file waits any more", async () => {
    const status = vi.fn().mockResolvedValue(imported);
    const { queryClient } = await connect({ overrides: { getConnectorStatus: status } });
    const start = await screen.findByRole("button", { name: "Translate now" });
    await waitFor(() => expect(start).toBeEnabled());
    fireEvent.click(start);
    await screen.findByText("Bowrain translates the files now");
    status.mockResolvedValue({ ...imported, filesNotTranslated: undefined });
    await act(() => queryClient.refetchQueries({ queryKey: ["github-setup-import"] }));
    expect(screen.getByText("Bowrain translates the files now")).toBeInTheDocument();
  });

  it("starts nothing with Later, and keeps the button", async () => {
    const { api } = await connect();
    fireEvent.click(await screen.findByRole("button", { name: "Later" }));
    expect(screen.queryByTestId("first-import-question")).toBeNull();
    const line = screen.getByTestId("files-not-translated");
    expect(line).toHaveTextContent("512 files not translated");
    expect(api.translateFirstImport).not.toHaveBeenCalled();
    fireEvent.click(within(line).getByRole("button", { name: "Translate now" }));
    expect(await screen.findByRole("dialog")).toHaveTextContent("Translate the first import?");
  });

  it.each([
    ["nothing is translated", { ...imported, filesNotTranslated: undefined }],
    ["the import still runs", { ...imported, lastSync: "" }],
  ])("asks nothing while %s", async (_, status) => {
    const { api } = await connect({
      overrides: { getConnectorStatus: vi.fn().mockResolvedValue(status) },
    });
    await waitFor(() => expect(api.getConnectorStatus).toHaveBeenCalled());
    await screen.findByTestId("github-setup-connected");
    expect(screen.queryByTestId("first-import-question")).toBeNull();
    expect(api.estimateConvergence).not.toHaveBeenCalled();
  });

  it("shows the files to a person who may not translate, without a button", async () => {
    const { api } = await connect({
      overrides: {
        getCallerPermissions: vi
          .fn()
          .mockResolvedValue({ permissions: ["view_content"], languages: [] }),
      },
    });
    await waitFor(() =>
      expect(screen.getByTestId("files-not-translated")).toHaveTextContent(
        /^512 files not translated$/,
      ),
    );
    expect(api.translateFirstImport).not.toHaveBeenCalled();
  });

  it.each([
    [
      "credits for a part of the texts",
      { balance: 200000, covers_all_ai: false, covers_ai_units: 8600 },
      "CreditsYou have 200,000 · Enough for about 8,600 blocks AI settingsAbout 610,000",
      true,
    ],
    [
      "no credits left, and texts in the content memory",
      { balance: -20, covers_all_ai: false, covers_ai_units: 0 },
      "CreditsNone left, about 610,000 credits missing AI settingsAbout 610,000",
      true,
    ],
    ["no credit limit", { unlimited: true, covers_all_ai: true }, "CreditsAbout 610,000", true],
    ["no billing", undefined, undefined, true],
  ])("has the line for a workspace with %s", async (_, credits, line, startable) => {
    await connect({
      overrides: {
        estimateConvergence: vi.fn().mockResolvedValue({
          ...estimate,
          credits: credits && { ...estimate.credits, ...credits },
        }),
      },
    });
    const question = await screen.findByTestId("first-import-question");
    await within(question).findByText("Blocks to translate");
    if (line?.includes("AI settings")) await within(question).findByText("AI settings");
    expect(lines(question).slice(2)).toEqual(line ? [line] : []);
    const start = within(question).getByRole("button", { name: "Translate now" });
    if (startable) expect(start).toBeEnabled();
    else expect(start).toBeDisabled();
  });

  it.each([
    ["is off when only the AI could translate the texts", { pending: 26300, via_ai: 26300 }, false],
    ["is on when no text is left to translate", { pending: 0, via_ai: 0 }, true],
  ])("without credits and content memory, the button %s", async (_, totals, startable) => {
    await connect({
      overrides: {
        estimateConvergence: vi.fn().mockResolvedValue({
          ...estimate,
          totals: { ...estimate.totals, ...totals, via_memory: 0 },
          credits: { ...estimate.credits, balance: 0, covers_all_ai: false, covers_ai_units: 0 },
        }),
      },
    });
    const question = await screen.findByTestId("first-import-question");
    await within(question).findByText("Blocks to translate");
    const start = within(question).getByRole("button", { name: "Translate now" });
    if (startable) expect(start).toBeEnabled();
    else expect(start).toBeDisabled();
  });

  it("shows that a translation on the workspace's own AI uses no credits", async () => {
    await connect({
      overrides: {
        estimateConvergence: vi
          .fn()
          .mockResolvedValue({ ...estimate, credits: undefined, own_ai: true }),
      },
    });
    const question = await screen.findByTestId("first-import-question");
    await within(question).findByText("Blocks to translate");
    expect(lines(question).slice(2)).toEqual([
      "CreditsRuns on your workspace's own AI, no credits used0",
    ]);
    expect(within(question).getByRole("button", { name: "Translate now" })).toBeEnabled();
  });

  it("shows the credits to two significant digits", async () => {
    await connect({
      overrides: {
        estimateConvergence: vi.fn().mockResolvedValue({
          ...estimate,
          credits: { ...estimate.credits, estimated_credits: 22431 },
        }),
      },
    });
    expect(await screen.findByText("About 22,000")).toBeInTheDocument();
  });

  it("can start without an estimate, and shows why a start failed", async () => {
    await connect({
      overrides: {
        estimateConvergence: vi.fn().mockRejectedValue(new Error("no estimate")),
        translateFirstImport: vi.fn().mockRejectedValue(new Error("The server is full.")),
      },
    });
    const question = await screen.findByTestId("first-import-question");
    expect(await within(question).findByText("Could not be calculated")).toBeInTheDocument();
    fireEvent.click(within(question).getByRole("button", { name: "Translate now" }));
    expect(
      await within(question).findByText("The translation was not started"),
    ).toBeInTheDocument();
  });
});
