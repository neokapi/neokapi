// A lab scenario loads a flow, an input sample and any project presets.
// The editor replays the trace on the nodes that ran the flow.

import type { FlowSpec } from "@neokapi/flow-editor";

/** Advancing to a lesson step focuses its node or endpoint in the editor. */
export interface LessonStep {
  /** What to look for in this step and why. */
  prose: string;
  /**
   * Editor focus applied when the step activates: a node id (`tool-<i>`,
   * `endpoint-source`, `endpoint-sink`) or null to clear the selection.
   * Omitted = leave the current selection alone.
   */
  select?: string | null;
  /**
   * Panel for the focused node (default "inspect"). "highlight" rings + pans
   * the node and closes the previous panel. Click the node to see its panel.
   */
  mode?: "inspect" | "configure" | "highlight";
  /** This step's primary action is running the flow (the card offers Run). */
  run?: boolean;
  /** Open (true) or close (false) the recipe view when the step activates. */
  recipe?: boolean;
}

export interface LabScenario {
  id: string;
  label: string;
  /** One-line teaching goal shown under the picker. */
  description: string;
  /** The flow loaded into the editor. */
  steps: FlowSpec["steps"];
  /**
   * Project-level tool presets (defaults.tools in the generated recipe). The
   * engine uses these for keys a step leaves unset.
   */
  presets?: Record<string, Record<string, unknown>>;
  /** Sample file to preselect (id from SAMPLES). */
  sampleId?: string;
  /**
   * Guided walkthrough: ordered steps that drive the workspace (focus a node,
   * open a panel, run the flow). Scenarios without one are free play.
   */
  walkthrough?: LessonStep[];
}

export const LAB_SCENARIOS: LabScenario[] = [
  {
    id: "redaction",
    label: "Redaction",
    description:
      "Protect sensitive content before it reaches a model: redact replaces matched spans with placeholders and vaults the originals (watch the redaction.secret annotation appear), translate works on the protected text, and unredact restores the originals into the translation.",
    steps: [{ tool: "redact" }, { tool: "translate" }, { tool: "qa" }, { tool: "unredact" }],
    // Leave the step unconfigured so the panel shows the inherited rules.
    presets: {
      redact: {
        detectors: ["rules"],
        rules: [
          { term: "Acme Corp", category: "org" },
          { term: "Jane Doe", category: "person" },
        ],
      },
    },
    sampleId: "support-reply",
    walkthrough: [
      {
        prose:
          "The redact step is bare, yet it knows what to redact: the rules live at PROJECT level (defaults.tools in kapi.yaml), and every flow in the project inherits them. The config panel shows the inherited preset.",
        select: "tool-0",
        mode: "configure",
      },
      {
        prose:
          "redact is a recoverable transformer: it rewrites the source (placeholders in, originals vaulted) and the placement check keeps it ahead of any step that sends content off-machine. Run the flow.",
        run: true,
        select: null,
      },
      {
        prose:
          "What redact did: each block's after-text carries placeholders, and a redaction.secret annotation records what was vaulted. The model downstream only ever sees the placeholders.",
        select: "tool-0",
        mode: "inspect",
      },
      {
        prose:
          "unredact restores the vaulted originals into the translated target, so the names are back, in the right places, in the translation.",
        select: "tool-3",
        mode: "inspect",
      },
      {
        prose:
          "And the written file: the Sink shows the output with its Native lines diffed against the input: structure intact, block text translated, secrets restored.",
        select: "endpoint-sink",
      },
    ],
  },
  {
    id: "redaction-ner",
    label: "Redaction (on-device NER)",
    description:
      "Entity-driven redaction with nothing leaving your browser: a GLiNER model (ONNX, run by onnxruntime-web) detects people, organizations and locations on-device, redact replaces them using the entity overlay, and unredact restores the originals after translation. Because the detector is local, the placement check has no remote egress to object to, and the first run downloads the model (~175 MB) once.",
    steps: [
      { tool: "entity-extract", config: { engine: "ner" } },
      {
        tool: "redact",
        config: { detectors: ["entities"], entityTypes: ["person", "org", "location"] },
      },
      { tool: "translate" },
      { tool: "unredact" },
    ],
    sampleId: "support-reply",
    walkthrough: [
      {
        prose:
          "Same protection, but entity-driven and fully on-device: entity-extract runs a GLiNER model in your browser (engine: ner), so nothing leaves the page, so the placement check has no remote egress to object to.",
        select: "tool-0",
        mode: "configure",
      },
      {
        prose:
          "Run it. The first run downloads the model (~175 MB, cached by the browser). Watch the progress bar under the canvas.",
        run: true,
        select: null,
      },
      {
        prose:
          "The extractor attached an entity overlay: the people, organizations and locations it found, with confidence scores.",
        select: "tool-0",
        mode: "inspect",
      },
      {
        prose:
          "redact consumed those entity spans and replaced them with placeholders; after translation, unredact restores the originals.",
        select: "tool-1",
        mode: "inspect",
      },
    ],
  },
  {
    id: "segmentation",
    label: "Segmentation",
    description:
      "Sentence segmentation is a stand-off overlay, not a structural split: the segmentation step attaches sentence spans over the source (open the run inspector to see them), and later steps work per segment without the text ever being cut apart.",
    steps: [{ tool: "segmentation" }, { tool: "translate" }, { tool: "qa" }],
    sampleId: "support-reply",
    walkthrough: [
      {
        prose:
          "Start at the Source: the reader hands the first tool whole blocks, one run of text each, no sentence boundaries yet.",
        select: "endpoint-source",
      },
      { prose: "Run the flow.", run: true, select: null },
      {
        prose:
          "Open the segmentation step: each block now carries sentence spans, a stand-off overlay anchored to the runs. The text itself was never cut apart.",
        select: "tool-0",
        mode: "inspect",
      },
      {
        prose:
          "Later steps work per segment: translate wrote the target sentence by sentence, guided by those spans.",
        select: "tool-1",
        mode: "inspect",
      },
    ],
  },
  {
    id: "annotations",
    label: "Content model & annotations",
    description:
      "Tools communicate through stand-off state on the block: segmentation adds sentence spans, term-check and qa attach findings, translate writes the target. Step through the run and click each node to watch the block accumulate overlays and annotations.",
    steps: [
      { tool: "segmentation" },
      { tool: "translate" },
      { tool: "term-check" },
      { tool: "qa" },
    ],
    sampleId: "support-reply",
    walkthrough: [
      {
        prose:
          "Start at the Source: the reader turns the file into the content model: Layers and Groups containing Blocks whose text is a sequence of Runs. Inspect the tree; it is what the first tool receives.",
        select: "endpoint-source",
      },
      {
        prose:
          "Run the flow, then watch one block accumulate stand-off state as it passes each step. Compare source, targets, overlays, and annotations separately to see each tool’s effect.",
        run: true,
        select: null,
      },
      {
        prose: "segmentation attached sentence spans over the source runs.",
        select: "tool-0",
        mode: "inspect",
      },
      {
        prose: "translate wrote the fr target, a first-class, locale-keyed record on the block.",
        select: "tool-1",
        mode: "inspect",
      },
      {
        prose:
          "term-check and qa attach findings without touching text or target. Open each and read the +overlay / +annotation delta chips.",
        // The prose invites the learner to open the panels themselves; the
        // step only points at the node.
        select: "tool-2",
        mode: "highlight",
      },
      {
        prose:
          "Now scrub the transport under the canvas to replay the run: the dots on the edges are the parts in flight between steps.",
        select: null,
      },
    ],
  },
  {
    id: "pseudo",
    label: "Pseudo-translation",
    description:
      "Preview a document with accented text and check which parts of the original survive the edit.",
    steps: [{ tool: "pseudo-translate" }, { tool: "qa" }],
    sampleId: "support-reply",
    walkthrough: [
      { prose: "Run the flow to generate a preview and check it.", run: true, select: null },
      {
        prose:
          "Compare a message before and after pseudo-translation. Look for accents and markers around the words. Extra padding is optional.",
        select: "tool-0",
        mode: "inspect",
      },
      {
        prose:
          "Open the Native tab at the sink. Compare the changed words with the surrounding syntax. This comparison shows what the writer preserved for this sample.",
        select: "endpoint-sink",
      },
    ],
  },
  {
    id: "project",
    label: "Project manifest",
    description:
      "The canvas is a view over kapi.yaml, the project manifest: the committed file kapi works from. Project scope (defaults.tools) pins presets every flow inherits; the flow's steps are the nodes; Source and Sink are bindings, not steps.",
    steps: [{ tool: "segmentation" }, { tool: "redact" }, { tool: "translate" }],
    presets: {
      redact: {
        detectors: ["rules"],
        rules: [{ term: "Acme Corp", category: "org" }],
      },
    },
    sampleId: "support-reply",
    walkthrough: [
      {
        prose:
          "A flow never lives alone: everything on this canvas serializes to kapi.yaml, the same committed YAML kapi uses on disk. The Project panel that just opened shows it live: the highlighted defaults block is PROJECT scope, the flow's steps are your nodes.",
        recipe: true,
        select: null,
      },
      {
        prose:
          "Project scope in action: the redact step is bare on the canvas, but defaults.tools.redact pins its rules for every flow in the project: the step's config panel shows the inherited preset (with an Edit project defaults shortcut), and any key the step sets itself would win.",
        select: "tool-1",
        mode: "configure",
        recipe: false,
      },
      {
        prose:
          "Source and Sink are BINDINGS rather than steps, and the flow itself owns no I/O. In a real project, extract reads the content globs in kapi.yaml into the project store, an in-project run is process-only over that store, and merge writes localized files back out. Here the bindings are file in → file out, so you can watch the whole loop.",
        // About the binding pills themselves, not the inspector's content.
        select: "endpoint-source",
        mode: "highlight",
      },
      {
        prose: "Run the flow, exactly what `kapi run` does with this kapi.yaml.",
        run: true,
        select: null,
      },
      {
        prose:
          "The run wrote through the sink binding: the output file, structure intact. Edit the flow (add a tool, change a config) then open Project again: the YAML follows the canvas.",
        select: "endpoint-sink",
        recipe: false,
      },
    ],
  },
  {
    id: "scripting",
    label: "Scripting",
    description:
      "When no built-in tool fits, the script step runs a small JavaScript program over each Part: modify text, filter parts, or log() what flows through. The step IS the script: its code editor (with typed completions) lives in the step's config panel.",
    steps: [
      {
        tool: "script",
        config: {
          // Source is immutable by default (AD-006); a script that rewrites it
          // must opt in, making the step an explicit transformer.
          allow_source_mutation: true,
          code: '// process(part) runs once for every Part in the document.\n/** @param {Part} part */\nfunction process(part) {\n  if (part.type === "block") {\n    part.block.source[0].content.text =\n      part.block.source[0].content.text.toUpperCase();\n  }\n  return part;\n}\n',
        },
      },
      { tool: "segmentation" },
    ],
    sampleId: "support-reply",
    walkthrough: [
      {
        prose:
          "A script step is a tool you write yourself: open its config and the panel is a real code editor with typed completions for part / emit / skip / log, plus a library of examples to start from. This one rewrites the source, so it declares allow_source_mutation: the source is read-only for scripts unless they opt into being a transformer.",
        select: "tool-0",
        mode: "configure",
      },
      {
        prose: "Run the flow, and the engine executes your exact code over every part.",
        run: true,
        select: null,
      },
      {
        prose:
          "What the script did: every block's text was rewritten (this one shouts). Edit the code, try a different example, and run again.",
        select: "tool-0",
        mode: "inspect",
      },
    ],
  },
  {
    id: "build-your-own",
    label: "Build your own",
    description:
      "Start from the classic prepare-translate-check chain and reshape it: add tools from the palette, reorder, configure, and the placement check flags an unsafe transformer slot before you run.",
    steps: [
      {
        tool: "search-replace",
        config: { pairs: [{ search: "color", replace: "colour" }], source: true, target: false },
      },
      {
        tool: "redact",
        config: {
          detectors: ["rules"],
          rules: [
            { term: "Acme Corp", category: "org" },
            { term: "Jane Doe", category: "person" },
          ],
        },
      },
      { tool: "translate" },
      { tool: "qa" },
    ],
    sampleId: "support-reply",
  },
];
