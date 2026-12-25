import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { ProjectSettingsPage } from "../components/ProjectSettingsPage";
import { WithKnownLocales } from "./fixtures/knownLocales";

const installedPlugins = [
  {
    name: "okapi",
    id: "okapi:1.47.0",
    version: "2.20.0",
    framework_version: "1.47.0",
    description: "Okapi Framework bridge — 57+ format filters for document processing",
    type: "format",
    formats: ["okf_html", "okf_xml", "okf_xliff", "okf_po", "okf_properties"],
  },
  {
    name: "custom-filter",
    id: "custom-filter:1.0.0",
    version: "1.2.0",
    description: "Custom XML filter for proprietary format",
    type: "format",
    formats: ["custom_xml"],
  },
];

const meta: Meta<typeof ProjectSettingsPage> = {
  title: "Pages/ProjectSettingsPage",
  component: ProjectSettingsPage,
  tags: ["autodocs"],
  decorators: [WithKnownLocales],
  args: {
    onUpdate: fn(),
    installedPlugins,
  },
};

export default meta;
type Story = StoryObj<typeof ProjectSettingsPage>;

export const WithPlugins: Story = {
  args: {
    project: {
      version: "v1",
      name: "Acme App",
      plugins: {
        okapi: { framework_version: "^1.47.0", format_priority: 200 },
      },
      defaults: {
        source_language: "en-US",
        target_languages: ["fr-FR", "de-DE"],
        concurrency: 4,
        parallel_blocks: 16,
        encoding: "UTF-8",
        formats: {
          json: { preset: "i18next", priority: 10 },
          xliff: { preset: "default", config: { preserveWhitespace: true } },
        },
      },
    },
  },
};

export const MissingPlugin: Story = {
  args: {
    project: {
      version: "v1",
      name: "Missing Deps",
      plugins: {
        okapi: { framework_version: "^1.47.0" },
        "unknown-plugin": { version: "^1.0.0" },
      },
      defaults: {
        source_language: "en-US",
        target_languages: ["fr-FR"],
      },
    },
  },
};

export const Minimal: Story = {
  args: {
    project: {
      version: "v1",
      name: "New Project",
      defaults: {
        source_language: "en",
      },
    },
  },
};

export const NoPluginsInstalled: Story = {
  args: {
    installedPlugins: [],
    project: {
      version: "v1",
      name: "Fresh Install",
      defaults: {
        source_language: "en-US",
        target_languages: ["fr-FR"],
      },
    },
  },
};

/** The recipe's governance vocabulary, as the Wails backend serves it. */
const governance = {
  axes: [
    {
      axis: "product",
      declarable: false,
      refusal:
        "kapi.yaml: \"product\" is derived from a collection's channel, not declared: remove it from the point or set the collection's channel instead",
    },
    {
      axis: "channel",
      declarable: false,
      refusal:
        "kapi.yaml: \"channel\" is derived from a collection's channel, not declared: remove it from the point or set the collection's channel instead",
    },
    { axis: "brand", declarable: true, used: "northsea" },
    { axis: "mode", declarable: true, values: ["tutorial", "how-to", "reference", "explanation"] },
  ],
  channels: ["campaign/promo", "support/docs"],
  profiles: ["campaign", "support"],
  voice_profiles: ["northsea", "northsea-support"],
  packs: ["technical-docs", "friendly-dtc"],
};

const governed = {
  version: "v1",
  name: "Northsea",
  defaults: {
    source_language: "en-US",
    target_languages: ["nb-NO", "de-DE"],
    coordinates: { brand: "northsea", mode: "reference" },
    voice: { profile: "northsea" },
    flow: "translate",
    exclude: ["**/vendor/**"],
  },
  flows: { translate: { steps: [] }, review: { steps: [] } },
};

export const Governed: Story = {
  name: "Governed (point, voice, default flow)",
  args: { project: governed, governance },
};

export const GovernedDark: Story = {
  name: "Governed (dark)",
  globals: { theme: "dark" },
  args: { project: governed, governance },
};
