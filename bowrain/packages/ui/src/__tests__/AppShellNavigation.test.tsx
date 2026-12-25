import { describe, it, expect, vi } from "vite-plus/test";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { TooltipProvider } from "@neokapi/ui-primitives";
import { AppShell, type AppShellProps } from "../components/AppShell";
import { ProjectPicker } from "../components/ProjectPicker";
import type { Workspace } from "../types/api";

const workspace = { id: "ws1", slug: "acme", name: "Acme" } as Workspace;

function renderShell(props: Partial<AppShellProps> = {}) {
  const onOpen = vi.fn();
  // Both hosts wrap the router in a TooltipProvider (their root layouts), and
  // the workspace switcher's tooltip needs one.
  render(
    <TooltipProvider>
      <AppShell
        workspaces={[workspace]}
        activeWorkspace={workspace}
        onSelectWorkspace={vi.fn()}
        place="home"
        tab="overview"
        onOpen={onOpen}
        {...props}
      >
        <p>the page</p>
      </AppShell>
    </TooltipProvider>,
  );
  return { onOpen };
}

const names = (el: HTMLElement) =>
  within(el)
    .getAllByRole("button")
    .map((b) => b.textContent);

describe("the places", () => {
  it("are the same five on every page, in one order", () => {
    renderShell({ place: "content", tab: "languages", projectName: "Docs site" });
    expect(screen.getAllByTestId(/^nav-/).map((b) => b.textContent)).toEqual([
      "Home",
      "Review",
      "Content",
      "Context",
      "Settings",
    ]);
  });

  it("mark the one the page belongs to, and open the one clicked", async () => {
    const { onOpen } = renderShell({ place: "review", tab: "queue" });
    expect(screen.getByTestId("nav-review")).toHaveAttribute("aria-current", "page");
    expect(screen.getByTestId("nav-home")).not.toHaveAttribute("aria-current");
    await userEvent.click(screen.getByTestId("nav-context"));
    expect(onOpen).toHaveBeenCalledWith("context");
  });

  it("count what waits behind them, and nothing at zero", () => {
    renderShell({ counts: { review: 3, home: 0 } });
    expect(screen.getByTestId("nav-review")).toHaveAccessibleName(/^Review\W*3 waiting$/);
    expect(screen.getByTestId("nav-home")).toHaveAccessibleName("Home");
    expect(screen.queryByTestId("count-home")).toBeNull();
  });

  it("mark none on a page outside them, and draw no tabs", () => {
    renderShell({ place: undefined, tab: undefined });
    for (const entry of screen.getAllByTestId(/^nav-/)) {
      expect(entry).not.toHaveAttribute("aria-current");
    }
    expect(screen.queryByTestId(/^tab-/)).toBeNull();
  });
});

describe("the bar at the top", () => {
  // It names the project and the document, which a session recording masks.
  it("is marked as content, all of it", () => {
    renderShell({
      pickerSlot: (
        <ProjectPicker projects={[{ id: "p1", name: "Merger" }]} projectId="p1" onPick={vi.fn()} />
      ),
      breadcrumbs: [{ label: "Documents" }, { label: "merger-plan.md" }],
    });
    const named = [...screen.getAllByText(/merger/i), ...screen.getAllByLabelText(/merger/i)];
    expect(named).toHaveLength(3);
    expect(named.filter((el) => !el.closest("[data-sensitive]"))).toEqual([]);
  });
});

describe("the tabs of a place", () => {
  it("are its pages, with the open one marked", async () => {
    const { onOpen } = renderShell({ place: "context", tab: "terms" });
    const row = screen.getByRole("navigation", { name: "Context" });
    expect(names(row)).toEqual(["Explore", "Terms", "Rules", "Voice", "Content memory"]);
    expect(within(row).getByRole("button", { current: "page" })).toHaveTextContent("Terms");
    await userEvent.click(within(row).getByRole("button", { name: "Rules" }));
    expect(onOpen).toHaveBeenCalledWith("context", "rules");
  });

  it("are not drawn for a place with one page", () => {
    renderShell({ place: "review", tab: "queue" });
    expect(screen.queryByTestId(/^tab-/)).toBeNull();
    expect(screen.queryByRole("navigation", { name: "Review" })).toBeNull();
  });

  // The picker names a project; a page that shows every project's rows says so.
  it("say when a page is shared by all projects while one is picked", () => {
    renderShell({ place: "context", tab: "terms", projectName: "Docs site" });
    expect(screen.getByTestId("shared-page")).toHaveTextContent("Shared by all projects");
  });

  it.each([
    ["no project is picked", { tab: "terms", projectName: undefined }],
    ["the page follows the project", { tab: "rules", projectName: "Docs site" }],
  ])("say nothing of it when %s", (_when, props) => {
    renderShell({ place: "context", ...props });
    expect(screen.queryByTestId("shared-page")).toBeNull();
  });
});

describe("Settings", () => {
  it("has five tabs, as the other places have theirs", async () => {
    const { onOpen } = renderShell({ place: "settings", tab: "people" });
    const row = screen.getByRole("navigation", { name: "Settings" });
    expect(names(row)).toEqual(["General", "People", "Connections", "Automations", "Billing"]);
    await userEvent.click(within(row).getByRole("button", { name: "Billing" }));
    expect(onOpen).toHaveBeenCalledWith("settings", "billing");
  });

  // One subscription pays for every project.
  it("says that billing is shared while a project is picked", () => {
    renderShell({ place: "settings", tab: "billing", projectName: "Docs site" });
    expect(screen.getByTestId("shared-page")).toBeInTheDocument();
  });
});

describe("the trail in the header", () => {
  it("leads back to the page's tab from below it", async () => {
    const up = vi.fn();
    renderShell({
      place: "content",
      tab: "documents",
      breadcrumbs: [{ label: "Documents", onClick: up }, { label: "docs/a.md" }],
    });
    const trail = screen.getByRole("navigation", { name: /breadcrumb/i });
    expect(within(trail).getByText("docs/a.md")).toBeInTheDocument();
    await userEvent.click(within(trail).getByText("Documents"));
    expect(up).toHaveBeenCalledOnce();
  });

  it("draws nothing on the tab itself, which its row already marks", () => {
    renderShell({ breadcrumbs: [{ label: "Overview" }] });
    expect(screen.queryByRole("navigation", { name: /breadcrumb/i })).toBeNull();
  });
});

describe("the project picker", () => {
  const projects = [
    { id: "p1", name: "Docs site" },
    { id: "p2", name: "Shop" },
    { id: "p3", name: "Shop" },
  ];

  it("names all projects until one is picked", () => {
    render(<ProjectPicker projects={projects} onPick={vi.fn()} />);
    expect(screen.getByTestId("project-picker")).toHaveTextContent("All projects");
  });

  it("names a project by its id only once the list is there without it", () => {
    const { rerender } = render(<ProjectPicker projectId="gone" onPick={vi.fn()} />);
    expect(screen.getByTestId("project-picker")).toHaveTextContent("…");
    rerender(<ProjectPicker projects={projects} projectId="gone" onPick={vi.fn()} />);
    expect(screen.getByTestId("project-picker")).toHaveTextContent("gone");
  });

  it("picks a project by its id, and all of them again", async () => {
    const onPick = vi.fn();
    render(<ProjectPicker projects={projects} projectId="p2" onPick={onPick} />);
    await userEvent.click(screen.getByTestId("project-picker"));
    await userEvent.click(screen.getByTestId("pick-project-p3"));
    expect(onPick).toHaveBeenLastCalledWith("p3");

    await userEvent.click(screen.getByTestId("project-picker"));
    await userEvent.click(screen.getByTestId("pick-all-projects"));
    expect(onPick).toHaveBeenLastCalledWith(undefined);
  });

  it("finds a project by its name and never by its id", async () => {
    render(<ProjectPicker projects={projects} onPick={vi.fn()} />);
    await userEvent.click(screen.getByTestId("project-picker"));
    await userEvent.type(screen.getByPlaceholderText("Find a project"), "docs");
    expect(screen.getByTestId("pick-project-p1")).toBeInTheDocument();
    expect(screen.queryByTestId("pick-project-p2")).toBeNull();
    await userEvent.clear(screen.getByPlaceholderText("Find a project"));
    await userEvent.type(screen.getByPlaceholderText("Find a project"), "p2");
    expect(screen.queryByTestId("pick-project-p2")).toBeNull();
  });

  it("is worked with the keyboard", async () => {
    const onPick = vi.fn();
    render(<ProjectPicker projects={projects} onPick={onPick} />);
    await userEvent.tab();
    await userEvent.keyboard("{Enter}");
    await userEvent.type(screen.getByPlaceholderText("Find a project"), "docs{Enter}");
    expect(onPick).toHaveBeenCalledWith("p1");
  });

  // The list loads after the page. Until then the picker must not claim that
  // the page shows every project.
  it("names a picked project the list does not hold yet by its id", () => {
    render(<ProjectPicker projects={[]} projectId="p9" onPick={vi.fn()} />);
    expect(screen.getByTestId("project-picker")).toHaveTextContent("p9");
  });
});
