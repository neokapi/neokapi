import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import type { Decorator } from "@storybook/react";
import { ComplianceView } from "./ComplianceView";
import { voiceHubOverrides } from "../../stories/voiceHubFixtures";
import { createProvidersDecorator } from "../../stories/decorators";
import type { ApiAdapter } from "../../api/adapter";
import type { ScoreTrend, VoiceSummary } from "../../voice/types";

// Compliance is project-scoped and not part of the shared context fixtures, so the
// stories layer a couple of projects with checked translations on top.
const projects = [
  { id: "p-web", name: "Marketing Website" },
  { id: "p-app", name: "Mobile App" },
];

const dimensions: VoiceSummary["dimensions"] = [
  { dimension: "tone", score: 88, penalty: 4, issues: 1 },
  { dimension: "style", score: 79, penalty: 9, issues: 3 },
  { dimension: "vocabulary", score: 72, penalty: 14, issues: 5 },
  { dimension: "clarity", score: 84, penalty: 6, issues: 2 },
  { dimension: "compliance", score: 81, penalty: 8, issues: 2 },
];

const summary: VoiceSummary = {
  stream: "main",
  overall: 82,
  texts: 1240,
  waiting: 0,
  dimensions,
  languages: [
    { locale: "de", profile_id: "vp-1", overall: 84, texts: 700, waiting: 0, issues: 41 },
    { locale: "nb", profile_id: "vp-1", overall: 80, texts: 540, waiting: 0, issues: 58 },
  ],
};

// Days nothing changed on have no point.
const trends: ScoreTrend[] = [1, 2, 3, 6, 7, 8, 9, 13].map((day, i) => ({
  date: `2026-06-${String(day).padStart(2, "0")}`,
  avg_score: 74 + Math.round(Math.sin(i / 1.6) * 6) + i,
  count: 1100 + 20 * i,
  waiting: 0,
}));

const profiles = [
  { id: "vp-1", name: "Core voice" },
  { id: "vp-2", name: "Support voice" },
];

const rollup = {
  projects: [
    {
      project_id: "p-web",
      project_name: "Marketing Website",
      profile_id: "vp-1",
      profile_name: "Core voice",
      overall: 78,
      dimensions,
      trend: "down" as const,
      drift: {
        drifted: true,
        recent_avg: 76.4,
        baseline_avg: 83.1,
        drop: 6.7,
        recent_days: 7,
        recent_count: 14,
        reason: "vocabulary slips on the new landing pages",
      },
      scored_blocks: 14,
      last_scored_at: "2026-06-13T10:00:00Z",
    },
    {
      project_id: "p-app",
      project_name: "Mobile App",
      profile_id: "vp-2",
      profile_name: "Support voice",
      overall: 91,
      dimensions,
      trend: "up" as const,
      scored_blocks: 6,
      last_scored_at: "2026-06-12T09:00:00Z",
    },
    {
      project_id: "p-docs",
      project_name: "Docs Portal",
      overall: null,
      trend: "" as const,
      scored_blocks: 0,
      last_scored_at: null,
    },
  ],
  total: 3,
  limit: 50,
  offset: 0,
};

const complianceOverrides: Partial<ApiAdapter> = {
  listProjects: async () => projects as never,
  getVoiceSummary: async () => summary,
  getVoiceTrends: async () => trends,
  getVoiceDrift: async () => ({
    drifted: true,
    recent_avg: 76.4,
    baseline_avg: 83.1,
    drop: 6.7,
    recent_days: 7,
    recent_count: 14,
    reason: "vocabulary slips on the new landing pages",
  }),
  getVoiceRollup: async () => rollup as never,
  listVoiceProfiles: async () => profiles as never,
};

const populated: Decorator = createProvidersDecorator(undefined, {
  ...voiceHubOverrides,
  ...complianceOverrides,
});

const emptyOverrides: Partial<ApiAdapter> = {
  ...voiceHubOverrides,
  listProjects: async () => [],
  listVoiceProfiles: async () => [],
};

const empty: Decorator = createProvidersDecorator(undefined, emptyOverrides);

const meta: Meta<typeof ComplianceView> = {
  title: "Context/Compliance",
  component: ComplianceView,
  tags: ["autodocs"],
  parameters: { layout: "fullscreen" },
  args: {
    onOpenProject: fn(),
  },
  decorators: [
    (Story) => (
      <div style={{ padding: 24 }}>
        <Story />
      </div>
    ),
  ],
};

export default meta;
type Story = StoryObj<typeof ComplianceView>;

/** The projects with their latest score, then one project's score over time. */
export const Default: Story = {
  decorators: [populated],
  globals: { theme: "light" },
};

export const DefaultDark: Story = {
  decorators: [populated],
  globals: { theme: "dark" },
};

/** Long names of projects and voices truncate on their rows. */
export const LongContent: Story = {
  decorators: [
    createProvidersDecorator(undefined, {
      ...voiceHubOverrides,
      ...complianceOverrides,
      getVoiceRollup: async () =>
        ({
          ...rollup,
          projects: rollup.projects.map((p) => ({
            ...p,
            project_name: `${p.project_name} for the northern European storefronts and their help centre`,
            profile_name: p.profile_name && `${p.profile_name} for customer support and sales`,
          })),
        }) as never,
      listVoiceProfiles: async () =>
        profiles.map((p) => ({
          ...p,
          name: `${p.name} for every customer-facing channel`,
        })) as never,
    }),
  ],
  globals: { theme: "light" },
};

/** A pass is under way: part of the translations wait for a score, and the day it runs on has no point. */
export const ScoresUnderWay: Story = {
  decorators: [
    createProvidersDecorator(undefined, {
      ...voiceHubOverrides,
      ...complianceOverrides,
      getVoiceSummary: async () => ({ ...summary, overall: 79, texts: 310, waiting: 930 }),
      getVoiceTrends: async () => [
        ...trends,
        { date: "2026-06-14", avg_score: 41, count: 310, waiting: 930 },
      ],
    }),
  ],
  globals: { theme: "light" },
};

/** The first day of a trend is one dot. */
export const FirstDay: Story = {
  decorators: [
    createProvidersDecorator(undefined, {
      ...voiceHubOverrides,
      ...complianceOverrides,
      getVoiceSummary: async () => summary,
      getVoiceTrends: async () => trends.slice(-1),
      getVoiceDrift: async () => ({
        drifted: false,
        recent_avg: 82,
        baseline_avg: 82,
        drop: 0,
        recent_days: 7,
        recent_count: 1240,
      }),
    }),
  ],
  globals: { theme: "light" },
};

/** No voice applies to the project: no score, and nothing drawn as 0. */
export const NoScores: Story = {
  decorators: [
    createProvidersDecorator(undefined, {
      ...voiceHubOverrides,
      ...complianceOverrides,
      getVoiceSummary: async () => ({
        stream: "main",
        overall: null,
        texts: 0,
        waiting: 0,
        languages: [],
      }),
      getVoiceTrends: async () => [],
    }),
  ],
  globals: { theme: "light" },
};

/** A workspace with nothing in it yet. */
export const Empty: Story = {
  decorators: [empty],
  globals: { theme: "light" },
};
