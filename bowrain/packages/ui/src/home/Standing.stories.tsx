import type { Meta, StoryObj } from "@storybook/react-vite";
import type { LocaleTranslationStats } from "../types/api";
import { LanguageStanding, ProjectStanding, ProjectStandings } from "./Standing";

const language = (
  locale: string,
  over: Partial<LocaleTranslationStats> = {},
): LocaleTranslationStats => ({
  locale,
  total_blocks: 1240,
  translated_blocks: 1240,
  approved_blocks: 1240,
  total_words: 9800,
  translated_words: 9800,
  percentage: 100,
  ship_state: "established",
  ...over,
});

const languages = [
  language("nb"),
  language("de", { approved_blocks: 810, failing_checks: 14, ship_state: "pending" }),
  language("ja", { translated_blocks: 600, approved_blocks: 0, ship_state: "pending" }),
];

const meta: Meta<typeof LanguageStanding> = {
  title: "Pages/Home/Standing",
  component: LanguageStanding,
  tags: ["autodocs"],
  decorators: [
    (Story) => (
      <div className="max-w-84">
        <Story />
      </div>
    ),
  ],
  args: { languages, link: (_, props) => <a href="#language" {...props} /> },
};

export default meta;
type Story = StoryObj<typeof LanguageStanding>;

/** The languages of a project. */
export const Languages: Story = {};

export const OneLanguage: Story = { args: { languages: languages.slice(0, 1) } };

/** The line under the languages says how the drafting goes. */
export const WithDrafting: Story = {
  args: { children: <span className="text-muted-foreground">640 blocks to draft</span> },
};

/** The projects of a workspace: a name that needs room, and one without languages. */
export const Projects: Story = {
  render: () => (
    <ProjectStandings>
      {[
        { name: "Website", stats: languages },
        {
          name: "The handbook of the field service team in the Nordic countries",
          stats: languages,
        },
        { name: "Release notes", stats: [] },
      ].map(({ name, stats }) => (
        <ProjectStanding
          key={name}
          name={name}
          languages={stats.length}
          stats={stats}
          link={(props) => <a href="#project" {...props} />}
        />
      ))}
    </ProjectStandings>
  ),
};
