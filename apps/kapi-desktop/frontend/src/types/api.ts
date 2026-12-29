// Types matching the Go backend structs exposed via Wails bindings.

// IOPort (and the schema-language cluster, re-exported below) is defined once in
// the shared @neokapi/contract-types package (issue #817).
import type { Anchor, IOPort, ReviewContext, Run, ValueChange } from "@neokapi/contract-types";

// The shapes the Overview, a document and Decide render are defined in
// @neokapi/project-screens, which Bowrain shares; this module re-exports them.
import type {
  ContextActor,
  ContextEvidence,
  DigestConflict,
  DigestItem,
  DigestSubject,
  KeptRule,
  OverviewSummary,
  ReaderFile,
  RulesDecideView,
} from "@neokapi/project-screens";
export type {
  ContextActor,
  ContextEvidence,
  DigestConflict,
  DigestItem,
  DigestSubject,
  DigestTermRule,
  DigestUsage,
  KeptRule,
  OverviewFileRow,
  MapSuggestionRow,
  OverviewSummary,
  ReaderBlock,
  ReaderFile,
  ReaderFinding,
  ReaderRefusal,
  ReaderRule,
  RuleAnswer,
  FormAnswer,
  KeepAsked,
  RuleConsequence,
  RuleDecideResult,
  RuleDecision,
  RuleOption,
  RulesDecideView,
} from "@neokapi/project-screens";

/** The rules in a file for text in one language (backend/reader.go). */
export type ReaderRules = Pick<ReaderFile, "rules" | "rules_total" | "attention">;

export interface KapiProject {
  version: string;
  name: string;
  plugins?: Record<string, PluginSpec>;
  defaults?: ProjectDefaults;
  collections?: Collection[];
  preset?: string;
  flows?: Record<string, FlowSpec>;
  /** Governance bound to a product, keyed by the product's name. */
  profiles?: Record<string, ProfileSpec>;
}

/** A profile: the channels a product ships on, and what governs them. */
export interface ProfileSpec {
  channels?: (string | { id: string; concept?: string })[];
  voice?: VoiceBindingSpec;
  termstore?: string;
  concept?: string;
  valid_from?: string;
  valid_to?: string;
}

/** A voice binding: exactly one of a stored profile's name or a starter pack. */
export interface VoiceBindingSpec {
  profile?: string;
  pack?: string;
}

export interface PluginSpec {
  version?: string;
  framework_version?: string;
  format_priority?: number;
}

export interface ProjectDefaults {
  source_language?: string;
  target_languages?: string[];
  locale_format?: string;
  concurrency?: number;
  parallel_blocks?: number;
  encoding?: string;
  /**
   * The format engine preferred for a file whose extension both a built-in
   * format and a declared plugin's claim: "native" or a plugin's name.
   */
  engine?: string;
  formats?: Record<string, FormatDefaults>;
  /** The default flow `kapi up` / Catch up converges with. */
  flow?: string;
  /** Glob patterns skipped during content scanning. */
  exclude?: string[];
  /** The voice profile bound as standing project context. */
  voice?: VoiceBindingSpec;
  /**
   * The project's default point: the declared axes every collection sits at
   * unless it says otherwise. The structural axes (product, channel) are
   * derived from a collection's `channel:` and never written here.
   */
  coordinates?: Record<string, string>;
}

export interface FormatDefaults {
  preset?: string;
  config?: Record<string, unknown>;
  priority?: number;
  /** The engine pinned for the extensions this format claims. */
  engine?: string;
}

/**
 * A collection is either a bare entry (has path, no content) or a named
 * collection (has name and content).
 */
export interface Collection {
  // Collection fields (long form).
  name?: string;
  source_language?: string;
  target_languages?: string[];
  content?: ContentItem[];

  /** Directory this collection lives in: a prefix joined onto every content
   * path, target and item base below it. */
  base?: string;

  /** The point in the project's context space this collection's content sits
   * at: `profile/channel`, or a bare `channel` when exactly one profile
   * declares it. */
  channel?: string;

  /** Declared axes this collection sits at, overriding the project's own. */
  coordinates?: Record<string, string>;

  // Bare entry fields (short form — promoted from ContentItem).
  path?: string;
  format?: FormatSpec;
  target?: string;

  // Optional archived-state marker; gates the Translation-state section in
  // the CollectionsPanel (absent on most collections).
  archive?: boolean;
}

export interface ContentItem {
  path: string;
  format?: FormatSpec;
  target?: string;
  /** Directory the source path is made relative to for target resolution
   * ({path}/{dir}/{relpath} tokens and directory-mirror targets). Empty
   * defaults to the glob's fixed prefix. */
  base?: string;
  source_language?: string;
  target_languages?: string[];
}

/**
 * Format spec — either a short form (just name as string from YAML) or
 * long form (name + preset + config). In TypeScript, always represented
 * as the full object since JSON from Go always sends the struct.
 */
export interface FormatSpec {
  name: string;
  preset?: string;
  config?: Record<string, unknown>;
}

export interface FlowSpec {
  /** Markdown — see markdown-in-ui.md. */
  description?: string;
  steps: FlowStep[];
}

export interface FlowStep {
  /** Empty on a parallel group, which fans out to `parallel`. */
  tool: string;
  config?: Record<string, unknown>;
  label?: string;
  parallel?: FlowStep[];
}

export interface FlowIssue {
  tool: string;
  type: "unknown" | "undeclared_plugin";
  message: string;
}

/** One retained trace of the last run: the input file and locale pass it recorded. */
export interface RunTraceFile {
  file_path: string;
  locale?: string;
  output_path?: string;
  /** The recording budget cut the trace short: it holds the run's first parts. */
  truncated?: boolean;
}

/**
 * The last run's replayable record: the flow that ran, the steps it ran with,
 * and the files whose traces the backend kept, in completion order.
 */
export interface RunTraces {
  tab_id?: string;
  flow_name: string;
  steps: FlowStep[];
  files: RunTraceFile[];
  /** The recording budget: a truncated trace holds this many parts. */
  max_parts: number;
}

/** One channel in the channel map: where content sits, and what governs there. */
export interface ChannelMapRow {
  /** profile/channel, the way a collection names it. */
  ref: string;
  profile: string;
  channel: string;
  coordinates?: Record<string, string>;
  /** True when a profile declares the channel (so it can be renamed). */
  declared: boolean;
  /** The governing voice profile's name, if one binds. */
  voice?: string;
  collections: string[];
  item_count: number;
}

/** The channel map for a project. */
export interface ChannelMapResult {
  channels: ChannelMapRow[];
  notes?: string[];
}

export interface FlowInfo {
  name: string;
  /** Markdown — see markdown-in-ui.md. */
  description: string;
  /** "inline" under the recipe's flows:, or "file" in its flows_dir:. */
  source: "inline" | "file";
  /** The flow's file, for a flow from flows_dir:. */
  path?: string;
  step_count: number;
  /** Each step named for the card's chip strip, in order. */
  steps?: string[];
  /** True when this flow is the project's defaults.flow. */
  default?: boolean;
  valid: boolean;
  issues?: FlowIssue[];
}

export type LocaleCardinality = "monolingual" | "bilingual" | "multilingual";

export interface ToolInfo {
  name: string;
  display_name?: string;
  /** Markdown — see markdown-in-ui.md. */
  description: string;
  category: string;
  source?: string;
  has_schema: boolean;
  tags?: string[];
  requires?: string[];
  cardinality?: LocaleCardinality;
  default_locale?: string;
  /** Ports the tool reads upstream (non-optional = a requirement). */
  consumes?: IOPort[];
  /** Ports the tool writes. */
  produces?: IOPort[];
  side_effects?: string[];
  /** Whether the tool is a transformer — it may rewrite the source (AD-006). */
  is_source_transform?: boolean;
  /** A recoverable transformer (redaction) vaults originals and restores them later. */
  recoverable?: boolean;
}

export interface FormatInfo {
  name: string;
  display_name?: string;
  extensions?: string[];
  mime_types?: string[];
  has_reader: boolean;
  has_writer: boolean;
  /** The registry source: "built-in" or a plugin's name. */
  source?: string;
  /** The engine the format belongs to: "native" or a plugin's name. */
  engine?: string;
  /** Rank among the engine's own formats claiming the same extension. */
  priority?: number;
  /** Extensions a format of another engine also claims. */
  shared_extensions?: string[];
  has_schema: boolean;
}

// --- Content checks (matches backend DesktopFinding / CheckFileResult / CheckRunResult) ---

/** One content-check finding, flattened for the Checks panel. */
export interface DesktopFinding {
  category: string;
  /** Whether the finding fails the check; one that does not fail reports. */
  fails: boolean;
  message: string;
  suggestion?: string;
  original_text?: string;
  /** The format's stable block id, so the document view can open at it. */
  block_id?: string;
  /** Which side of the block the offending text lives on. */
  field?: "source" | "target";
  /** The language `original_text` is written in, for direction and lang attributes. */
  locale?: string;
  /** The wording the rule asks for (a term's replacement). */
  replacement?: string;
  /**
   * The change operation that applies `replacement`, as kapi.change/v1 JSON (a
   * replace_text of the words the finding objects to, under the revision the
   * check read). The panel sends it to the change service as it is. Absent
   * when the finding has no fix.
   */
  fix?: string;
  /**
   * Where the finding sits, as the JSON of a passage address. The panel sends
   * it to the Passage binding as it is. Absent for a finding on no block, and
   * for one on a comment.
   */
  place?: string;
  /** The revision of the text there as the check read it. */
  rev?: string;
  /** The rule that fired, so the finding traces to the decision behind it. */
  rule?: string;
  /** The coordinate the checked file sits at. Empty is the project's own point. */
  point?: string;
  /** The collection the checked file belongs to. */
  collection?: string;
  /** The run range the finding applies to, so the offending words can be
   *  underlined rather than described. Anchored to the block's source runs
   *  (core/check.Finding). Absent when the checker objects to something that
   *  is missing from the text. */
  position?: RunAnchor;
  /** The block's source runs, so the finding can be read in the text it was
   *  raised on with `position` marked over it. */
  source_runs?: Run[];
  /** The block's runs in the target locale a target-side finding names, when
   *  the block carries them. */
  target_runs?: Run[];
  /** The lines of the file the finding's block spans, when its place in the
   *  file is known, as it is for a comment. */
  lines?: LineRange;
  /** The family of checks that raised it, as `kapi check` names it: terms,
   *  voice, placeholder, dnt, or a comment check's name. */
  check?: string;
  /** The word a term rule is about, when a term rule raised it. */
  term?: string;
  /** Raised by a rule nobody has established; it never fails. */
  suggested?: boolean;
}

/** A range of lines in a file, both ends included. Mirrors format.LineRange. */
export interface LineRange {
  first: number;
  last: number;
}

/** Where in a block's runs something sits. Mirrors model.Anchor. */
/**
 * Where inside a block a finding sits (model.Anchor): the whole block, one run
 * by id, a half-open span of run positions, or a plural form or select case.
 * The generated contract type, so the desktop reads the same shape the preview
 * kit resolves.
 */
export type RunAnchor = Anchor;

/** One content-verification result as the engine produces it (core/check.Finding). */
export interface CheckFinding {
  category: string;
  /** Whether the finding fails the check; one that does not fail reports. */
  fails: boolean;
  message: string;
  suggestion?: string;
  position: RunAnchor;
  original_text?: string;
  /** The checker that produced it. */
  check?: string;
  metadata?: Record<string, string>;
}

/** Findings grouped by content file. */
export interface CheckFileResult {
  path: string;
  /** The document the file is, by its path in the project: the name an address gives it. */
  doc: string;
  findings: DesktopFinding[];
}

/** Why a checks run did not run. The causes are never read as one another. */
export type CheckNotRunCause = "checker_invalid" | "nothing_to_check" | "content_not_checked";

/**
 * A problem in the configuration a checks run used, such as a key a voice
 * profile carries that the profile model does not define (core/check.Warning).
 * It is listed apart from the findings and never changes the verdict or score.
 */
export interface CheckWarning {
  /** Stable id a program branches on, e.g. "voice.unknown_key". */
  code: string;
  message: string;
  /** The profile file's path, or "pack:<name>" / "store:<name>". */
  source: string;
  /** Dotted path of the key the warning is about, when there is one. */
  key?: string;
}

/** A file a checks run read and found no content in (core/check.NoContentFile). */
export interface CheckNoContentFile {
  /** The file, relative to the project. */
  path: string;
  /** The file holds nothing at all. */
  empty?: boolean;
  /** It holds document properties, such as a title, which were checked. */
  properties?: boolean;
}

/** Result of a RunChecks pass: the verdict, roll-up score, per-file findings. */
export interface CheckRunResult {
  /** True exactly when verdict is "passed". */
  pass: boolean;
  /**
   * "did_not_run" means the run checked no content, or a checker could not
   * show it catches a known-bad input. It is never shown as passing.
   */
  verdict: "passed" | "failed" | "did_not_run";
  did_not_run?: string[];
  did_not_run_cause?: CheckNotRunCause;
  /** The files that hold no text kapi can read. */
  no_content?: CheckNoContentFile[];
  score: number;
  files: CheckFileResult[];
  /** Configuration to fix, reported apart from the findings. */
  warnings?: CheckWarning[];
}

export interface PluginCapability {
  type: string;
  name: string;
  display_name?: string;
  extensions?: string[];
}

export interface PluginInfo {
  name: string;
  id: string;
  version: string;
  framework_version?: string;
  /** Markdown — see markdown-in-ui.md. */
  description?: string;
  type: string;
  formats?: string[];
  capabilities?: PluginCapability[];
}

export interface PluginStatus {
  satisfied: boolean;
  issues?: PluginIssue[];
}

export interface PluginIssue {
  plugin: string;
  type: "missing" | "version_mismatch";
  required?: string;
  installed_version?: string;
}

export interface ProviderConfig {
  id: string;
  name: string;
  provider_type: string;
  model?: string;
  base_url?: string;
  /** The default credential for its provider when more than one is saved. */
  default?: boolean;
}

/**
 * Which layer supplied an effective AI provider/model (matches Go
 * host.AIModelOrigin). Ordered high to low precedence.
 */
export type AIModelOrigin = "locale-preset" | "project-preset" | "app-config" | "built-in";

/**
 * The provider/model an AI step will actually run with, and where each half came
 * from (matches Go host.AIModelResolution). Derived by the shared
 * host.EffectiveAIModel, so the desktop reports exactly what the CLI resolves.
 */
export interface AIModelResolution {
  provider: string;
  model: string;
  provider_origin: AIModelOrigin;
  model_origin: AIModelOrigin;
  /** False when nothing is configured and the built-in fallback is carrying the run. */
  configured: boolean;
}

/**
 * What running a flow needs before its AI steps can run (matches Go
 * host.AISetupNeed). An empty kind means the flow can run.
 */
export interface AISetupNeed {
  /** "choose_model": choosing a model fixes it. "missing_credential": only a key for `provider` does. */
  kind: "" | "choose_model" | "missing_credential";
  flow?: string;
  tool?: string;
  /** The provider the recipe names, for a missing credential. */
  provider?: string;
  /** The error the run would fail with, the same text `kapi up` prints. */
  message?: string;
}

/** The configured default AI model and the provider it implies (matches Go DefaultModelInfo). */
export interface DefaultModelInfo {
  provider: string;
  model: string;
}

/** One selectable model in the model-first "AI Models" picker (matches Go AIModelOption). */
export interface AIModelOption {
  model: string;
  provider: string;
  /** Provider display label (e.g. "Ollama"). */
  label: string;
  /** On-device provider (Ollama) — no API key needed. */
  local: boolean;
  /** Local only: already present on the Ollama server. */
  installed: boolean;
  /** Cloud model with no saved credential yet. */
  needs_key: boolean;
  /** Runs on a personal subscription via a detected keyless provider
   * (claude-code) — no API key, no metered cost. */
  subscription?: boolean;
  /** Optional one-line rationale (recommended local models). */
  note?: string;
  /** The currently configured default. */
  is_default: boolean;
}

/** One keyless AI provider found on this machine (backend DetectedAIProvider). */
export interface DetectedAIProvider {
  provider: string;
  label: string;
  model: string;
  /** One-line card subtitle (e.g. "signed in on this computer · uses your Claude subscription"). */
  detail: string;
  /** Bills a personal subscription (claude-code) rather than metered API usage. */
  subscription: boolean;
}

/** The machine's AI options (backend AIDetectionResult) — powers the
 * first-open "Connect your AI" card and the Settings "Detected" section. */
export interface AIDetectionResult {
  detected: DetectedAIProvider[] | null;
  env_key_providers?: string[];
  saved_credential_providers?: string[];
  default_provider?: string;
  default_model?: string;
  /** True when any provider is already usable without setup. */
  configured: boolean;
}

export interface TabInfo {
  id: string;
  name: string;
  path: string;
  /**
   * A tab over a project's context alone, opened from the workspace for a
   * project no checkout on this machine carries. Its path is empty.
   */
  context_only?: boolean;
  /**
   * Whether the project's kapi.yaml is on disk. A folder opened without one
   * gets it the first time a person changes something it holds.
   */
  recipe_written?: boolean;
}

/** A saved "Active Filter": narrows the project to a subset of collections
 * (optionally a glob within them) and target languages (matches Go ProjectFilter). */
export interface ProjectFilter {
  id: string;
  name: string;
  collections?: string[];
  glob?: string;
  languages?: string[];
  /**
   * Shared with the project's team, kept in the project's context store so every
   * checkout lists it, vs personal to this checkout (filters.local.json in the
   * checkout's state directory).
   */
  shared?: boolean;
}

/** The project's saved filters plus the active selection (matches Go ProjectFilters). */
export interface ProjectFilters {
  /** Active filter id; "" means no filter ("All"). */
  active: string;
  filters: ProjectFilter[];
}

/** A single file-dialog filter handed to BrowsePath (matches the Go BrowsePathFilter). */
export interface BrowsePathFilter {
  name: string;
  /** Space-delimited glob list, e.g. "*.tmx" or "*.html *.htm". */
  extensions: string;
}

/** Generic browse request the schema-form PathPicker hands to the host (matches Go BrowsePathRequest). */
export interface BrowsePathRequest {
  kind: "file" | "directory";
  field: string;
  currentValue?: string;
  title?: string;
  forSaveAs?: boolean;
  filters?: BrowsePathFilter[];
  accepts?: string[];
}

// Schema types — re-exported from the shared contract-types package (single
// source of truth, issue #817).
export type {
  IOPort,
  ComponentSchema,
  FormatMeta,
  ToolMeta,
  ParameterGroup,
  PropertySchema,
} from "@neokapi/contract-types";

// --- Plugin documentation types (from docs.json) ---

/** Summary returned by GetPluginDocs — lists available doc IDs. */
export interface PluginDocsSummary {
  generatedAt?: string;
  wikiBaseUrl?: string;
  filterIDs?: string[];
  stepIDs?: string[];
  aliases?: Record<string, string>;
}

/**
 * Full docs bundle used in Storybook fixtures and for pre-loaded data.
 * In the real app, individual docs are fetched via getFilterDoc/getStepDoc.
 */
export interface PluginDocs {
  generatedAt?: string;
  wikiBaseUrl?: string;
  filters: Record<string, FilterDoc>;
  steps: Record<string, StepDoc>;
  aliases?: Record<string, string>;
  concepts?: Record<string, ConceptDoc>;
}

// The *Doc `overview`, `limitations`, `processingNotes`, per-parameter
// help, and example `description` fields are markdown — render them through
// the shared `Markdown` primitive (@neokapi/ui-primitives). See
// web/docs/contribute/implementation/repo/markdown-in-ui.md.

export interface FilterDoc {
  filterName: string;
  /** Markdown. */
  overview: string;
  filterId?: string;
  wikiUrl?: string;
  parameters?: Record<string, ParameterDoc>;
  /** Markdown items. */
  limitations?: string[];
  /** Markdown items. */
  processingNotes?: string[];
  examples?: DocExample[];
}

export interface StepDoc {
  filterName: string; // actually the step display name
  /** Markdown. */
  overview: string;
  stepId?: string;
  wikiUrl?: string;
  parameters?: Record<string, ParameterDoc>;
  /** Markdown items. */
  limitations?: string[];
  /** Markdown items. */
  processingNotes?: string[];
  examples?: DocExample[];
}

export interface ParameterDoc {
  /** Markdown (parameter help). */
  description?: string;
  /** Markdown. Alias for description used in okapi-bridge doc files. */
  help?: string;
  notes?: string[];
  introducedIn?: string;
  dependsOn?: ParameterDependency[];
  values?: string;
  seeAlso?: string;
}

export interface ParameterDependency {
  property: string;
  condition: string;
}

export interface DocExample {
  title: string;
  /** Markdown. */
  description?: string;
  input?: string;
  output?: string;
}

export interface ConceptDoc {
  wikiRef?: string;
  description?: string;
  [key: string]: unknown;
}

/**
 * Persisted session restored on the next launch.
 * lastOpenProjects are recipe paths, most-recent first.
 */
export interface SessionState {
  lastOpenProjects: string[];
  activeProject: string;
}

/** One directory a project has been seen at on this machine. */
export interface WorkspaceCheckout {
  path: string;
  /** The recipe inside it, which is what opening the project reads. */
  recipe: string;
  /** No recipe is readable there any more. The row stays either way. */
  missing: boolean;
}

/** One project the workspace holds. */
export interface WorkspaceProject {
  key: string;
  name: string;
  /** When kapi last ran in this project, RFC3339 in UTC. */
  last_active: string;
  /**
   * Where it has been seen on this machine, empty for a project only ever
   * opened elsewhere. Several worktrees or clones are several rows here.
   */
  checkouts: WorkspaceCheckout[];
  /** Set while a checkout carries context files this project's store has never
   *  held: the files, and the command that reads them. */
  context_files?: ContextFilesNotice;
  /** What waits for a person in the project's context. */
  context?: ContextProjectStanding;
  /** Where the project's context is kept and how far it reaches. */
  sharing?: ProjectSharing;
  /** The voice profile the recipe binds at the default point, as the recipe names it. */
  voice?: string;
}

/** The workspace and the projects it holds: the app's first screen. */
export interface WorkspaceHome {
  location: string;
  read_only: boolean;
  projects: WorkspaceProject[];
}

/** The coordinate a context answer is about. */
export interface ResolvedContextPoint {
  path?: string;
  profile?: string;
  channel?: string;
  collection?: string;
  /** Profile and channel as the recipe writes the binding. */
  ref?: string;
  coordinates?: Record<string, string>;
  /** Resolution fell through to the project's default point. */
  default: boolean;
}

/** One term bound at a point. */
export interface ResolvedContextTerm {
  concept_id: string;
  term: string;
  locale?: string;
  status?: string;
  definition?: string;
  replacement?: string;
  discouraged: boolean;
  valid_from?: string;
  valid_to?: string;
}

/** A governance profile whose validity is bounded, read against the answer. */
export interface ResolvedContextProfile {
  name: string;
  valid_from?: string;
  valid_to?: string;
  state: string;
}

/**
 * What applies at one point, as the retrieval surface resolves it. The same
 * answer `kapi context <path>` prints and the `context://` resource serves.
 */
export interface ResolvedContext {
  point: ResolvedContextPoint;
  /** How much of the graph could be read: "project", "workspace", "profile". */
  scope: string;
  voice?: { name: string; source?: string; field?: string; guide?: string };
  terms?: ResolvedContextTerm[];
  terms_total?: number;
  profiles?: ResolvedContextProfile[];
  /** Freshness and scope caveats, so a thin answer is never ambiguous. */
  notes?: string[];
}

/** The resolved context for one file, with the body an agent reads verbatim. */
export interface AgentContextView {
  path: string;
  answer: ResolvedContext;
  text: string;
}

/** What removing a project from the workspace will delete. */
export interface WorkspaceRemoval {
  key: string;
  name: string;
  /** The file holding the project's context. It is deleted. */
  store: string;
  /** The directories it has been seen at. Their files are untouched. */
  checkouts: string[];
}

// --- Standings, sharing, assistants ---

/** What waits for a person in one project's context, for the list of every project. */
export interface ContextProjectStanding {
  project: string;
  project_name?: string;
  /** Suggestions waiting for a decision. */
  suggested: number;
  /** Disagreements that need a person. */
  conflicts: number;
  /** Why this build cannot open the project's data. */
  unreadable?: string;
  /** A newer version of kapi wrote it. */
  newer?: boolean;
}

/** A remote a project's context syncs with. The Go struct carries no JSON tags. */
export interface RemoteDescriptor {
  /** "server", "file", "folder" or "transfer". */
  Kind: string;
  Location: string;
}

/** How far apart this machine and a shared backend were at the last contact. */
export interface SyncStatus {
  remote: RemoteDescriptor;
  /** Operations the backend is not known to hold. */
  to_push: number;
  /** The context operations among them, the ones the history lists. */
  to_push_logged: number;
  /** Operations read from the backend and not yet merged. */
  to_pull: number;
  /** When the backend was last reached, absent when never. */
  contacted?: string;
  /** What the last attempt to reach it reported. */
  error?: string;
}

/** Where a project's context is kept and how far it reaches. */
export interface ProjectSharing {
  /** "local" or "server". */
  kind: string;
  /** Where a shared backend keeps the context: the Bowrain project's URL. */
  location?: string;
  /**
   * "recipe" when kapi.yaml names the backend, "venue" when it names none and
   * connects the project to Bowrain, "default" when it does neither.
   */
  from: string;
  /** Absent for a local backend. */
  status?: SyncStatus;
  /** The host of the Bowrain server the recipe connects to. */
  venue_host?: string;
  venue_url?: string;
  /** The workspace directory on this machine. */
  workspace: string;
}

/** The rungs of the Share page: this Mac, and the server the recipe connects to. */
export type ShareRungID = "machine" | "server";

/** The Share page: how far a project's rules reach, and through what. */
export interface ShareView {
  sharing: ProjectSharing;
  /** The rules in force at the project's own point; absent when not counted. */
  rules?: number;
  /** Whether an installed plugin serves a project on a server. */
  bowrain_plugin: boolean;
  /** Whether a sign-in on this Mac names the server the recipe connects to. */
  signed_in?: boolean;
  /** The name, or else the email, that sign-in carries. */
  signed_in_as?: string;
  /** What reading the recipe reported; the page then stands on this Mac. */
  error?: string;
}

/** A part of a connected project the Share page's preview reads from Bowrain. */
export type VenuePreviewPart = "overview" | "reader" | "decide" | "kept" | "passage";

/** Why the server, or this Mac, read nothing for the preview. */
export interface PreviewRefusal {
  /** The server's HTTP status; 0 when no request was sent. */
  status: number;
  /** The server's error, word for word; absent when no request was sent. */
  message?: string;
  /** The action that answers the refusal. */
  action?: "sign_in" | "open";
}

/** One part of a connected project as the Bowrain server shows it, or its refusal. */
export interface VenuePreviewAnswer {
  overview?: OverviewSummary;
  reader?: ReaderFile;
  decide?: RulesDecideView;
  kept?: KeptRule[];
  /** What the Passage binding answers, as its JSON. */
  passage?: string;
  refusal?: PreviewRefusal;
}

/** What a project's commands run and what an answer about them checks. */
export interface ExecTrustRequest {
  recipe: string;
  sites: { where: string; kind: string; name: string; detail?: string }[];
  /** Files checked by content, project-relative. */
  checked: string[];
  /** Directories the commands name, whose content is not checked. */
  not_checked?: string[];
  /** Steps that hand a program code as a string (a shell's -c, an interpreter's -e), with the form. */
  inline?: string[];
  added?: string[];
  changed?: string[];
  limit: string;
  declined?: boolean;
  digest: string;
}

/** What `kapi state import` or `kapi state relink` would take, or took. */
export interface StateTransfer {
  action: "import" | "relink";
  from: string;
  to: string;
  files: StateFile[];
  /** The servers the sync state among the files was issued by. */
  servers?: string[];
  /** The project a relink's state was recorded for. */
  project?: string;
  /** kapi's record cannot say the state is this project's. */
  unverified?: boolean;
  /** Files an unverified relink leaves where they are: withheld text and the saved sign-in. */
  withheld?: StateFile[];
  /** A relink removes the earlier copy once every file is in place and read back. */
  removes_source?: boolean;
  /** Why each group of withheld files stays, in the terminal's words. */
  withheld_why?: string[];
  /** The server and project the sync state among the files is bound to. */
  sync_server?: string;
  sync_project?: string;
  taken: boolean;
  source_removed: boolean;
  /** Copies an import was asked to remove and could not. */
  remaining?: string[];
  reason?: string;
}

/** One file a state transfer takes, by its path in the checkout's state. */
export interface StateFile {
  source: string;
  target: string;
  size: number;
}

/** A one-time line about a checkout's state, with the transfer it offers. */
export interface CheckoutStateNotice {
  name: "earlier-at-path" | "work-in-tree" | "state-in-tree";
  /** The line the terminal prints. */
  message: string;
  transfer?: StateTransfer;
  /** Names the transfer as shown; taking it is refused once the plan changed. */
  digest?: string;
  /** The project an earlier record here belongs to, when it is another project. */
  other_project?: string;
  /** The terminal command that takes what an unconfirmed relink leaves, for a person who knows it is theirs. */
  same_project_command?: string;
  /** True when that command still leaves the saved sign-in, which is bound to another server project. */
  same_project_leaves_sign_in?: boolean;
}

/** A change to a rule or a voice of this project that waits for approval. */
export interface WaitingChange {
  /** "term" or "voice". */
  kind: string;
  /** The word the change is about, or the voice's name. */
  name: string;
  /** "added", "changed" or "removed". */
  change: string;
}

/** What a pull merged. */
export interface ContextPull extends SyncStatus {
  segments: number;
  merged: number;
  rebuilt?: boolean;
  checkpoint?: string;
  empty?: boolean;
  /** Entries in a shared folder the pull left out (links, devices): the first few names. */
  passed_over?: string[];
  /** How many entries the pull left out in all. */
  passed_over_total?: number;
  /** The changes that applied in this checkout until the pull read that they wait. */
  waiting?: WaitingChange[];
  seconds: number;
}

/** What a push wrote. */
export interface ContextPush extends SyncStatus {
  pushed: number;
  pushed_logged: number;
  segments: number;
  blobs: number;
  checkpoint?: string;
  seconds: number;
  /**
   * The rules whose answer the server saved as a suggestion, because somebody
   * else's change to them waits for a reviewer.
   */
  left_to_review?: string[];
  /**
   * The terms outside the region the sender manages. The server saved each
   * change that holds one as a suggestion.
   */
  outside_region?: string[];
  /**
   * The terms and rules in effect without a review, because the sender owns the
   * workspace and nobody else can approve them.
   */
  in_effect?: string[];
}

/** One file a rules-file write wrote or considered. */
export interface RulesFile {
  /** Project-relative, slash-separated. */
  path: string;
  /** "created", "updated", "unchanged", "removed" or "deleted". */
  action: string;
}

/** What one rules-file write did to each file. */
export interface RulesFilesResult {
  files: RulesFile[];
}

/** What settling a merge did. A sync from the desktop names no merge, so it carries none. */
export interface ContextSettleResult {
  range?: string;
  commit?: string;
  signals: unknown[];
  established: string[];
}

/** What one sync did: the pull, the push, and the rules files written after. */
export interface ContextSyncResult {
  pull?: ContextPull;
  settle?: ContextSettleResult;
  push?: ContextPush;
  rules_files?: RulesFilesResult;
  /** Why the rules files could not be written. The sync itself succeeded. */
  rules_files_error?: string;
}

/** One rule a person applied to every project in the workspace. */
export interface WorkspaceRule {
  id: string;
  short: string;
  sentence: string;
  subject: DigestSubject;
  /** The project it was decided in. */
  project_key: string;
  project_name?: string;
  /** When it came into force. */
  at: string;
  /** On what: "kept by you", "merged in #412". */
  how?: string[];
}

/** One assistant a project can be connected to. */
export interface AgentHostStatus {
  /** "claude-code", "cursor", "vscode", "codex" or "claude-desktop". */
  host: string;
  label: string;
  /** In use here, or for Claude Desktop, its configuration folder exists. */
  detected: boolean;
  /** Its configuration starts kapi's server for this project. */
  wired: boolean;
  /** Relative to the project, for a connected project host. For Claude Desktop, its own file by absolute path, connected or not. */
  files?: string[];
}

/** One file a connection wrote. */
export interface AgentWiringFile {
  /** "mcp" or "skill". */
  kind: string;
  host: string;
  path: string;
  /** "created", "updated", "unchanged" or "kept". */
  action: string;
  detail?: string;
  removed?: string[];
  kept?: string[];
}

/** What connecting an assistant wrote. */
export interface AgentWiringResult {
  hosts?: string[];
  files?: AgentWiringFile[];
}

/** One assistant on the Assistants page. */
export interface AssistantHostView {
  /** "claude-code", "cursor", "vscode", "codex", "agents" or "claude-desktop". */
  host: string;
  label: string;
  /** Its files are in place, and the rules files are written. */
  connected: boolean;
  /** Connected, with a file of an older kapi, or for other settings, that connecting again updates. */
  outdated?: boolean;
  /** Why an assistant whose own files are in place is not connected: "rules files missing". */
  reason?: string;
  /** kapi check runs on every edit and when it finishes, through the kapi Claude Code plugin's hooks. */
  check: boolean;
  /** The commands that turn the check on, while the plugin is not enabled. */
  pending?: string[];
  /** Its own files, relative to the project; Claude Desktop's by absolute path. */
  files?: string[];
  /** Configured in a file of the person's own, so Connect asks first. */
  personal?: boolean;
  /** Connect can run here. */
  available: boolean;
}

/** One session in a project's feed, counted. */
export interface AssistantSession {
  /** The feed group's id, which the Sessions view opens on. */
  id: string;
  actor: ContextActor;
  /** RFC3339, UTC. */
  last: string;
  quiet: boolean;
  operations: number;
  suggestions: number;
  corrections: number;
  kept: number;
  dropped: number;
  awaiting: number;
  /** What the session's check runs found; zero runs for a session that ran none. */
  files: number;
  checked: number;
  failing: number;
  caught: number;
  /** A run reached a verdict and every run that did was clean. */
  clean: boolean;
  /** A run reached a verdict with something failing. */
  failed: boolean;
}

/** A tab's Assistants page. */
export interface AssistantsView {
  /** The rules in force at the project's own point, as the Overview counts them; absent when unread. */
  rules?: number;
  /** Why the assistants could not be read. The sessions are read all the same. */
  hosts_error?: string;
  /** Why the sessions could not be read. The assistants are read all the same. */
  sessions_error?: string;
  /** No checkout here, so no files to connect an assistant through. */
  needs_checkout: boolean;
  hosts: AssistantHostView[];
  /** The project's workspace key, which the Sessions view is narrowed by. */
  project_key?: string;
  /** The newest sessions, newest first. */
  sessions: AssistantSession[];
}

/** One file kapi connect wrote or considered. */
export interface ConnectFile {
  /** Project-relative; empty for a step a person takes. */
  path?: string;
  /** "recipe", "rules", "mcp", "skill" or "hook". */
  kind: string;
  /** "created", "updated", "kept", "removed", "deleted" or "pending". */
  action: string;
  detail?: string;
}

/** One assistant and what connecting did for it. */
export interface ConnectHost {
  host: string;
  label: string;
  connected: boolean;
  reason?: string;
  reads?: string[];
  files?: ConnectFile[];
}

/** What kapi connect did. */
export interface ConnectResult {
  root: string;
  recipe: string;
  dry_run: boolean;
  default?: boolean;
  hosts: ConnectHost[];
  /** The recipe and the rules files, which every assistant reads. */
  files: ConnectFile[];
}

/** One rules file kapi writes for a project. */
export interface RulesFileView {
  /** Relative to the project root. */
  path: string;
  /** The folder whose rules it states, empty for the root. */
  folder: string;
  /** The file's content as kapi would write it now. */
  section: string;
  exists: boolean;
}

// --- Context operations: the feed, and the decisions made on it ---

/** What an operation is about. `kind` says which fields carry anything. */
export interface ContextSubject {
  /** "term", "voice", "memory", "note", or absent. */
  kind?: string;
  term?: string;
  replacement?: string;
  /** The rule reports without failing a check. */
  advisory?: boolean;
  /** A term rule whose standing or language is not the usual one, in full. */
  sentence?: string;
  /** The other forms a term rule avoids, beside `term`. */
  forms?: string[];
  source?: string;
  target?: string;
  target_locale?: string;
  /** The prose of a note. */
  text?: string;
  /** The one line the log prints for the subject. */
  describe?: string;
}

/** The wording a correction changed. */
export interface ContextCorrection {
  from: string;
  to: string;
}

/** How far a subject answers. */
export interface ContextScope {
  /** "project" or "workspace". */
  level: string;
  coordinates?: Record<string, string>;
  describe: string;
}

/** One recorded operation as the feed shows it. */
export interface ContextFeedEntry {
  /** Names the operation; every action on it passes it back. */
  id: string;
  /** The id as a person reads and types it, the form `kapi context log` prints. */
  short: string;
  project_key: string;
  project_name?: string;
  /** observe, correct, import, edit, keep, drop, withdraw, reset, widen, signal, establish, attest. */
  kind: string;
  /** Where a signal's evidence came from: merge, usage, applied. */
  signal?: string;
  /** suggested, established, contested, withdrawn, dropped, reset. */
  status: string;
  /** The operations on the other side of a disagreement, for a contested entry. */
  contested_by?: string[];
  actor: ContextActor;
  subject: ContextSubject;
  /** What the operation this one acts on states, or the first one a reset set aside. */
  about?: ContextSubject;
  correction?: ContextCorrection;
  evidence: ContextEvidence[];
  scope: ContextScope;
  target?: string;
  /** The first operation a reset set aside, for a reset. */
  before?: string;
  note?: string;
  /** When the log accepted it, RFC3339 in UTC. */
  at: string;
  /** The evidence for and against a suggestion, as plain counts. */
  standing?: string;
  /** A suggestion carrying a rule a person can keep or drop. */
  decidable: boolean;
  /** A suggestion or a rule in force a person can drop. Dropping a rule in force takes it back out of the project's stores. */
  droppable: boolean;
  /** The widenings open to it: "workspace", and each axis of its point. */
  widen_to: string[];
  /** The project's checkout on this machine, absent when none is here. A decision needs none. */
  recipe?: string;
  /** What a whole voice-profile write changed, for the edit that records one. */
  voice?: ContextVoiceEdit;
  /** The context file an import read. */
  import?: ContextImport;
}

/** The context file an import read, and how much of what it held. */
export interface ContextImport {
  /** terms, memory, voice or decisions. */
  source: string;
  path?: string;
  count?: number;
}

/** What a whole voice-profile write changed: each field as it stood and as it was written. */
export interface ContextVoiceEdit {
  profile: string;
  changes: { field: string; from?: string; to?: string }[];
  /** The changes past the ones the record lists. */
  omitted?: number;
  /** Dropping the edit restores the profile as it stood. */
  restorable: boolean;
}

/** One session's work: an agent run, or a person's operations on one day. */
export interface ContextFeedGroup {
  id: string;
  session?: string;
  actor: ContextActor;
  /** The local date a person's or a tool's group covers. */
  day?: string;
  project_key?: string;
  project_name?: string;
  recipe?: string;
  first: string;
  last: string;
  awaiting: number;
  recorded: number;
  corrected: number;
  kept: number;
  dropped: number;
  /** What the session's check runs found; zero runs for a session that ran none. */
  checked: number;
  failing: number;
  caught: number;
  files: number;
  /** A run reached a verdict and every run that did was clean. */
  clean: boolean;
  /** A run reached a verdict with something failing. */
  failed: boolean;
  /** Nothing has been added for a while, so the counts are of finished work. */
  quiet: boolean;
  /** Empty for a session that only ran checks. */
  entries: ContextFeedEntry[];
  /** The session's latest check runs, newest first; `checked` counts them all. */
  runs: ContextCheckRun[];
}

/** One run of a project's checks, as a session's detail lists it. */
export interface ContextCheckRun {
  id: string;
  project_key: string;
  /** When the log accepted the run, RFC3339 in UTC. */
  at: string;
  /** The hook that ran the check: "edit" on the one file an edit wrote, "stop" as the turn ended. */
  hook: "edit" | "stop";
  /** The files the session's turn edited, when the run knows them (`edited`). */
  files: string[];
  edited: boolean;
  /** The edited files, or the files the check read when the run knows no edit. */
  file_count: number;
  /** The run reached a verdict. */
  reached: boolean;
  /** It reached one with nothing failing. */
  clean: boolean;
  failing: number;
  /** The rule ids of the failing findings, sorted. */
  rules: string[];
  /** The failing findings the run lists, those caught first when it holds more. */
  findings: ContextCheckFinding[];
  /** The run's findings the session's next run no longer found. */
  caught: number;
}

/** One failing finding of a check run. */
export interface ContextCheckFinding {
  file?: string;
  rule: string;
  quote?: string;
  /** The finding's message, for a finding that quotes nothing. */
  message?: string;
  /** The session's next run no longer found it on the same file. */
  caught: boolean;
}

/** What a person and the agents beside them have recorded. */
export interface ContextFeed {
  /** The project the feed was narrowed to, absent for the whole workspace. */
  project_key?: string;
  groups: ContextFeedGroup[];
  truncated: boolean;
  read_only: boolean;
}

/** The suggestions of one theme in one collection. */
export interface DigestGroup {
  collection?: string;
  items: DigestItem[];
}

/** One theme's suggestions. */
export interface DigestTheme {
  theme: string;
  title: string;
  groups: DigestGroup[];
}

/** Content moving away from an established rule. */
export interface DigestDrift {
  rule: DigestItem;
  line: string;
  rejected: number;
  before: number;
}

/** The rules and suggestions kapi holds for one project, with what is new since the person last looked. */
export interface ContextDigest {
  project: string;
  project_name?: string;
  /** When the person last looked, absent when never. */
  since?: string;
  conflicts: DigestConflict[];
  established: DigestItem[];
  suggested: DigestTheme[];
  drift: DigestDrift[];
  numbers: {
    rules: number;
    new_this_week: number;
    suggested: number;
    conflicts: number;
    new: number;
  };
}

/** One decision about one operation. */
export interface ContextDecisionRequest {
  /** The project's workspace key, which every feed entry carries. */
  project: string;
  id: string;
  /** Edits applied as the rule is kept. */
  replacement?: string;
  /** Whether the rule only reports; absent leaves it as proposed. */
  advisory?: boolean;
  /** "workspace", or an axis the rule stops being specific about. */
  widen_to?: string;
  note?: string;
}

/** Rewind a project's context to how it stood before a point in its history. */
export interface ContextResetRequest {
  project: string;
  /** A session id, a date (2006-01-02), an instant, or an operation id such as an earlier reset's. */
  before: string;
  note?: string;
}

/** What a reset set aside, or would set aside. */
export interface ContextResetSummary {
  before: string;
  /** How many suggestions and rules stop answering. */
  set_aside: number;
  /** How many other decisions (keeps, drops, widenings) are set aside with them. */
  decisions: number;
  /** How many suggestions and rules an earlier reset set aside answer again. */
  restored: number;
  /** One line per suggestion or rule set aside, so a confirmation can name what goes. */
  subjects: string[];
  /** The rules in force taken back out of the project's stores. */
  rules: string[];
  /** The short id of the reset recorded, absent for a preview. */
  reset?: string;
}

/** One other project a widened rule would newly answer in. */
export interface ContextWidenTarget {
  project_key: string;
  project_name?: string;
  /** A copy of the project's files is on this machine. */
  checked_out: boolean;
}

/** One declared point a widened rule would newly answer at. */
export interface ContextWidenPoint {
  project_key: string;
  ref: string;
  label: string;
  coordinates?: Record<string, string>;
  collections: string[];
}

/** One unit a widened rule would newly match. */
export interface ContextWidenUnit {
  project_key: string;
  /** The file, relative to the project root, and the block in it. */
  document: string;
  unit: string;
  /** The unit's source text, cut to an excerpt. */
  text: string;
  /** How many times the text holds a form the rule avoids. */
  matches: number;
}

/** One project whose projection the preview read units from. */
export interface ContextWidenExamined {
  project_key: string;
  project_name?: string;
  /** How many units the projection holds, and how many the rule would newly match. */
  units: number;
  matched: number;
}

/** One project the preview could not read units from, and why. */
export interface ContextWidenGap {
  project_key: string;
  project_name?: string;
  reason: string;
}

/** What the preview read units from and what it did not. */
export interface ContextWidenCoverage {
  examined: ContextWidenExamined[];
  not_examined: ContextWidenGap[];
  /** `units` holds the first of more; `examined` carries the full counts. */
  truncated: boolean;
}

/** What a rule would newly govern once widened, read before accepting it. */
export interface ContextWidenPreview {
  /** "workspace", or the axis dropped. */
  to: string;
  from: ContextScope;
  scope: ContextScope;
  rule: ContextSubject;
  /** The other projects the rule would newly answer in, for a widening to the workspace. */
  projects: ContextWidenTarget[];
  /** The declared points newly covered, in every project whose recipe is on this machine. */
  points: ContextWidenPoint[];
  /** The units newly matched, in every project whose projection is built on this machine. */
  units: ContextWidenUnit[];
  /** Which projects the units were read from, and which were not. */
  coverage: ContextWidenCoverage;
}

/** Per-collection translation status rendered on the project home. */
export interface CollectionStatus {
  name: string;
  /** Total translatable blocks across the collection's files. */
  blockCount: number;
  /** Maps locale → count of units carrying a translation, from the working tree. */
  coverage: Record<string, number>;
  /**
   * Maps locale → how many units that count is out of, from the same
   * derivation. This is the denominator a percentage uses: blockCount answers
   * a different question (how much has been extracted) and a ratio mixing the
   * two belongs to neither.
   */
  units: Record<string, number>;
  targetLanguages: string[];
}

/** One wording of a contested block, in placeholder form. */
export interface KeptWording {
  text: string;
  /** The revision a decision names as if_match (for the held wording). */
  rev: string;
  /** The edition holds no wording. */
  absent?: boolean;
}

/** One block of a conflict, with both wordings. */
export interface KeptConflictBlock {
  block: string;
  /**
   * For a "document" conflict, the contested edition of the block; absent for
   * the document's own. A decision names it in place of the locale.
   */
  edition?: string;
  /** The block's own text, for context. */
  source: string;
  /** What the translation's home holds now. */
  held: KeptWording;
  /** The wording that did not land. */
  other: KeptWording;
}

/**
 * A conflict of the project: an edit another machine made to a kept draft
 * that did not land ("edit"), wording the workspace keeps that the
 * translation's file, which exists now, does not hold ("file"), or a version
 * of a KPZ's document written from an older head that did not land
 * ("document").
 */
export interface KeptConflict {
  kind: "edit" | "file" | "document";
  /** The source document an operation names. */
  doc: string;
  locale: string;
  edit?: string;
  file?: string;
  /**
   * A "document" write a rebase has carried over onto the document's head;
   * until then it lists no blocks.
   */
  rebased?: boolean;
  blocks: KeptConflictBlock[];
}

/** What a rebase of a document's divergent write did. */
export interface DocumentRebase {
  /** Changes applied to the document's head. */
  carried: number;
  /** Blocks the head changed too, now listed on the conflict. */
  contested: number;
  /** Why the change service refused the changes; nothing was settled. */
  refused?: string;
}

/** Project-wide extraction + coverage status. */
export interface ProjectStatus {
  projectPath: string;
  projectName: string;
  /** false ⇒ never extracted; show the shell + a "run extract" prompt. */
  hasData: boolean;
  /** true ⇒ the block store exists but was written by a different kapi version
   *  than the running binary, so the counts may be wrong — surface a
   *  "re-extract" affordance rather than showing stale numbers as authoritative. */
  stale?: boolean;
  collections: CollectionStatus[];
  /** Set while this checkout carries context files the project's store has
   *  never held: the files, and the command that reads them. */
  contextFiles?: ContextFilesNotice;
}

/** Context files a checkout carries, and the command that reads them into the
 *  project's store. */
export interface ContextFilesNotice {
  files: string[];
  command: string;
  /** The line to show, worded by kapi so the app and the terminal agree. */
  message: string;
}

// --- Convergence (the derived state model: cli.ConvergenceReport) ---

/** One unmet gate threshold: a state below its required percent. */
export interface GateShortfall {
  state: string;
  actual: number;
  required: number;
}

/** A scope's standing against its ship and established gates (Go
 * convergence.ShipState): established, translated, withheld or not_gated. */
export type ShipState = "established" | "translated" | "withheld" | "not_gated";

/** Per-(collection, locale) target coverage + ship-gate standing. */
export interface LocaleCoverage {
  locale: string;
  collection?: string;
  total: number;
  /** Ladder state → "at least" percent (draft|translated|established). */
  pct: Record<string, number>;
  /** A ship gate matches this scope. */
  gated: boolean;
  /** Nothing withholds the scope: its gate is met, or no gate matches it. */
  shippable: boolean;
  /** established (its established gate is met), translated (its ship gate
   *  is met), withheld, or not_gated (no gate speaks for it and nothing
   *  withholds). Only this field tells a met gate from no gate. */
  ship_state?: ShipState;
  pending?: GateShortfall[];
  /** Translations whose source changed since they were made, not yet
   *  redrafted (a run redrafts them). */
  stale_awaiting_draft?: number;
  /** Translations that wait for a person after a source change: redrafted ones,
   *  and ones that somebody wrote, which a run leaves as they are. */
  stale_awaiting_review?: number;
  /** Of these, the ones that have a translation of the current source. */
  stale_redrafted?: number;
  /** Translations made outside kapi whose source changed since a run first read
   *  them. A person checks them, and they withhold nothing. */
  original_changed?: number;
  /** Decisions that no longer count, by source file: the source reads differently
   *  now than when they were made. */
  stale_decisions?: { file: string; approved?: number; rejected?: number }[];
  /** Translations a reviewer turned down, not yet redrafted. */
  rejected_awaiting_draft?: number;
  /** Translations failing one of the project's bound checks. */
  failing_checks?: number;
  /** Translations the terms govern that no terminology check has read. */
  terms_not_checked?: number;
  /** Translated files that still hold a text the source no longer has, or hold
   *  its texts in another order (a run writes them again). */
  outdated_files?: number;
  /** Translated files with more or fewer texts than their source, where nothing
   *  recorded says which text each translation belongs to. A run without a
   *  provider leaves them as they are. */
  unpaired_files?: string[];
}

/** Project-wide source readiness (written|established). */
export interface SourceCoverage {
  total: number;
  pct: Record<string, number>;
  gated: boolean;
  shippable: boolean;
  pending?: GateShortfall[];
}

/** One unit awaiting a person: a translation not yet approved, or a source unit
 *  held below the project's translate_after level (matches Go
 *  convergence.ReviewQueueItem). */
export interface ReviewItem {
  locale: string;
  file: string;
  key: string;
  /** The language this row belongs to: the target locale for a translation, the
   *  project's source language for a source unit. */
  language?: string;
  /** The author's own wording awaiting attention, rather than a translation. */
  is_source?: boolean;
  /** The row's rung on its own ladder: `translated` for a queued translation,
   *  and the settled source rung (written | established) for a source
   *  unit. */
  status?: string;
  /** A source unit below the project's translate_after level, so the loop holds
   *  its translations. */
  held?: boolean;
  /** Parent content-collection name (empty/absent for a bare entry). */
  collection?: string;
  /** The SOURCE file's project-relative path. */
  relative?: string;
  /** The project's source language, for the source preview's direction. */
  source_locale?: string;
  /** The beginnings of the original and of the translation. */
  source: string;
  target?: string;
  /** The revisions of the whole translation and of the whole original beside
   *  it. Absent on a source row. */
  rev?: string;
  basis?: string;
  /** The translation was made for an earlier original. Never set on a source
   *  row. */
  stale?: boolean;
  /** Whether the unit currently trips a check, set by ReviewQueue's
   * enrichment. Absent when not computed, as it always is for a source row. */
  has_findings?: boolean;
  /** AI pre-review score (0–100) when a fresh annotation exists for the
   * current translation — read from the state store, never a live call. */
  ai_score?: number;
  /** Model that produced ai_score. */
  ai_model?: string;
}

/** One language present in the review queue (matches Go
 *  convergence.ReviewLanguage). */
export interface ReviewLanguage {
  language: string;
  pending: number;
  /** The project's source language. */
  source?: boolean;
}

/** The review queue as a whole: every unit awaiting a person across the
 *  project's languages, and the languages they belong to (matches Go
 *  convergence.ReviewQueue). */
export interface ReviewQueue {
  pending: ReviewItem[] | null;
  languages: ReviewLanguage[] | null;
  /** Declared files the queue could not read (`format.no_reader`). */
  warnings?: CheckWarning[] | null;
}

/** Provenance of a translation (matches Go model.Origin). */
export interface TargetOrigin {
  kind?: string; // human | tm | mt | ai | ocr | asr
  engine?: string;
  tool?: string;
  reference?: string;
  timestamp?: string;
  confidence?: number;
}

/** Full review picture for one queue unit (matches Go ReviewUnitDetail). */
/** What affordance the UI should render for a remedy. Mirrors backend.RunErrorActionKind. */
export type RunErrorActionKind = "command" | "open-settings" | "open-url";

/** One thing the user can do about a run failure. Mirrors backend.RunErrorAction. */
export interface RunErrorAction {
  kind: RunErrorActionKind;
  label: string;
  command?: string;
  url?: string;
  target?: string;
}

/** Stable classification of a run failure. Mirrors backend.RunErrorKind. */
export type RunErrorKind =
  | "ollama-unreachable"
  | "model-not-installed"
  | "ambiguous-credential"
  | "missing-credential"
  | "canceled"
  | "blocked-target-path"
  | "unknown";

/**
 * A run failure as structure rather than prose (backend.RunError): a headline,
 * the remediation with concrete actions, the affected file/locale, and the raw
 * wrapped chain for a details disclosure.
 */
export interface RunError {
  kind: RunErrorKind;
  headline: string;
  remediation?: string;
  actions?: RunErrorAction[];
  locale?: string;
  file?: string;
  provider?: string;
  model?: string;
  raw: string;
}

export interface ReviewUnitDetail {
  locale: string;
  file: string;
  key: string;
  collection?: string;
  /** Display text, placeholders included, for a surface that needs one string. */
  source: string;
  target: string;
  /** The revisions of the translation and of the original read here. A decision about them names both. */
  rev: string;
  basis: string;
  /** The unit's content as runs; the page draws these, chips and all. */
  source_runs?: Run[];
  target_runs?: Run[];
  /** The project's source language — drives `dir`/`lang` on the source pane. */
  source_locale?: string;
  /** Effective ladder state (draft|translated|established). */
  status: string;
  /** Last recorded decision when it still judges the current translation. */
  review_state?: string;
  note?: string;
  origin?: TargetOrigin;
  findings: DesktopFinding[];
  /** Fresh AI pre-review annotation (state-store read; no provider call). */
  ai_review_score?: number;
  ai_review_model?: string;
  /** Everything that makes the decision judgeable, assembled by the host and
   *  served identically to every review client. */
  context?: ReviewContext;
}

/**
 * The review model (host.ReviewContext, core/review): one decision bound to
 * the context it is made in. Generated from the Go structs with
 * `make generate-contract-types`, so the desktop reads the shape the host
 * serialises and the platform's review surfaces read the same one.
 */
export type {
  ReviewContext,
  ReviewPoint,
  ReviewVoice,
  ReviewProfileValidity,
  ReviewNeighbourhood,
  ReviewNeighbour,
  ReviewHistory,
  ReviewPriorVersion,
  ReviewMemoryMatch,
  ReviewJudgement,
  ReviewProvenance,
  AIReviewFinding,
} from "@neokapi/contract-types";

/** One per-unit review AI action (matches Go backend constants). */
export type ReviewAIActionKind = "fix-findings" | "retranslate" | "explain";

/** Outcome of a per-unit review AI action: a proposed target (fix-findings /
 * retranslate — nothing written until accepted) or explanation text. */
export interface ReviewAIActionResult {
  /** The proposal as a reader reads it. */
  proposed_target?: string;
  /** The proposal in the placeholder form a read shows, which Accept sends as
   *  a set_content so every code the proposal kept is kept. */
  proposed_edit?: string;
  /** The numbers and dates that the proposal changes, empty when it changes none. */
  changed_values?: ValueChange[];
  explanation?: string;
  /** The LLM calls this action made, so the reviewer can read what was sent
   *  before accepting what came back. */
  exchanges?: AIActivityEntry[];
}

/** One content part of a message: text, or a media reference. */
export interface AIContentPart {
  kind: string;
  text?: string;
  media?: { mime?: string; path?: string };
}

/** One message in an LLM exchange, as it went on the wire. A message is always
 *  a list of parts — there is no plain-string form. */
export interface AIMessage {
  role: string;
  parts?: AIContentPart[];
  /** Which prompt ingredient produced each piece of the text (framework rule,
   *  voice profile, terms, the source block), when a prompt builder made it. */
  sections?: { label?: string; text?: string }[];
}

/** One LLM call: what was sent, what constrained the output, what came back. */
export interface AIExchange {
  prompt?: string;
  prompt_version?: string;
  provider: string;
  model?: string;
  messages: AIMessage[];
  schema?: Record<string, unknown>;
  response?: string;
  usage?: {
    input_tokens?: number;
    output_tokens?: number;
    cache_read_tokens?: number;
    cache_write_tokens?: number;
  };
  error?: string;
}

/** Which piece of work an LLM call was made for. */
export interface AIActivityScope {
  surface: string;
  action?: string;
  locale?: string;
  file?: string;
  key?: string;
}

/** One recorded LLM call in the session's activity log. */
export interface AIActivityEntry {
  id: number;
  at: string;
  scope: AIActivityScope;
  provider: string;
  model?: string;
  prompt?: string;
  prompt_version?: string;
  error?: string;
  exchange: AIExchange;
}

/** The session's AI activity log, newest first. */
export interface AIActivityResult {
  entries: AIActivityEntry[];
  /** How many older entries the window evicted; non-zero means the list is
   *  partial. */
  dropped: number;
  /** The window size. */
  cap: number;
}

/** Narrowing for an AI pre-review run. */
export interface PreReviewScope {
  collection?: string;
}

/** Summary of an AI pre-review run. */
export interface PreReviewResult {
  model: string;
  reviewed: number;
  skipped?: number;
}

/** The full derived convergence picture for a project. */
export interface ConvergenceReport {
  project?: string;
  source?: SourceCoverage;
  locales: LocaleCoverage[];
  review: ReviewItem[];
  /** Declared files the report could not measure (`format.no_reader`), and
   *  targets a run leaves as they are (`target.other_language`). */
  warnings?: CheckWarning[] | null;
}

// --- Convergence pre-flight plan + run result (the shared `kapi up` engine) ---

/** One (collection, locale) scope of the dry-run work plan (cli.UpPlanScope). */
export interface UpPlanScope {
  locale?: string;
  collection?: string;
  /** Translatable units with no committed target for the locale. */
  missing_target: number;
  /** Units covered by an exact-hash content-memory hit. */
  memory_exact: number;
  /** Units the pass serves from the project store's stored drafts: a
   *  translation of the same source made under the configuration and context
   *  the run would use, so no provider call and no tokens. */
  drafts?: number;
  /** Units left for AI translation after content-memory leverage and stored
   *  drafts. */
  ai_remaining: number;
  /** Units that no step of the flow can translate. A run leaves them as they
   *  are. */
  out_of_reach?: number;
  /** Produced units translated from source wording that has since changed: the
   *  pass re-drafts them and they return to review. */
  stale?: number;
  /** Produced units the content memory does not answer — `recycle` cannot fill
   *  them, so the pass drafts over what is on disk. */
  unanswered?: number;
  /** Units whose translation is ready, in a language that waits for a person:
   *  the next run leaves them as they are. */
  held?: number;
  /** Units whose stored draft is in the language file already. A run writes the
   *  same translation again, so no other field counts them. */
  in_files?: number;
  /** Units the next run works on: every counted one without the held ones. */
  to_translate: number;
  /** Units the plan cannot price: the content memory does not answer them, and
   *  this checkout has no project store yet, so whether the run passes over
   *  their language is not known. */
  unread_targets?: number;
  /** About how many tokens the AI requests for the remaining work take, input
   *  and output. */
  token_estimate: number;
}

/** The dry-run plan `kapi up --plan` computes (cli.UpPlanOutput). */
export interface UpPlanOutput {
  flow?: string;
  scopes: UpPlanScope[] | null;
  totals: UpPlanScope;
  /** The AI provider a converge run would use (shared ai.provider default). */
  provider?: string;
  /** True when that provider bills a personal subscription (claude-code) —
   * the tokens show the size of the work and are not billed one by one. */
  subscription?: boolean;
  /** Target languages are set but no collection has a target path, so a run
   * writes no translation. An empty plan then is not one with the work done. */
  no_targets?: boolean;
  /** The project store's drift from the source files, which a run reads
   * before its first pass (project.StoreDrift). */
  drift?: {
    store_missing?: boolean;
    version_stale?: boolean;
    changed?: string[];
    removed?: string[];
  };
  /** States what the estimate counts. */
  note: string;
}

/** Desktop pre-flight picture: the work plan, with its block-store drift
 * counted for the home hero (backend ConvergePlan). */
export interface ConvergePlan {
  plan: UpPlanOutput;
  changedFiles: number;
  removedFiles: number;
  storeMissing: boolean;
  versionStale: boolean;
  /** What the last recycle pass in this tab filled from exact content-memory matches. */
  recycled?: RecycledNote;
}

/** The new translations a sync added from exact content-memory matches (backend
 *  RecycledNote). */
export interface RecycledNote {
  blocks: number;
  at: string;
}

// One typed progress event of a convergence run (core/convergence.Event) — the
// single protocol every venue speaks (CLI live renderer, `kapi up --json`, the
// server's SSE stream, and this desktop run view). The type and the one fold
// over it are shared with bowrain via @neokapi/status-views.
export type { ConvergenceEvent as ConvergeEvent } from "@neokapi/status-views";

/**
 * Where a project's `kapi up` runs (backend ProjectServer). A recipe with a
 * `server:` block is server-connected: the canonical run executes on the
 * server; the desktop still runs the local engine, so the UI discloses the
 * venue rather than implying a remote run.
 */
export interface ProjectServer {
  connected: boolean;
  url?: string;
  /** Server host (no scheme) — the short label a venue badge renders. */
  host?: string;
  serverURL?: string;
  /** The stream the project reads and writes on. */
  stream?: string;
}

/** A gated (collection, locale) scope still short of its gate after a run. */
export interface ParkedScope {
  locale: string;
  collection?: string;
}

/** Per-locale outcome of a convergence run (cli.ConvergeLocaleResult). */
export interface ConvergeLocaleResult {
  locale: string;
  shippable: boolean;
  /** The weakest state among the locale's scopes: withheld, not_gated,
   *  translated or established. */
  ship_state?: ShipState;
  /** A ship gate matches at least one of the locale's scopes. */
  gated?: boolean;
  parked?: boolean;
  pct?: Record<string, number>;
  failing_checks?: number;
  materialized?: number;
}

/** Structured result of a convergence run (cli.ConvergeOutput). */
export interface ConvergeOutput {
  flow: string;
  passes: number;
  converged: boolean;
  locales: ConvergeLocaleResult[];
  parked_scopes?: ParkedScope[];
  materialized_files?: number;
  /** Translatable source blocks held below translate_after: their translations
   *  were not produced because the source is unsettled. Source-scoped, so it is
   *  one count for every language rather than one per language. */
  blocked_on_source?: number;
  /** The resolved translate_after level the run applied
   *  (none|written|established). */
  translate_after?: string;
  /** Why the run did not converge, when it did not. `source_not_ready` means
   *  every pending locale had nothing producible. */
  stall_reason?: string;
  /** The server run this result is of, with the state the server held after
   *  the pull. Absent for a local run. */
  run?: { id: string; state: string; passes: number; stage?: string };
  /** Whether the app saw the whole of a server run, and what ended the watch
   *  when it did not. Absent for a local run. */
  watch?: { complete: boolean; reason: string; stage?: string; detail?: string };
  /** The translations the pull at the end of a server run could not write
   *  into their files. Every other translation was written. */
  unwritten?: { file: string; block: string; language: string; reason: string }[];
  /** A server run's results were not pulled. */
  pull_skipped?: boolean;
}

/** One skipped file from an extraction request. */
export interface ExtractSkip {
  path: string;
  reason: string;
}

/** Outcome of a project extraction request. */
export interface ExtractResult {
  files: number;
  blocks: number;
  skipped?: ExtractSkip[];
  log: string;
}

/** Outcome of keeping the block cache current (SyncProjectStore). */
export interface StoreSyncResult {
  /** The cache had drifted from the files and was rebuilt. */
  extracted: boolean;
  files: number;
  blocks: number;
  skipped?: ExtractSkip[];
  /** Targets the sync filled from exact content-memory matches. */
  recycled?: number;
}

/** The model a deeper look of a tab would ask (DeeperLookModel). */
export interface DeeperLookModel {
  /** False when nothing names a model; the Overview then offers to connect one. */
  connected: boolean;
  provider?: string;
  model?: string;
}

/** What one deeper look did (DeeperLook). */
export interface DeeperLookResult {
  provider: string;
  model: string;
  /** Suggestions this run recorded new. */
  filed: number;
  /** Blocks the model read, of blocks. */
  asked: number;
  blocks: number;
  /** Tokens the provider reported; 0 when it reported none. */
  tokens: number;
}

/** Outcome of adopting a user/ad-hoc flow into a project recipe. */
export interface AdoptFlowResult {
  name: string;
  /** true when the flow was renamed to avoid a clash with an existing one. */
  renamed: boolean;
}

/** Project-scoped resource handles ("" when none). */
export interface ProjectHandles {
  tabID: string;
  memoryHandle: string;
  termsHandle: string;
}

// --- Helper functions for collections ---

/** Check if a collection is a bare entry (has path, no content). */
export function isBareEntry(c: Collection): boolean {
  return !!c.path && (!c.content || c.content.length === 0);
}

/**
 * Get effective items for a collection: bare entries wrap as a single-item
 * array, and the collection's base is folded into every path, target and item
 * base, so callers see project-relative paths. Mirrors Go's
 * Collection.EffectiveItems.
 */
export function effectiveItems(c: Collection): ContentItem[] {
  const items: ContentItem[] = isBareEntry(c)
    ? [{ path: c.path!, format: c.format, target: c.target }]
    : (c.content ?? []);
  const base = c.base;
  if (!base) return items;
  return items.map((item) => ({
    ...item,
    path: joinBase(base, item.path),
    target: item.target ? joinBase(base, item.target) : item.target,
    base: item.base ? joinBase(base, item.base) : item.base,
  }));
}

/** Prefix a collection-relative path with the collection's base. Mirrors Go's
 * project.JoinBase: an empty or absolute path is left alone. */
function joinBase(base: string, p: string): string {
  if (!p || p.startsWith("/")) return p;
  return base.replace(/\/+$/, "") + "/" + p;
}
