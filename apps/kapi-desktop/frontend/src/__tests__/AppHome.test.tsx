import { render, screen, within } from "./testUtils";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi } from "vite-plus/test";
import { AppHome } from "../components/AppHome";
import { HOME_FEED } from "../stories/fixtures/home";
import {
  NEWER_ROW,
  ONE_PROJECT_ROWS,
  SEVERAL_ROWS,
  WORKSPACE_RULES,
  workspaceOf,
} from "../stories/fixtures/standings";
import type { WorkspaceHome, WorkspaceProject } from "../types/api";

const emptyWorkspace: WorkspaceHome = {
  location: "/fakehome/.local/share/kapi/workspaces/default",
  read_only: false,
  projects: [],
};

const defaultProps = {
  workspace: emptyWorkspace,
  workspaceRules: [],
  feed: HOME_FEED,
  startHereDismissed: false,
  hasOpenProject: false,
  onDismissStartHere: vi.fn(),
  onOpenReview: vi.fn(),
  onOpenActivity: vi.fn(),
  onOpenCheckout: vi.fn(),
  onOpenContext: vi.fn(),
  onForgetProject: vi.fn(),
  onNewProject: vi.fn(),
  onOpenProject: vi.fn(),
  onCreateSampleProject: vi.fn(),
};

/** One project with one live checkout. */
function project(overrides: Partial<WorkspaceProject> = {}): WorkspaceProject {
  return {
    key: "prj_kapimart",
    name: "KapiMart",
    last_active: "2026-09-20T09:00:00Z",
    checkouts: [
      {
        path: "/fakehome/src/kapimart",
        recipe: "/fakehome/src/kapimart/kapi.yaml",
        missing: false,
      },
    ],
    ...overrides,
  };
}

function withProjects(...projects: WorkspaceProject[]): WorkspaceHome {
  return { ...emptyWorkspace, projects };
}

const slot = (name: string) => document.querySelector(`[data-slot='${name}']`);
const slots = (name: string) => Array.from(document.querySelectorAll(`[data-slot='${name}']`));

describe("AppHome", () => {
  it("opens on your context, with where the workspace is", () => {
    render(<AppHome {...defaultProps} />);
    expect(screen.getByRole("heading", { level: 1, name: "All projects" })).toBeInTheDocument();
    // The location is a value: its last segment, the whole path in the tooltip.
    expect(slot("workspace-location")?.textContent).toBe("default");
    expect(screen.queryByText(/workspaces\/default/)).not.toBeInTheDocument();
  });

  it("composes the sections in the order a reader meets them", () => {
    render(
      <AppHome
        {...defaultProps}
        workspace={workspaceOf(SEVERAL_ROWS)}
        workspaceRules={WORKSPACE_RULES}
      />,
    );
    const order = [
      "needs-you",
      "what-changed",
      "home-projects",
      "workspace-rules",
      "start-here",
    ].map((name) => slot(name));
    expect(order.every(Boolean)).toBe(true);
    for (let i = 1; i < order.length; i++) {
      expect(
        order[i - 1]!.compareDocumentPosition(order[i]!) & Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy();
    }
  });

  it("carries no quick tools: flows are in a project's settings", () => {
    render(<AppHome {...defaultProps} workspace={workspaceOf(SEVERAL_ROWS)} />);
    expect(screen.queryByText("Quick tools")).not.toBeInTheDocument();
    expect(screen.queryByText("Design a Flow")).not.toBeInTheDocument();
    expect(screen.queryByText("Run a Tool")).not.toBeInTheDocument();
  });

  it("draws Applies in every project only when the workspace holds a rule", () => {
    const { rerender } = render(
      <AppHome {...defaultProps} workspace={workspaceOf(SEVERAL_ROWS)} workspaceRules={[]} />,
    );
    expect(slot("workspace-rules")).toBeNull();
    expect(screen.queryByText("Applies in every project")).not.toBeInTheDocument();
    expect(screen.queryByText(/apply more widely/)).not.toBeInTheDocument();
    rerender(
      <AppHome
        {...defaultProps}
        workspace={workspaceOf(SEVERAL_ROWS)}
        workspaceRules={WORKSPACE_RULES}
      />,
    );
    expect(screen.getByText("Applies in every project")).toBeInTheDocument();
  });

  it("lists the projects something waits in, with the numbers Review shows for them", () => {
    render(<AppHome {...defaultProps} workspace={workspaceOf(SEVERAL_ROWS)} />);
    const needs = slot("needs-you")!;
    expect(within(needs as HTMLElement).getByRole("heading")).toHaveTextContent("Needs you11");
    // KapiMart's two suggestions and its disagreement are three questions.
    expect(slots("needs-you-row").map((row) => row.textContent)).toEqual([
      "4Acme Help CenterSuggested rules and termsReview",
      "4HandbookSuggested rules and termsReview",
      "3KapiMartSuggested rules and termsReview",
    ]);
  });

  it("has no total beside the heading when one project waits", () => {
    render(<AppHome {...defaultProps} workspace={workspaceOf(ONE_PROJECT_ROWS)} />);
    expect(slot("needs-you")!.querySelector("h2, h3")).toHaveTextContent(/^Needs you$/);
  });

  it("opens Review of a project from its row", async () => {
    const onOpenReview = vi.fn();
    render(
      <AppHome
        {...defaultProps}
        workspace={workspaceOf(ONE_PROJECT_ROWS)}
        onOpenReview={onOpenReview}
      />,
    );
    await userEvent.click(
      within(slot("needs-you") as HTMLElement).getByRole("button", { name: "Acme Help Center" }),
    );
    expect(onOpenReview).toHaveBeenCalledWith(expect.objectContaining({ key: "prj_acmehelp" }));
  });

  it("says that nothing waits", () => {
    render(<AppHome {...defaultProps} workspace={withProjects(project())} />);
    expect(slot("needs-you")).toHaveTextContent("Nothing waits for you");
  });

  it("names a project it can't open, with the reason, and lists the others", () => {
    const damaged = project({
      key: "prj_damaged",
      name: "Old Handbook",
      context: {
        project: "prj_damaged",
        suggested: 0,
        conflicts: 0,
        unreadable: "the database file is damaged",
      },
    });
    render(
      <AppHome
        {...defaultProps}
        workspace={workspaceOf([...ONE_PROJECT_ROWS, NEWER_ROW, damaged])}
      />,
    );
    expect(slots("needs-you-row")).toHaveLength(1);
    expect(slots("needs-you-paused").map((row) => row.textContent)).toEqual([
      "FernwellA newer version of kapi wrote its data. Update Kapi Desktop to open it.",
      "Old Handbookthe database file is damaged",
    ]);
  });

  it("opens Activity on a session, and on all of them", async () => {
    const onOpenActivity = vi.fn();
    render(
      <AppHome
        {...defaultProps}
        workspace={workspaceOf(ONE_PROJECT_ROWS)}
        onOpenActivity={onOpenActivity}
      />,
    );
    const changed = within(slot("what-changed") as HTMLElement);
    await userEvent.click(changed.getByRole("button", { name: /Ada/ }));
    expect(onOpenActivity).toHaveBeenLastCalledWith("day");
    await userEvent.click(changed.getByRole("button", { name: "All activity" }));
    expect(onOpenActivity).toHaveBeenLastCalledWith();
  });

  it("leaves Get started to carry a first run", () => {
    render(<AppHome {...defaultProps} />);
    expect(slot("needs-you")).toBeNull();
    expect(slot("what-changed")).toBeNull();
    const start = slot("start-here")!;
    expect(
      start.compareDocumentPosition(slot("home-projects")!) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
  });

  it("marks a workspace open for reading only in the header", () => {
    render(<AppHome {...defaultProps} workspace={workspaceOf(ONE_PROJECT_ROWS, true)} />);
    expect(slot("workspace-read-only")).toHaveTextContent("Read only");
  });

  it("shows Get started until it is hidden", async () => {
    const onDismissStartHere = vi.fn();
    const { rerender } = render(
      <AppHome {...defaultProps} onDismissStartHere={onDismissStartHere} />,
    );
    expect(screen.getByText("Get started")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Hide Get started" }));
    expect(onDismissStartHere).toHaveBeenCalled();
    rerender(<AppHome {...defaultProps} startHereDismissed />);
    expect(screen.queryByText("Get started")).not.toBeInTheDocument();
  });

  it("creates the sample from Get started", async () => {
    const onCreateSampleProject = vi.fn();
    render(<AppHome {...defaultProps} onCreateSampleProject={onCreateSampleProject} />);
    await userEvent.click(screen.getByTestId("sample-kapimart"));
    expect(onCreateSampleProject).toHaveBeenCalledWith("kapimart");
  });

  it("starts and opens projects from small buttons beside the heading", async () => {
    const onNewProject = vi.fn();
    const onOpenProject = vi.fn();
    render(<AppHome {...defaultProps} onNewProject={onNewProject} onOpenProject={onOpenProject} />);
    await userEvent.click(screen.getByRole("button", { name: "New project" }));
    await userEvent.click(screen.getByRole("button", { name: "Open a folder" }));
    expect(onNewProject).toHaveBeenCalled();
    expect(onOpenProject).toHaveBeenCalled();
  });

  // The workspace list replaces the recent-files list: a project is here
  // because kapi has run in it, whichever surface ran.
  describe("the workspace list", () => {
    it("lists what the workspace holds, one row a project, without its key", () => {
      render(<AppHome {...defaultProps} workspace={workspaceOf(SEVERAL_ROWS)} />);
      expect(screen.getByText("Projects")).toBeInTheDocument();
      expect(screen.getAllByTestId("workspace-project")).toHaveLength(4);
      expect(screen.queryByText("prj_kapimart")).not.toBeInTheDocument();
    });

    it("says so when nothing has registered yet", () => {
      render(<AppHome {...defaultProps} />);
      expect(screen.getByText(/Nothing here yet/)).toBeInTheDocument();
    });

    it("opens a project with one checkout straight from its row", async () => {
      const onOpenCheckout = vi.fn();
      render(
        <AppHome
          {...defaultProps}
          workspace={withProjects(project())}
          onOpenCheckout={onOpenCheckout}
        />,
      );
      await userEvent.click(screen.getByRole("button", { name: "Open" }));
      expect(onOpenCheckout).toHaveBeenCalledWith("/fakehome/src/kapimart/kapi.yaml");
    });

    it("collapses several checkouts into one project, with the others in its menu", async () => {
      const onOpenCheckout = vi.fn();
      const worktrees = project({
        checkouts: [
          {
            path: "/fakehome/src/kapimart",
            recipe: "/fakehome/src/kapimart/kapi.yaml",
            missing: false,
          },
          {
            path: "/fakehome/src/kapimart-fix",
            recipe: "/fakehome/src/kapimart-fix/kapi.yaml",
            missing: false,
          },
        ],
      });
      render(
        <AppHome
          {...defaultProps}
          workspace={withProjects(worktrees)}
          onOpenCheckout={onOpenCheckout}
        />,
      );
      expect(screen.getAllByTestId("workspace-project")).toHaveLength(1);
      await userEvent.click(screen.getByRole("button", { name: "More for KapiMart" }));
      await userEvent.click(screen.getByTestId("checkout-open"));
      expect(onOpenCheckout).toHaveBeenCalledWith("/fakehome/src/kapimart-fix/kapi.yaml");
    });

    it("keeps a project whose checkout is gone, and opens it on its context", async () => {
      const onOpenContext = vi.fn();
      const gone = project({
        checkouts: [
          {
            path: "/fakehome/src/kapimart",
            recipe: "/fakehome/src/kapimart/kapi.yaml",
            missing: true,
          },
        ],
      });
      render(
        <AppHome {...defaultProps} workspace={withProjects(gone)} onOpenContext={onOpenContext} />,
      );
      expect(screen.getByTestId("workspace-project")).toHaveTextContent("KapiMart");
      expect(screen.getByTestId("workspace-project")).toHaveTextContent("Folder missing");
      expect(screen.queryByRole("button", { name: "Open" })).not.toBeInTheDocument();
      await userEvent.click(screen.getByRole("button", { name: /Open context/ }));
      expect(onOpenContext).toHaveBeenCalledWith("prj_kapimart");
    });

    it("opens the context of a project with no checkout here", async () => {
      const onOpenContext = vi.fn();
      render(
        <AppHome
          {...defaultProps}
          workspace={withProjects(project({ checkouts: [] }))}
          onOpenContext={onOpenContext}
        />,
      );
      await userEvent.click(screen.getByRole("button", { name: /Open context/ }));
      expect(onOpenContext).toHaveBeenCalledWith("prj_kapimart");
    });

    it("confirms a removal from the row's menu by naming what goes before it goes", async () => {
      const onForgetProject = vi.fn();
      render(
        <AppHome
          {...defaultProps}
          workspace={withProjects(project())}
          onForgetProject={onForgetProject}
        />,
      );
      await userEvent.click(screen.getByRole("button", { name: "More for KapiMart" }));
      await userEvent.click(screen.getByRole("menuitem", { name: "Remove" }));
      expect(onForgetProject).not.toHaveBeenCalled();
      expect(screen.getByText(/Remove KapiMart from your workspace/)).toBeInTheDocument();
      expect(screen.getByText(/its content memory and every decision/)).toBeInTheDocument();
      expect(screen.getByText(/Your files stay exactly where they are/)).toBeInTheDocument();
      expect(screen.getByText("/fakehome/src/kapimart")).toBeInTheDocument();

      await userEvent.click(screen.getByRole("button", { name: /Remove this project/ }));
      expect(onForgetProject).toHaveBeenCalledWith("prj_kapimart");
    });

    it("cancels a removal without touching anything", async () => {
      const onForgetProject = vi.fn();
      render(
        <AppHome
          {...defaultProps}
          workspace={withProjects(project())}
          onForgetProject={onForgetProject}
        />,
      );
      await userEvent.click(screen.getByRole("button", { name: "More for KapiMart" }));
      await userEvent.click(screen.getByRole("menuitem", { name: "Remove" }));
      await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
      expect(onForgetProject).not.toHaveBeenCalled();
    });

    it("reports a workspace it could not read", () => {
      render(
        <AppHome
          {...defaultProps}
          workspace={null}
          workspaceError={new Error("the workspace directory is not writable")}
        />,
      );
      expect(screen.getByText(/could not be read/)).toBeInTheDocument();
    });
  });
});
