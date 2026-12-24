import { beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { fireEvent, render, screen, waitFor, within } from "./testUtils";
import App from "../App";
import { api } from "../hooks/useApi";
import type { KapiProject, TabInfo } from "../types/api";

// The real App, with the backend answering for the open projects: what the
// rail opens, and which project it opens it for.
const compass: TabInfo = {
  id: "a",
  name: "compass",
  path: "/p/compass/kapi.yaml",
  recipe_written: true,
};
const northsea: TabInfo = {
  id: "b",
  name: "northsea",
  path: "/p/northsea/kapi.yaml",
  recipe_written: true,
};

function open(tabs: TabInfo[]) {
  vi.spyOn(api, "getSessionState").mockResolvedValue({
    lastOpenProjects: [],
    activeProject: "",
  } as never);
  vi.spyOn(api, "listTabs").mockResolvedValue(tabs);
  vi.spyOn(api, "getProject").mockImplementation(async (id: string): Promise<KapiProject> => ({
    version: "v1",
    name: tabs.find((tab) => tab.id === id)!.name,
  }));
  vi.spyOn(api, "listWorkspaceProjects").mockResolvedValue({
    location: "/w",
    read_only: false,
    projects: tabs.map((tab) => ({
      key: tab.id,
      name: tab.name,
      last_active: "2026-10-01T10:00:00Z",
      checkouts: [{ path: `/p/${tab.name}`, recipe: tab.path, missing: false }],
    })),
  });
  render(<App />);
}

const rail = () => screen.getByRole("navigation", { name: "Places" });
const strip = () => screen.getByRole("tablist", { name: "Projects" });
const projectTab = (name: string) => within(strip()).getByRole("tab", { name: new RegExp(name) });

describe("App: the places and the project they are about", () => {
  beforeEach(() => {
    vi.spyOn(api, "setUnsavedTabs").mockResolvedValue(undefined);
  });

  it("opens the place of the one open project while All projects is picked", async () => {
    open([compass]);
    await waitFor(() => expect(projectTab("compass")).toBeInTheDocument());
    fireEvent.click(projectTab("All projects"));
    await waitFor(() =>
      expect(projectTab("All projects")).toHaveAttribute("aria-selected", "true"),
    );

    fireEvent.click(within(rail()).getByRole("button", { name: "Content" }));
    await waitFor(() => expect(projectTab("compass")).toHaveAttribute("aria-selected", "true"));
    expect(within(rail()).getByRole("button", { name: "Content" })).toHaveAttribute(
      "aria-current",
      "page",
    );
    expect(screen.getByTestId("tab-documents")).toHaveAttribute("aria-current", "page");
  });

  it("asks which project when several are open, and opens the place for the one picked", async () => {
    open([compass, northsea]);
    await waitFor(() => expect(projectTab("northsea")).toBeInTheDocument());
    fireEvent.click(projectTab("All projects"));
    fireEvent.click(within(rail()).getByRole("button", { name: "Context" }));

    expect(await screen.findByText(/^Open a project first\./)).toBeInTheDocument();
    expect(projectTab("All projects")).toHaveAttribute("aria-selected", "true");
    fireEvent.click(await screen.findByTestId("choose-project-b"));
    await waitFor(() => expect(projectTab("northsea")).toHaveAttribute("aria-selected", "true"));
    expect(within(rail()).getByRole("button", { name: "Context" })).toHaveAttribute(
      "aria-current",
      "page",
    );
  });

  it("keeps the place of a project when another is picked and it is picked again", async () => {
    open([compass, northsea]);
    await waitFor(() => expect(projectTab("northsea")).toBeInTheDocument());
    fireEvent.click(projectTab("compass"));
    fireEvent.click(within(rail()).getByRole("button", { name: "Settings" }));
    await waitFor(() => expect(screen.getByTestId("tab-general")).toBeInTheDocument());
    fireEvent.click(projectTab("northsea"));
    fireEvent.click(projectTab("compass"));
    await waitFor(() =>
      expect(within(rail()).getByRole("button", { name: "Settings" })).toHaveAttribute(
        "aria-current",
        "page",
      ),
    );
  });
});
