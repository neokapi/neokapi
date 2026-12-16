import type { Meta, StoryObj } from "@storybook/react-vite";
import { PipelineDiagram } from "./PipelineDiagram";
import { StreamDiagram } from "./StreamDiagram";
import { PhaseFlow } from "./PhaseFlow";
import { RedactionDiagram } from "./RedactionDiagram";
import { PlaceGraphDiagram } from "./PlaceGraphDiagram";
import { withDiagramTheme } from "./storyEnv";

/*
  The diagrams exactly as they appear on the docs pages — kept here so the page
  visuals have a home in Storybook and a place to review light/dark before
  publishing. Each story mirrors one diagram on a docs page, one-for-one.
*/
const meta: Meta = {
  title: "Diagrams/Doc examples",
  decorators: [withDiagramTheme],
  parameters: { layout: "fullscreen" },
};
export default meta;

type Story = StoryObj;

// framework/redaction.md
export const Redaction: Story = {
  name: "Redaction — framework/redaction",
  render: () => (
    <RedactionDiagram
      original="Email Sarah Chen the Project Halcyon launch date."
      redact={[{ text: "Sarah Chen", label: "Person" }, "Project Halcyon"]}
      translated="Envoyez à Sarah Chen la date de lancement de Project Halcyon."
    />
  ),
};

// framework/content-preparation.md
export const ContentPreparation: Story = {
  name: "Content-preparation pass — framework/content-preparation",
  render: () => (
    <PipelineDiagram
      channelLabel=""
      stages={[
        { label: "source", role: "io" },
        { label: "settle", sub: "transformers" },
        { label: "segment", sub: "sentence overlay", role: "annotate" },
        { label: "recognize", sub: "terms · entities", role: "annotate" },
        { label: "check", sub: "findings", role: "qa" },
        { label: "translate", sub: "Memory · AI · MT", role: "translate" },
      ]}
    />
  ),
};

// framework/segmentation.md
export const Segmentation: Story = {
  name: "Segmentation overlay — framework/segmentation",
  render: () => (
    <StreamDiagram
      title="segment (overlay only — source runs unchanged)"
      items={[
        { kind: "Block source", detail: '"Dr. Smith arrived. He was late."', role: "block" },
        { kind: "segmentation overlay", role: "meta", note: "anchored to run-index ranges" },
        { kind: "segment", detail: '[0 … 18] · "Dr. Smith arrived."', depth: 1, role: "layer" },
        { kind: "segment", detail: '[19 … 31] · "He was late."', depth: 1, role: "layer" },
      ]}
    />
  ),
};

// react/pipeline.md — "Round-trip in one diagram"
export const ReactRoundTrip: Story = {
  name: "neokapi-i18n round-trip — react/pipeline",
  render: () => (
    <PhaseFlow
      nodes={[
        { label: "src/App.tsx", sub: "<h1>Welcome</h1>" },
        {
          label: "i18n/ Block",
          sub: 'hash "aB3" · source + targets',
          edge: "neokapi-i18n extract (source only)",
          role: "io",
          loop: ["kapi translate --target-lang fr", "then de … (additive, in place)"],
        },
        {
          label: "public/translations/{locale}.json",
          sub: '{ "aB3": "Bienvenue" }',
          edge: "compile",
          role: "translate",
        },
        {
          label: "dist/translations/{locale}/",
          sub: "index.json + lazy chunks",
          edge: "neokapi-i18n split (optional)",
        },
        {
          label: 'Your app renders "Bienvenue"',
          edge: "loadTranslations / loadTranslationChunk",
          role: "io",
        },
      ]}
    />
  ),
};

// contribute/architecture/foundations/framework-and-modules.md
export const ModuleDependencies: Story = {
  name: "Module dependency layering — framework and modules",
  render: () => (
    <PipelineDiagram
      channelLabel=""
      caption="Each module depends only on those to its left; CI enforces the boundaries."
      stages={[
        { label: "framework", sub: "core/ · no platform deps", role: "io" },
        { label: "cli", sub: "shared CLI base" },
        {
          lanes: [{ label: "kapi" }, { label: "kapi-desktop" }],
          parallelLabel: "depend on framework + cli",
        },
      ]}
    />
  ),
};

// contribute/architecture/context/places.md and kapi/places.mdx
export const Places: Story = {
  name: "Place graph — places, kapi/places",
  render: () => (
    <PlaceGraphDiagram
      chain={[
        { id: "world", name: "World", type: "world" },
        { id: "europe", name: "Europe", type: "region" },
        { id: "northern-europe", name: "Northern Europe", type: "region" },
        { id: "no", name: "Norway", type: "country" },
        { id: "no-03", name: "Oslo", type: "subdivision" },
        { id: "oslo", name: "Oslo", type: "locality", declared: true },
        { id: "grunerlokka", name: "Grünerløkka", type: "neighbourhood", declared: true },
      ]}
      siblings={{
        no: [
          { id: "se", name: "Sweden", type: "country" },
          { id: "dk", name: "Denmark", type: "country" },
          { id: "fi", name: "Finland", type: "country" },
          { id: "is", name: "Iceland", type: "country" },
        ],
        "no-03": [{ id: "no-32", name: "Akershus", type: "subdivision" }],
      }}
      madeOf={[
        {
          id: "nordics",
          name: "Nordics",
          type: "territory",
          of: ["no", "se", "dk", "fi", "is"],
          declared: true,
        },
        {
          id: "greater-oslo",
          name: "Greater Oslo",
          type: "metro",
          of: ["no-03", "no-32"],
          declared: true,
        },
      ]}
    />
  ),
};
