import { useState } from "react";
import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { TooltipProvider } from "@neokapi/ui-primitives";
import { AppShell, type AppShellProps } from "../../components/AppShell";
import { ProjectPicker } from "../../components/ProjectPicker";
import { placeItem, type Place } from "../../components/places";
import { ThemeProvider } from "../../context/ThemeContext";
import type { Workspace } from "../../types/api";

const workspaces: Workspace[] = [
  {
    id: "ws-1",
    name: "Fernwell",
    slug: "fernwell",
    description: "",
    logo_url: "",
    type: "personal",
    role: "owner",
  },
  {
    id: "ws-2",
    name: "Acme Corp",
    slug: "acme",
    description: "",
    logo_url: "",
    type: "team",
    role: "editor",
  },
];

const projects = [
  { id: "p-1", name: "Marketing website" },
  { id: "p-2", name: "Help centre" },
  { id: "p-3", name: "Mobile app" },
];

interface ShellArgs extends Pick<AppShellProps, "counts" | "breadcrumbs"> {
  place?: Place;
  tab?: string;
  projects: { id: string; name: string }[];
  picked?: string;
}

/** The shell with its own state, so the places, tabs and picker answer. */
function Shell({ place, tab, projects: offered, picked, ...props }: ShellArgs) {
  const [at, setAt] = useState<{ place?: Place; tab?: string }>({ place, tab });
  const [projectId, setProjectId] = useState(picked);
  const item = at.place && placeItem(at.place);
  return (
    <AppShell
      workspaces={workspaces}
      activeWorkspace={workspaces[0]}
      onSelectWorkspace={fn()}
      onCreateWorkspace={fn()}
      place={at.place}
      tab={at.tab}
      onOpen={(to, page) =>
        setAt({ place: to, tab: page ?? (placeItem(to).tabs[0]?.id || "general") })
      }
      projectName={offered.find((p) => p.id === projectId)?.name}
      pickerSlot={<ProjectPicker projects={offered} projectId={projectId} onPick={setProjectId} />}
      {...props}
    >
      <p className="p-6 text-sm text-muted-foreground">
        {item ? `${item.label}, ${at.tab}` : "The account page"}
      </p>
    </AppShell>
  );
}

const meta: Meta<typeof Shell> = {
  title: "Components/AppShell",
  component: Shell,
  args: { projects },
  decorators: [
    (Story) => (
      <ThemeProvider>
        <TooltipProvider>
          <div style={{ width: "100vw", height: "100vh", overflow: "hidden" }}>
            <Story />
          </div>
        </TooltipProvider>
      </ThemeProvider>
    ),
  ],
  parameters: { layout: "fullscreen" },
};

export default meta;
type Story = StoryObj<typeof Shell>;

/** A new workspace: no project to pick, nothing waiting. */
export const NoProjects: Story = { args: { place: "home", tab: "overview", projects: [] } };

/** Every project, with work waiting behind two tabs. */
export const AllProjects: Story = {
  args: {
    place: "review",
    tab: "translations",
    counts: { "review/suggestions": 4, "review/changes": 128 },
  },
};

/** A page that shows every project's rows while one project is picked. */
export const SharedPage: Story = { args: { place: "context", tab: "terms", picked: "p-2" } };

/** A document: the trail leads back to the tab it was opened from. */
export const Document: Story = {
  args: {
    place: "content",
    tab: "documents",
    picked: "p-1",
    breadcrumbs: [
      { label: "Documents", onClick: fn() },
      { label: "guides/getting-started/installing-the-command-line.md" },
    ],
  },
};

/** The workspace's settings, and the picked project's under its name. */
export const Settings: Story = {
  args: { place: "settings", tab: "automations", picked: "p-3" },
};

/** Many projects, one with a name longer than the picker. */
export const ManyProjects: Story = {
  args: {
    place: "content",
    tab: "documents",
    picked: "p-long",
    projects: [
      { id: "p-long", name: "Customer onboarding emails and in-app messages, all regions" },
      ...Array.from({ length: 40 }, (_, i) => ({ id: `n-${i}`, name: `Project ${i + 1}` })),
    ],
  },
};
