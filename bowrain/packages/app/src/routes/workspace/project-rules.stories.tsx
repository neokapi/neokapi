import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { ASSIGNED_VIEW, DECIDE_IDS } from "@neokapi/project-screens/fixtures";
import { SuggestionsPage } from "./project-rules";
import { fixtureScreensPort } from "./project-screens-fixture-port";
import { permittedPort } from "./project-screens-port";

/** Review, Suggestions: the questions about one project, over the Fernwell fixtures. */
const meta: Meta<typeof SuggestionsPage> = {
  title: "Bowrain/Review/Suggestions",
  component: SuggestionsPage,
  args: { navigate: fn(), port: fixtureScreensPort() },
  parameters: { layout: "fullscreen" },
};
export default meta;
type Story = StoryObj<typeof SuggestionsPage>;

/** A member who governs rules. */
export const Member: Story = {};

/** Opened on one question from a row of the project's Home. */
export const OnARow: Story = { args: { row: `suggested:${DECIDE_IDS.quickcast}` } };

/** A member who governs no rule: Decide draws no answer. */
export const WithoutPermission: Story = {
  args: { port: permittedPort(fixtureScreensPort(), (p) => p === "view_content") },
};

/** The team queue: who holds each question, the picker of the members, and Assigned to me. */
export const Assigned: Story = {
  args: { port: fixtureScreensPort({ decideView: async () => ASSIGNED_VIEW }) },
};

/** Opened on the questions assigned to the member. */
export const AssignedToMe: Story = {
  args: { ...Assigned.args, assignedToMe: true },
};
