import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { AppHome } from "../components/AppHome";
import { documentConflict } from "./fixtures/keptConflicts";
import { EMPTY_FEED } from "./fixtures/contextFeed";
import { HOME_FEED } from "./fixtures/home";
import {
  LOCATION,
  NEWER_ROW,
  ONE_PROJECT_ROWS,
  SEVERAL_ROWS,
  WORKSPACE_RULES,
  workspaceOf,
} from "./fixtures/standings";
import type { WorkspaceHome } from "../types/api";

function workspace(projects: WorkspaceHome["projects"]): WorkspaceHome {
  return { location: LOCATION, read_only: false, projects };
}

const meta: Meta<typeof AppHome> = {
  title: "Components/AppHome",
  component: AppHome,
  tags: ["autodocs"],
  args: {
    workspaceRules: [],
    feed: HOME_FEED,
    startHereDismissed: false,
    hasOpenProject: false,
    onDismissStartHere: fn(),
    onOpenReview: fn(),
    onOpenActivity: fn(),
    onOpenCheckout: fn(),
    onOpenContext: fn(),
    onForgetProject: fn(),
    onNewProject: fn(),
    onOpenProject: fn(),
    onCreateSampleProject: fn(),
  },
  parameters: {
    layout: "fullscreen",
  },
};

export default meta;
type Story = StoryObj<typeof AppHome>;

const dark = { theme: "dark" };

/** The first run: no project yet, so Get started carries the page. */
export const FirstRun: Story = {
  args: { workspace: workspace([]) },
};
export const FirstRunDark: Story = { args: FirstRun.args, globals: dark };

/** One project with four suggestions, what changed in it, and Get started last. */
export const OneProject: Story = {
  args: {
    workspace: workspaceOf(ONE_PROJECT_ROWS),
    hasOpenProject: true,
  },
};
export const OneProjectDark: Story = { args: OneProject.args, globals: dark };

/**
 * Several projects: a row for each one something waits in, with the number its
 * Review shows. Nothing waits in Field Guide, so it stands in the list alone.
 */
export const SeveralProjects: Story = {
  args: {
    workspace: workspaceOf(SEVERAL_ROWS),
    startHereDismissed: true,
  },
};
export const SeveralProjectsDark: Story = { args: SeveralProjects.args, globals: dark };

/** A newer version of kapi wrote the data of one project. The others are listed as ever. */
export const ProjectMadeByNewerKapi: Story = {
  args: {
    workspace: workspaceOf([...ONE_PROJECT_ROWS, NEWER_ROW]),
    startHereDismissed: true,
  },
};

/** Projects in which nothing waits and nothing has changed. */
export const NothingWaits: Story = {
  args: {
    workspace: workspaceOf(SEVERAL_ROWS.filter((p) => p.name === "Field Guide")),
    feed: EMPTY_FEED,
    startHereDismissed: true,
  },
};

/** Two rules hold in every project: one kept in a review, one merged. */
export const WithWorkspaceRules: Story = {
  args: {
    workspace: workspaceOf(SEVERAL_ROWS),
    workspaceRules: WORKSPACE_RULES,
    startHereDismissed: true,
  },
};
export const WithWorkspaceRulesDark: Story = { args: WithWorkspaceRules.args, globals: dark };

/** A workspace directory that refuses writes: readable, and nothing new joins. */
export const ReadOnlyWorkspace: Story = {
  args: {
    startHereDismissed: true,
    workspace: workspaceOf(ONE_PROJECT_ROWS, true),
  },
};
export const ReadOnlyWorkspaceDark: Story = { args: ReadOnlyWorkspace.args, globals: dark };

/**
 * Long names: a project name, a voice profile and a workspace directory that
 * each run past their column truncate in place, with the whole value in the
 * tooltip.
 */
export const LongContent: Story = {
  args: {
    startHereDismissed: true,
    workspace: {
      location: "/fakehome/Library/Application Support/kapi/workspaces/acme-documentation-team",
      read_only: false,
      projects: [
        {
          ...SEVERAL_ROWS[0],
          name: "Acme Help Center and Developer Documentation Portal (2027 edition)",
          voice: "acme-developer-documentation-voice",
          context_files: {
            files: ["kapi/terms.yaml"],
            command: "kapi store import",
            message:
              "this project has context files (kapi/terms.yaml) that are not imported into its store yet. Nothing in them applies until `kapi store import` imports them",
          },
        },
        ...SEVERAL_ROWS.slice(1),
      ],
    },
  },
};

/**
 * A .kpz outside every project was replaced on disk while it held an edit:
 * its other version waits on the home to be rebased or discarded.
 */
export const WithDocumentConflict: Story = {
  args: {
    workspace: workspaceOf(ONE_PROJECT_ROWS),
    startHereDismissed: true,
    documentConflicts: [
      {
        ...documentConflict,
        doc: "/fakehome/handoff/loose.kpz!messages.json",
      },
    ],
  },
};

/**
 * Two worktrees of one repository are one project with two places to open it
 * from; a checkout that went away is shown as missing rather than dropped; and
 * a project only ever opened on another machine still opens, on its context.
 */
export const CheckoutsAndLosses: Story = {
  args: {
    startHereDismissed: true,
    workspace: workspace([
      {
        key: "prj_kapimart",
        name: "KapiMart",
        last_active: "2026-09-21T08:05:00Z",
        checkouts: [
          {
            path: "/fakehome/src/kapimart",
            recipe: "/fakehome/src/kapimart/kapi.yaml",
            missing: false,
          },
          {
            path: "/fakehome/src/kapimart-release",
            recipe: "/fakehome/src/kapimart-release/kapi.yaml",
            missing: false,
          },
        ],
      },
      {
        key: "prj_movedaway",
        name: "Old Handbook",
        last_active: "2026-08-02T11:00:00Z",
        checkouts: [
          {
            path: "/fakehome/projects/handbook",
            recipe: "/fakehome/projects/handbook/kapi.yaml",
            missing: true,
          },
        ],
      },
      {
        key: "prj_elsewhere",
        name: "Field Guide",
        last_active: "2026-09-10T16:45:00Z",
        checkouts: [],
      },
    ]),
  },
};

/** The workspace could not be opened at all. */
export const WorkspaceUnreadable: Story = {
  args: {
    startHereDismissed: true,
    workspace: null,
    workspaceError: new Error("workspace: /fakehome/Dropbox/kapi is inside a synchronized folder"),
  },
};
