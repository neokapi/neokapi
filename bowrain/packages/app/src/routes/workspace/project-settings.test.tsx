// @vitest-environment jsdom
import { Suspense } from "react";
import { beforeAll, describe, expect, it, vi } from "vite-plus/test";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiProvider, type ApiAdapter, type ProjectInfo, type Workspace } from "@neokapi/ui";
import { ProjectSettingsRoute } from "./project-settings";

const activeWorkspace = { id: "w1", slug: "acme", name: "Acme", role: "owner" } as Workspace;

vi.mock("@tanstack/react-router", async (original) => ({
  ...(await original<object>()),
  useNavigate: () => vi.fn(),
  useParams: () => ({ workspace: "acme" }),
  useSearch: () => ({ project: "p1" }),
  useRouteContext: () => ({ activeWorkspace }),
}));

beforeAll(() => {
  // Radix's select asks for these, and jsdom has none of them.
  Element.prototype.hasPointerCapture ??= () => false;
  Element.prototype.scrollIntoView ??= () => undefined;
});

/** Opens the settings of a project the server holds as `held`. */
function open(held: Partial<ProjectInfo>, refuse?: Error) {
  let project = { id: "p1", name: "Site", target_languages: ["fr"], ...held } as ProjectInfo;
  const updateProject = vi.fn(async (_ws: string, _id: string, change: Partial<ProjectInfo>) => {
    if (refuse) throw refuse;
    project = { ...project, ...change };
    return project;
  });
  const api = new Proxy({} as ApiAdapter, {
    get: (_, name) => {
      if (name === "getProject") return () => Promise.resolve(project);
      if (name === "updateProject") return updateProject;
      return () => new Promise(() => undefined);
    },
  });
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ApiProvider adapter={api}>
        <Suspense fallback={null}>
          <ProjectSettingsRoute />
        </Suspense>
      </ApiProvider>
    </QueryClientProvider>,
  );
  return updateProject;
}

const choice = () => screen.findByRole("combobox", { name: "When new content arrives" });

describe("what new content starts", () => {
  it("shows the policy the server holds", async () => {
    open({ converge_policy: "manual" });
    expect((await choice()).textContent).toBe("Wait until somebody starts a run");
    expect(screen.queryByText(/Set in kapi\.yaml/)).toBeNull();
  });

  it("saves the choice as the project's policy", async () => {
    const save = open({ converge_policy: "on-push" });
    const user = userEvent.setup();
    await user.click(await choice());
    await user.click(
      await screen.findByRole("option", { name: "Wait until somebody starts a run" }),
    );
    expect(save).toHaveBeenCalledWith("acme", "p1", { converge_policy: "manual" });
    await vi.waitFor(async () =>
      expect((await choice()).textContent).toBe("Wait until somebody starts a run"),
    );
  });

  it("shows the server's value again when the change is refused", async () => {
    open({ converge_policy: "on-push" }, new Error("no permission"));
    const user = userEvent.setup();
    await user.click(await choice());
    await user.click(
      await screen.findByRole("option", { name: "Wait until somebody starts a run" }),
    );
    expect(await screen.findByText("Couldn't change the project")).toBeTruthy();
    await vi.waitFor(async () =>
      expect((await choice()).textContent).toBe("Draft translations at once"),
    );
  });

  it("says where a project's recipe sets it", async () => {
    open({ converge_policy: "on-push", settings_owner: "recipe" });
    expect((await choice()).textContent).toBe("Draft translations at once");
    expect(screen.getByText(/^Set in kapi\.yaml\./)).toBeTruthy();
  });
});
