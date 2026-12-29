import type { Meta, StoryObj } from "@storybook/react-vite";
import { AppPage, drawPage } from "../../stories/AppPage";
import { SAMPLE_PLAN } from "../../stories/sample-workspace";

const meta: Meta<typeof AppPage> = {
  title: "Pages/Review",
  component: AppPage,
  render: drawPage,
  parameters: { layout: "fullscreen" },
};
export default meta;
type Story = StoryObj<typeof AppPage>;

/** Everything that waits in one project. */
export const OneProject: Story = { args: { path: "/acme/review?project=help" } };

/** What waits in every project. */
export const EveryProject: Story = { args: { path: "/acme/review" } };

/** The review plan beside the queue, with the terms as the next step. */
export const Plan: Story = {
  args: { path: "/acme/review?project=help", press: "Review plan" },
};

/** The plan of a project that was just connected. */
export const PlanAtTheStart: Story = {
  args: {
    path: "/acme/review?project=help",
    press: "Review plan",
    api: {
      getReviewPlan: async () => ({
        ...SAMPLE_PLAN,
        next: "coordinates",
        held: undefined,
        coordinates: { ...SAMPLE_PLAN.coordinates, confirmed: false },
        context: { waiting: 0, concepts: 0 },
        exceptions: {},
        languages: [],
        policy: { settle: "first_pass" },
        steps: SAMPLE_PLAN.steps?.map((s) => ({
          ...s,
          state: s.level === "coordinates" ? "open" : "not_started",
          done: false,
          count: 0,
          mine: 0,
          progress: 0,
        })),
      }),
    },
  },
};

/** A plan with nothing left to do. */
export const PlanDone: Story = {
  args: {
    path: "/acme/review?project=help",
    press: "Review plan",
    api: {
      getReviewPlan: async () => ({
        ...SAMPLE_PLAN,
        next: "",
        held: undefined,
        context: { waiting: 0, concepts: 75 },
        exceptions: { source_findings: 0 },
        languages: [],
        policy: { settle: "policy" },
        steps: undefined,
      }),
    },
  },
};
