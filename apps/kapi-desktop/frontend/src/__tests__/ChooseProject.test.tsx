import { describe, expect, it, vi } from "vite-plus/test";
import userEvent from "@testing-library/user-event";
import { render, screen } from "./testUtils";
import { ChooseProject } from "../components/ChooseProject";
import type { WorkspaceHome, WorkspaceProject } from "../types/api";

const project = (key: string, name: string): WorkspaceProject => ({
  key,
  name,
  last_active: "2026-10-01T10:00:00Z",
  checkouts: [
    { path: `/fakehome/src/${name}`, recipe: `/fakehome/src/${name}/kapi.yaml`, missing: false },
  ],
});
const workspaceOf = (...projects: WorkspaceProject[]): WorkspaceHome => ({
  location: "/fakehome/.local/share/kapi/workspaces/default",
  read_only: false,
  projects,
});

describe("a place with no project picked", () => {
  it("says in words that a project comes first, and opens the one chosen", async () => {
    const onChoose = vi.fn();
    const northsea = project("prj_northsea", "northsea");
    render(
      <ChooseProject
        place="content"
        workspace={workspaceOf(project("prj_compass", "compass"), northsea)}
        onChoose={onChoose}
        onOpenFolder={vi.fn()}
      />,
    );
    expect(screen.getByRole("heading", { name: "Content" })).toBeInTheDocument();
    expect(
      screen.getByText("Open a project first. This page is about one project at a time."),
    ).toBeInTheDocument();
    await userEvent.click(screen.getByText("northsea"));
    expect(onChoose).toHaveBeenCalledWith(northsea);
  });

  it("offers a folder while there is no project to choose", async () => {
    const onOpenFolder = vi.fn();
    render(
      <ChooseProject
        place="review"
        workspace={workspaceOf()}
        onChoose={vi.fn()}
        onOpenFolder={onOpenFolder}
      />,
    );
    expect(screen.getByText("No projects yet")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Open a folder" }));
    expect(onOpenFolder).toHaveBeenCalledOnce();
  });
});
