import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MAP_PENDING, DECIDE_VIEW, EMPTY_DECIDE_VIEW } from "@neokapi/project-screens/fixtures";
import { ChooseProject } from "../components/ChooseProject";
import { DocumentsPage } from "../components/DocumentsPage";
import { PlaceFrame } from "../components/PlaceFrame";
import { SuggestionsPage } from "../components/SuggestionsPage";
import { qk } from "../lib/queryKeys";
import { CONTEXT_DIGEST } from "./fixtures/contextDigest";
import { SEVERAL_ROWS, workspaceOf } from "./fixtures/standings";
import type { RulesDecideView } from "../types/api";

const TAB = "tab-fernwell";

/** The pages read through react-query, so a story answers from a seeded cache. */
function seeded(decide: RulesDecideView = DECIDE_VIEW) {
  return function Seeded(Story: React.ComponentType) {
    const client = new QueryClient({
      defaultOptions: {
        queries: { retry: false, refetchOnWindowFocus: false, staleTime: Infinity },
      },
    });
    client.setQueryData(qk.projectContextDigest(TAB, ""), CONTEXT_DIGEST);
    client.setQueryData(qk.projectContextDigest(TAB, CONTEXT_DIGEST.since ?? ""), CONTEXT_DIGEST);
    client.setQueryData(qk.rulesDecide(TAB), decide);
    return (
      <QueryClientProvider client={client}>
        <div className="h-[56rem]">
          <Story />
        </div>
      </QueryClientProvider>
    );
  };
}

/** A page in the frame of its place: the row of tabs, and the page's command at its end. */
const meta: Meta<typeof PlaceFrame> = {
  title: "Pages/PlaceFrame",
  component: PlaceFrame,
  tags: ["autodocs"],
  args: { facts: { languages: true, contextOnly: false }, onNavigate: fn() },
  decorators: [seeded()],
  parameters: { layout: "fullscreen" },
};

export default meta;
type Story = StoryObj<typeof PlaceFrame>;

/** Content → Documents: the files, those with the most findings first. */
export const Documents: Story = {
  args: {
    place: "content",
    page: "documents",
    children: (
      <DocumentsPage tabID={TAB} summary={MAP_PENDING} onNavigate={fn()} onOpenDocument={fn()} />
    ),
  },
};

/** Review → Suggestions: one question per suggestion. */
export const Suggestions: Story = {
  args: {
    place: "review",
    page: "suggestions",
    children: <SuggestionsPage tabID={TAB} onNavigate={fn()} />,
  },
};

/** Nothing waits for a decision. */
export const NothingToReview: Story = { ...Suggestions, decorators: [seeded(EMPTY_DECIDE_VIEW)] };

/** A project with no folder here: the suggestions are read, without answers. */
export const SuggestionsWithNoFolder: Story = {
  args: {
    place: "review",
    page: "suggestions",
    facts: { languages: false, contextOnly: true },
    children: <SuggestionsPage tabID={TAB} contextOnly onNavigate={fn()} />,
  },
};

/** "All projects" picked on a place that is about one. */
export const AsksForAProject: Story = {
  args: {
    place: "content",
    facts: null,
    children: (
      <ChooseProject
        place="content"
        workspace={workspaceOf(SEVERAL_ROWS)}
        onChoose={fn()}
        onOpenFolder={fn()}
      />
    ),
  },
};
