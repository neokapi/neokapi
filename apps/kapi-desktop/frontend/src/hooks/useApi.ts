/**
 * API hooks that bridge the React frontend to the Wails Go backend.
 *
 * In Wails dev/production mode, imports the auto-generated bindings directly.
 * In Storybook/vitest (no Wails runtime), methods return null gracefully.
 */

import type {
  KapiProject,
  TabInfo,
  FlowInfo,
  FlowSpec,
  ToolInfo,
  FormatInfo,
  PluginInfo,
  PluginStatus,
  ProviderConfig,
  DefaultModelInfo,
  AIModelResolution,
  AISetupNeed,
  ExecTrustRequest,
  CheckoutStateNotice,
  StateTransfer,
  AIModelOption,
  AIDetectionResult,
  ProjectFilter,
  ProjectFilters,
  PluginDocsSummary,
  FilterDoc,
  StepDoc,
  BrowsePathRequest,
  CheckRunResult,
  SessionState,
  ProjectStatus,
  KeptConflict,
  DocumentRebase,
  ExtractResult,
  StoreSyncResult,
  OverviewSummary,
  DeeperLookModel,
  DeeperLookResult,
  ReaderFile,
  ReaderRules,
  RulesDecideView,
  KeptRule,
  VenuePreviewAnswer,
  VenuePreviewPart,
  RuleAnswer,
  FormAnswer,
  KeepAsked,
  RuleConsequence,
  RuleDecideResult,
  ConvergenceReport,
  ConvergePlan,
  RunError,
  ProjectServer,
  ReviewContext,
  ReviewLanguage,
  ReviewQueue,
  ReviewUnitDetail,
  ReviewAIActionResult,
  ReviewAIActionKind,
  PreReviewScope,
  AIActivityResult,
  PreReviewResult,
  AdoptFlowResult,
  ProjectHandles,
  RunTraces,
  AgentContextView,
  WorkspaceHome,
  WorkspaceRemoval,
  ContextDigest,
  ContextFeed,
  ContextFeedEntry,
  ContextDecisionRequest,
  ContextResetRequest,
  ContextResetSummary,
  ContextWidenPreview,
  WorkspaceRule,
  ShareView,
  ContextSyncResult,
  AgentHostStatus,
  AgentWiringResult,
  AssistantsView,
  ConnectResult,
  RulesFileView,
  RulesFilesResult,
} from "../types/api";
import type { FlowTrace } from "@neokapi/flow-editor";
import type { AtlasData } from "@neokapi/context-atlas";
import type { ScreenClick } from "../lib/heatmap";

type Backend = Record<string, (...args: unknown[]) => Promise<unknown>>;

let backendModule: Backend | null = null;
let backendLoaded = false;

/**
 * Lazily load the Wails-generated backend bindings.
 * Returns null when bindings aren't available (Storybook, vitest).
 */
async function getBackend(): Promise<Backend | null> {
  if (backendModule) return backendModule;
  if (backendLoaded) return null; // Already tried and failed (Storybook/vitest).

  try {
    // Static literal path (no @vite-ignore): this lets Vite code-split the
    // generated bindings into a real chunk that ships in dist/. The previous
    // @vite-ignore + variable form left it as a bare runtime import that was
    // NOT bundled, so in the production (embedded) build it 404'd — every
    // call() silently returned null and all lists/data showed empty. It only
    // worked under `wails3 dev`, where the dev server serves the source
    // bindings. (Storybook/vitest still resolve the chunk; @wailsio/runtime is
    // mocked in tests, and a missing Wails runtime is handled by callers.)
    backendModule = (await import(
      // @ts-expect-error -- generated JS bindings ship without a .d.ts (TS7016);
      // the module is typed via the `as Backend` cast.
      "../../bindings/github.com/neokapi/neokapi/kapi-desktop/backend/app.js"
    )) as Backend;
    backendLoaded = true;
  } catch {
    // Bindings chunk unavailable — mark as permanently failed.
    backendLoaded = true;
    backendModule = null;
  }

  return backendModule;
}

/**
 * Call a Wails backend method. Returns null when not in Wails.
 */
export async function call<T>(method: string, ...args: unknown[]): Promise<T | null> {
  const b = await getBackend();
  if (!b || typeof b[method] !== "function") {
    return null;
  }
  return b[method](...args) as Promise<T>;
}

// --- Typed API functions ---

export const api = {
  // Project (multi-tab)
  newProject: (name: string, sourceLang: string, targetLangs: string[], savePath?: string) =>
    call<TabInfo>("NewProject", name, sourceLang, targetLangs, savePath ?? ""),
  openProject: (path: string) => call<TabInfo>("OpenProject", path),
  openProjectDialog: () => call<TabInfo>("OpenProjectDialog"),
  createSampleProject: (name: string) => call<TabInfo>("CreateSampleProject", name),
  getSampleInfo: (tabID: string) => call<SampleInfo>("GetSampleInfo", tabID),
  resetSampleProject: (tabID: string) => call<TabInfo>("ResetSampleProject", tabID),
  acknowledgeSampleRevision: (tabID: string) => call<void>("AcknowledgeSampleRevision", tabID),
  browseProjectLocation: () => call<string>("BrowseProjectLocation"),
  closeProject: (tabID: string) => call<void>("CloseProject", tabID),
  listTabs: () => call<TabInfo[]>("ListTabs"),
  setUnsavedTabs: (tabIDs: string[]) => call<void>("SetUnsavedTabs", tabIDs),
  /** Resolves false when the backend's native dialog already asks. */
  acknowledgeClose: () => call<boolean>("AcknowledgeClose"),
  confirmClose: () => call<void>("ConfirmClose"),
  cancelClose: () => call<void>("CancelClose"),
  saveProjectSnapshot: (tabID: string, snapshot: KapiProject, saveAs: boolean) =>
    call<{ tab: TabInfo; name: string }>("SaveProjectSnapshot", tabID, snapshot, saveAs),
  saveProject: (tabID: string) => call<void>("SaveProject", tabID),
  saveProjectAs: (tabID: string, path: string) => call<void>("SaveProjectAs", tabID, path),
  saveProjectDialog: (tabID: string) => call<TabInfo>("SaveProjectDialog", tabID),
  getProject: (tabID: string) => call<KapiProject>("GetProject", tabID),
  updateProject: (tabID: string, project: KapiProject) =>
    call<void>("UpdateProject", tabID, project),
  getProjectPath: (tabID: string) => call<string>("GetProjectPath", tabID),
  getProjectStatus: (tabID: string) => call<ProjectStatus>("GetProjectStatus", tabID),
  runExtract: (tabID: string) => call<ExtractResult>("RunExtract", tabID),
  syncProjectStore: (tabID: string) => call<StoreSyncResult>("SyncProjectStore", tabID),
  /** The Overview of the tab's project: its counts, file rows and suggestions, in one read. */
  overviewSummary: (tabID: string) => call<OverviewSummary>("OverviewSummary", tabID),
  /** Hide the first steps on a project's Overview, for that project on this machine. */
  dismissOverviewSteps: (tabID: string) => call<void>("DismissOverviewSteps", tabID),
  /** The model a deeper look of the tab would ask, and whether one is connected. */
  deeperLookModel: (tabID: string) => call<DeeperLookModel>("DeeperLookModel", tabID),
  /** Read the tab's files with the connected model and file what it proposes. */
  deeperLook: (tabID: string) => call<DeeperLookResult>("DeeperLook", tabID),
  getConvergence: (tabID: string) => call<ConvergenceReport>("GetConvergence", tabID),
  getConvergePlan: (tabID: string) => call<ConvergePlan>("GetConvergePlan", tabID),
  getProjectServer: (tabID: string) => call<ProjectServer>("GetProjectServer", tabID),
  bringUpToDate: (tabID: string) => call<void>("BringUpToDate", tabID),

  // The change service: every edit, check fix and review decision is a change
  // set (kapi.change/v1) sent with the revision the surface read. Each binding
  // takes and returns the contract's JSON as a string; src/lib/changes.ts parses
  // them into the @neokapi/contract-types shapes @neokapi/editor works with.
  readBlocks: (tabID: string, request: string) => call<string>("Read", tabID, request),
  applyChanges: (tabID: string, changeSet: string) => call<string>("Apply", tabID, changeSet),
  describeFormat: (tabID: string, request: string) => call<string>("Describe", tabID, request),
  blockHistory: (tabID: string, request: string) => call<string>("History", tabID, request),
  // A place in its document (kapi.passage/v1), as JSON both ways;
  // src/lib/passages.ts parses it.
  passage: (tabID: string, request: string) => call<string>("Passage", tabID, request),
  documentPicture: (tabID: string, doc: string, id: string) =>
    call<string>("DocumentPicture", tabID, doc, id),
  // The conflicts kapi status lists, with both wordings; a decision is a
  // change set sent through applyChanges, and a translation whose file holds
  // the decided wording has the workspace's copy released.
  getKeptConflicts: (tabID: string) => call<KeptConflict[]>("GetKeptConflicts", tabID),
  releaseKeptWording: (tabID: string, doc: string, locale: string, blocks: string[]) =>
    call<void>("ReleaseKeptWording", tabID, doc, locale, blocks),
  rebaseKeptDocument: (tabID: string, doc: string, edit: string) =>
    call<DocumentRebase>("RebaseKeptDocument", tabID, doc, edit),
  discardKeptDocument: (tabID: string, doc: string, edit: string) =>
    call<void>("DiscardKeptDocument", tabID, doc, edit),
  getWorkspaceDocumentConflicts: () => call<KeptConflict[]>("GetWorkspaceDocumentConflicts"),
  rebaseWorkspaceDocument: (doc: string, edit: string) =>
    call<DocumentRebase>("RebaseWorkspaceDocument", doc, edit),
  discardWorkspaceDocument: (doc: string, edit: string) =>
    call<void>("DiscardWorkspaceDocument", doc, edit),
  applyWorkspaceDocument: (changeSet: string) => call<string>("ApplyWorkspaceDocument", changeSet),

  // Review surface — queue with findings enrichment and per-unit detail.
  /** The unified review queue: every unit awaiting a person across the
   *  project's languages, the source language among them, plus the pending
   *  count per language. */
  reviewQueue: (tabID: string, filter: ProjectFilter) =>
    call<ReviewQueue>("ReviewQueue", tabID, filter),
  /** How many units reviewQueue lists, per language, without reading their findings. */
  reviewCounts: (tabID: string, filter: ProjectFilter) =>
    call<ReviewLanguage[]>("ReviewCounts", tabID, filter),
  getReviewUnit: (tabID: string, locale: string, file: string, key: string) =>
    call<ReviewUnitDetail>("GetReviewUnit", tabID, locale, file, key),
  /** Per-unit AI action (fix-findings | retranslate | explain). Explicit
   * invocation only — the sole review paths that reach a provider. */
  reviewAIAction: (
    tabID: string,
    locale: string,
    file: string,
    key: string,
    action: ReviewAIActionKind,
    instruction: string,
  ) => call<ReviewAIActionResult>("ReviewAIAction", tabID, locale, file, key, action, instruction),
  /** The point and the neighbourhood for one source unit, so the source lane
   *  judges wording against the same context the target lane does. */
  getSourceUnitContext: (tabID: string, file: string, key: string) =>
    call<ReviewContext>("GetSourceUnitContext", tabID, file, key),
  getAIActivity: (limit: number) => call<AIActivityResult>("GetAIActivity", limit),
  clearAIActivity: () => call<void>("ClearAIActivity"),
  runAIPreReview: (tabID: string, locale: string, scope: PreReviewScope) =>
    call<PreReviewResult>("RunAIPreReview", tabID, locale, scope),

  // Session restore
  getSessionState: () => call<SessionState>("GetSessionState"),
  saveSessionState: (state: SessionState) => call<void>("SaveSessionState", state),

  // Flows (scoped to tab)
  listFlows: (tabID: string) => call<FlowInfo[]>("ListFlows", tabID),
  getFlow: (tabID: string, name: string) => call<FlowSpec>("GetFlow", tabID, name),
  saveFlow: (tabID: string, name: string, spec: FlowSpec) =>
    call<void>("SaveFlow", tabID, name, spec),
  // Persist a flow's steps (and inline options) to the recipe on disk.
  saveProjectFlow: (tabID: string, name: string, spec: FlowSpec) =>
    call<void>("SaveProjectFlow", tabID, name, spec),
  // Set (or clear, with "") the project's default flow and write the recipe.
  setDefaultFlow: (tabID: string, name: string) => call<void>("SetDefaultFlow", tabID, name),
  // Rename a flow (moving the default with it) and write the recipe.
  renameProjectFlow: (tabID: string, oldName: string, newName: string) =>
    call<void>("RenameProjectFlow", tabID, oldName, newName),
  deleteFlow: (tabID: string, name: string) => call<void>("DeleteFlow", tabID, name),

  // User flows (ad-hoc, stored in ~/.config/kapi/flows/)
  listUserFlows: () =>
    call<
      Array<{
        id: string;
        name: string;
        description: string;
        source: string;
        step_count: number;
        steps?: string[];
        modified: string;
      }>
    >("ListUserFlows"),
  getUserFlow: (id: string) =>
    call<{ id: string; name: string; description: string; source: string; steps: unknown[] }>(
      "GetUserFlow",
      id,
    ),
  saveUserFlow: (req: { id: string; name: string; description: string; steps: unknown[] }) =>
    call<void>("SaveUserFlow", req),
  deleteUserFlow: (id: string) => call<void>("DeleteUserFlow", id),
  copyBuiltInFlow: (builtInID: string, newName: string) =>
    call<string>("CopyBuiltInFlow", builtInID, newName),
  openFlowFileDialog: () =>
    call<{ id: string; name: string; description: string; source: string; steps: unknown[] }>(
      "OpenFlowFileDialog",
    ),
  saveFlowFileDialog: (name: string, steps: unknown[]) =>
    call<void>("SaveFlowFileDialog", name, steps),

  // Checks (scoped to tab) — runs content checks over the project's files. A
  // finding's fix is a change operation sent through applyChanges. See
  // backend/checks.go.
  runChecks: (tabID: string, filter: ProjectFilter) =>
    call<CheckRunResult>("RunChecks", tabID, filter),
  /** The run Home makes by itself when it first shows a project. */
  runFirstChecks: (tabID: string, filter: ProjectFilter) =>
    call<CheckRunResult>("RunFirstChecks", tabID, filter),
  /** The last checks run over every file and target language, the Overview's findings. */
  lastProjectChecks: (tabID: string) => call<CheckRunResult>("LastProjectChecks", tabID),

  // One file's blocks, the findings on them in every language and the rules for
  // its original, the rules alone for text in a language, and every fix at once.
  // See backend/reader.go.
  readerFile: (tabID: string, relPath: string) => call<ReaderFile>("ReaderFile", tabID, relPath),
  readerRules: (tabID: string, relPath: string, language: string) =>
    call<ReaderRules>("ReaderRules", tabID, relPath, language),
  fixFile: (tabID: string, relPath: string) => call<ReaderFile>("FixFile", tabID, relPath),

  // Runner (scoped to tab)
  runFlow: (tabID: string, name: string, inputPaths: string[], targetLangs: string[]) =>
    call<void>("RunFlow", tabID, name, inputPaths, targetLangs),
  cancelProjectRun: (tabID: string) => call<void>("CancelProjectRun", tabID),
  cancelRun: () => call<void>("CancelRun"),
  getRunState: () => call<string>("GetRunState"),
  getRunEvents: () => call<unknown[]>("GetRunEvents"),
  /**
   * The classified failure of the most recent run, or null when the last run
   * succeeded. Coverage is derived from files and cannot express "the run that
   * was supposed to write these files failed", so the home surfaces read this
   * to avoid presenting a failed catch-up as convergence.
   */
  getProjectLastRunError: (tabID: string) => call<RunError>("GetProjectLastRunError", tabID),

  // Tools
  listTools: () => call<ToolInfo[]>("ListTools"),
  listProjectTools: (tabID: string) => call<ToolInfo[]>("ListProjectTools", tabID),
  validateProjectFlows: (tabID: string) =>
    call<Array<{ flow_name: string; step_tool: string; source: string }>>(
      "ValidateProjectFlows",
      tabID,
    ),
  getToolSchema: (name: string) => call<unknown>("GetToolSchema", name),
  listFormats: () => call<FormatInfo[]>("ListFormats"),
  getFormatSchema: (name: string) => call<unknown>("GetFormatSchema", name),
  detectFormat: (path: string) => call<string>("DetectFormat", path),

  // Locales
  getAllLocales: () => call<Array<{ code: string; display_name: string }>>("GetAllLocales"),
  getKnownLocales: () => call<Array<{ code: string; display_name: string }>>("GetKnownLocales"),

  // Presets
  listPresets: () => call<Array<{ name: string; description: string }>>("ListPresets"),
  detectPreset: (tabID: string) => call<string>("DetectPreset", tabID),
  applyPreset: (tabID: string, presetName: string) =>
    call<KapiProject>("ApplyPreset", tabID, presetName),
  listFormatPresets: (format: string) =>
    call<
      Array<{
        name: string;
        description: string;
        format: string;
        config?: Record<string, unknown>;
        source?: string;
      }>
    >("ListFormatPresets", format),
  saveFormatPreset: (format: string, name: string, config: Record<string, unknown>) =>
    call<void>("SaveFormatPreset", format, name, config),
  deleteFormatPreset: (format: string, name: string) =>
    call<void>("DeleteFormatPreset", format, name),
  listAllFormatPresets: (format: string) =>
    call<
      Array<{
        name: string;
        description: string;
        format: string;
        config?: Record<string, unknown>;
        source?: string;
      }>
    >("ListAllFormatPresets", format),
  renderFormatConfig: (format: string, config: Record<string, unknown>, outputFormat: string) =>
    call<string>("RenderFormatConfig", format, config, outputFormat),
  runFormatReader: (format: string, filePath: string, config: Record<string, unknown>) =>
    call<
      Array<{
        type: string;
        id: string;
        summary: string;
        source_text?: string;
        properties?: Record<string, string>;
      }>
    >("RunFormatReader", format, filePath, config),
  runFormatReaderDialog: (format: string, config: Record<string, unknown>) =>
    call<
      Array<{
        type: string;
        id: string;
        summary: string;
        source_text?: string;
        properties?: Record<string, string>;
      }>
    >("RunFormatReaderDialog", format, config),

  // Plugin docs — summary lists available IDs; individual docs fetched on demand
  getPluginDocsSummary: () => call<PluginDocsSummary>("GetPluginDocs"),
  getFilterDoc: (filterID: string) => call<FilterDoc>("GetFilterDoc", filterID),
  getStepDoc: (stepID: string) => call<StepDoc>("GetStepDoc", stepID),

  // Plugins
  checkProjectPlugins: (tabID: string) => call<PluginStatus>("CheckProjectPlugins", tabID),
  listPlugins: () => call<PluginInfo[]>("ListPlugins"),
  searchPlugins: (query: string) => call<unknown[]>("SearchPlugins", query),
  listAvailablePlugins: () => call<unknown[]>("ListAvailablePlugins"),
  installPlugin: (name: string) => call<void>("InstallPlugin", name),
  updatePlugin: (name: string) => call<void>("UpdatePlugin", name),
  removePlugin: (name: string) => call<void>("RemovePlugin", name),
  checkPluginUpdates: () => call<unknown[]>("CheckPluginUpdates"),

  // Credentials
  listProviders: () => call<ProviderConfig[]>("ListProviders"),
  listProviderTypes: () =>
    call<
      Array<{
        name: string;
        label: string;
        local: boolean;
        keyless: boolean;
        subscription?: boolean;
      }>
    >("ListProviderTypes"),
  saveProvider: (req: unknown) => call<ProviderConfig>("SaveProvider", req),
  deleteProvider: (id: string) => call<void>("DeleteProvider", id),
  testProvider: (id: string) => call<boolean>("TestProvider", id),
  /** Mark a credential as the default for its provider (when several are saved). */
  setProviderDefault: (id: string) => call<void>("SetProviderDefault", id),

  // Active Filter — per-project saved filters (collections + glob + languages).
  getProjectFilters: (tabID: string) => call<ProjectFilters>("GetProjectFilters", tabID),
  saveProjectFilter: (tabID: string, filter: ProjectFilter) =>
    call<ProjectFilter>("SaveProjectFilter", tabID, filter),
  deleteProjectFilter: (tabID: string, id: string) => call<void>("DeleteProjectFilter", tabID, id),
  setActiveFilter: (tabID: string, id: string) => call<void>("SetActiveFilter", tabID, id),

  // AI models — the shared default provider+model (ai.provider/ai.model), the
  // model-first catalog, and the run-time prompt check.
  getDefaultModel: () => call<DefaultModelInfo>("GetDefaultModel"),
  /**
   * The provider/model a run of this project will actually use, and which layer
   * decided it — recipe locale preset, recipe project preset, the shared `ai.*`
   * app config (`kapi models setup` / `kapi models default`), or the built-in
   * fallback. Resolved by the same host.EffectiveAIModel the CLI reads, so the
   * displayed model cannot drift from the one that runs.
   */
  getEffectiveModel: (tabID: string, locale = "") =>
    call<AIModelResolution>("GetEffectiveModel", tabID, locale),
  /** Persist the default model; provider "" infers it from the model name. */
  setDefaultModel: (model: string, provider: string) =>
    call<void>("SetDefaultModel", model, provider),
  listAIModels: () => call<AIModelOption[]>("ListAIModels"),
  /** What a run needs before its AI steps can run. opts is the provider,
   * credential or model the run is started with (none by default). */
  checkAISetup: (
    tabID: string,
    flowName: string,
    opts: { provider?: string; credential?: string; model?: string } = {},
  ) => call<AISetupNeed>("CheckAISetup", tabID, flowName, opts),
  /** Detect the machine's AI options (Claude Code binary, Ollama server,
   * env keys, saved credentials) — instant and offline. */
  detectAIProviders: () => call<AIDetectionResult>("DetectAIProviders"),
  /** Persist a provider (with optional model — provider default when "") as
   * the app-level AI default the runner and review AI read. */
  selectAIProvider: (providerID: string, model: string) =>
    call<void>("SelectAIProvider", providerID, model),

  // Files
  matchContent: (tabID: string) =>
    call<
      Array<{
        path: string;
        format: string;
        relative: string;
        /** The effective glob, with a collection `base:` already folded in. */
        pattern: string;
        collection: string;
        /** The recipe entry this file came from — the join a surface uses. */
        collection_index: number;
        item_index: number;
      }>
    >("MatchContent", tabID),
  getBasePath: (tabID: string) => call<string>("GetBasePath", tabID),
  isEmptyProject: (tabID: string) => call<boolean>("IsEmptyProject", tabID),
  listProjectFiles: (tabID: string) =>
    call<
      Array<{
        path: string;
        relative: string;
        format: string;
        size: number;
        is_dir: boolean;
        context?: boolean;
      }>
    >("ListProjectFiles", tabID),
  applyTemplate: (tabID: string, template: string) => call<void>("ApplyTemplate", tabID, template),
  copyFileToProject: (tabID: string, srcPath: string, destDir: string) =>
    call<string>("CopyFileToProject", tabID, srcPath, destDir),
  addFilesDialog: (tabID: string, destDir: string) =>
    call<string[]>("AddFilesDialog", tabID, destDir),
  // Generic file/folder browse used by schema-form path widgets.
  // Returns the chosen path, "" when the user cancels, or null outside Wails.
  browsePath: (req: BrowsePathRequest) => call<string>("BrowsePath", req),

  // The workspace: every project this machine account works on, registered by
  // whichever surface ran kapi in it.
  listWorkspaceProjects: () => call<WorkspaceHome>("ListWorkspaceProjects"),
  /** What removing a project will delete, for the confirmation. */
  workspaceRemovalFor: (key: string) => call<WorkspaceRemoval>("WorkspaceRemovalFor", key),
  /** Remove a project and the context the workspace holds for it. */
  forgetWorkspaceProject: (key: string) => call<void>("ForgetWorkspaceProject", key),
  /** Open a project no checkout on this machine carries, on its context alone. */
  openWorkspaceContext: (key: string) => call<TabInfo>("OpenWorkspaceContext", key),
  /** The rules a person applied to every project in the workspace, oldest first. */
  workspaceRules: () => call<WorkspaceRule[]>("WorkspaceRules"),

  // Where a project's context reaches: this machine, or a Bowrain server.
  /** The Share page: the rung, the place, the counts and the last sync. */
  shareView: (tabID: string) => call<ShareView>("ShareView", tabID),
  /** Pull and push the tab's project's context, as `kapi context sync` does. */
  syncProjectContext: (tabID: string) => call<ContextSyncResult>("SyncProjectContext", tabID),
  /** The question the tab's project's commands need answered before a run; null when none. */
  pendingExecTrust: (tabID: string) => call<ExecTrustRequest | null>("PendingExecTrust", tabID),
  /** Record that the person allows the project's commands as the request with this digest showed them. */
  approveExecTrust: (tabID: string, digest: string) =>
    call<void>("ApproveExecTrust", tabID, digest),
  /** The one-time lines about the tab's checkout state nobody has been shown, with the transfer each offers. */
  pendingCheckoutState: (tabID: string) =>
    call<CheckoutStateNotice[] | null>("PendingCheckoutState", tabID),
  /** Record that the dialog showed the person these lines. */
  markCheckoutStateShown: (tabID: string, names: string[]) =>
    call<void>("MarkCheckoutStateShown", tabID, names),
  /** Take the transfer a line offers, as the dialog showed it (digest). */
  applyCheckoutStateTransfer: (
    tabID: string,
    name: string,
    digest: string,
    removeSource: boolean,
  ) => call<StateTransfer>("ApplyCheckoutStateTransfer", tabID, name, digest, removeSource),

  // What an assistant reads: the connection per host, and the rules files.
  /** The assistants the tab's project can be connected to, and whether each is. */
  agentHosts: (tabID: string) => call<AgentHostStatus[]>("AgentHosts", tabID),
  /** Connect one assistant: the files `kapi init` writes, or Claude Desktop's own file. */
  connectAgentHost: (tabID: string, host: string) =>
    call<AgentWiringResult>("ConnectAgentHost", tabID, host),
  /** The Assistants page: each assistant's connection, the rules count, the newest sessions. */
  assistantsView: (tabID: string) => call<AssistantsView>("AssistantsView", tabID),
  /** Connect one assistant as `kapi connect <host>` does. */
  connectAssistant: (tabID: string, host: string) =>
    call<ConnectResult>("ConnectAssistant", tabID, host),
  /** The rules files kapi writes for the tab's project, with each section as written now. */
  rulesFiles: (tabID: string) => call<RulesFileView[]>("RulesFiles", tabID),
  /** Write the tab's project's rules files. */
  writeRulesFiles: (tabID: string) => call<RulesFilesResult>("WriteRulesFiles", tabID),

  /** The resolved context for one file, as an agent receives it. */
  agentContextAt: (tabID: string, path: string, limit: number) =>
    call<AgentContextView>("AgentContextAt", tabID, path, limit),
  /** The values one context dimension can take in the open project. */
  contextOptions: (tabID: string, dimension: string) =>
    call<Array<{ value: string; label?: string; count?: number }>>(
      "ContextOptions",
      tabID,
      dimension,
    ),

  // Context operations: what a person and the agents beside them have
  // recorded, and the decisions made on it. Reads fold the workspace's
  // operation log; every decision goes through the host's own policy.
  /** The whole workspace's feed, or one project's when a key is given. */
  contextFeed: (projectKey: string, limit: number) =>
    call<ContextFeed>("ContextFeed", projectKey, limit),
  /** What each project's digest holds that the person has not seen. */
  /** Make a candidate binding, with whatever edit and widening was asked for. */
  keepContextSuggestion: (req: ContextDecisionRequest) =>
    call<ContextFeedEntry>("KeepContextSuggestion", req),
  /** Drop a suggestion, or a rule in force, which takes it back out of the stores. */
  dropContextSuggestion: (req: ContextDecisionRequest) =>
    call<ContextFeedEntry>("DropContextSuggestion", req),
  /** What a reset would set aside, for the confirmation read first. */
  contextResetScope: (req: ContextResetRequest) =>
    call<ContextResetSummary>("ContextResetScope", req),
  /** Reset the project's context to before a session, a date or an operation. */
  resetContext: (req: ContextResetRequest) => call<ContextResetSummary>("ResetContext", req),
  /** Where a rule would answer once widened. */
  contextWidenReach: (projectKey: string, id: string, to: string) =>
    call<ContextWidenPreview>("ContextWidenReach", projectKey, id, to),
  /** Move an established rule to a broader point. */
  widenContextRule: (req: ContextDecisionRequest) =>
    call<ContextFeedEntry>("WidenContextRule", req),
  /** The rules and suggestions of the tab's project; `since` empty reads the marker. */
  projectContextDigest: (tabID: string, since: string) =>
    call<ContextDigest>("ProjectContextDigest", tabID, since),
  /** The questions `kapi rules` asks about the tab's project, one per suggestion. */
  rulesDecideView: (tabID: string) => call<RulesDecideView>("RulesDecideView", tabID),
  /** The rules in force in the tab's project that name who kept them. */
  keptRules: (tabID: string) => call<KeptRule[]>("KeptRules", tabID),
  /** One part of the tab's project as the Bowrain server its recipe connects to shows it. */
  venuePreview: (tabID: string, part: VenuePreviewPart, item = "") =>
    call<VenuePreviewAnswer>("VenuePreview", tabID, part, item),
  /**
   * Record one answer: keep (with the form a kept name writes, empty for the
   * suggestion's own), drop (Not a rule) or later. `id` names the suggestion,
   * or the side of a disagreement a keep chooses. `forms` is what the person
   * answered about the other forms of its words that they were shown.
   */
  decideRule: (
    tabID: string,
    id: string,
    answer: RuleAnswer,
    form: string,
    revision = "",
    forms?: FormAnswer,
  ) =>
    call<RuleDecideResult>(
      "DecideRule",
      tabID,
      id,
      answer,
      form,
      revision,
      forms?.word_forms ?? null,
      forms?.exact ?? false,
    ),
  /** What a keep does that its question does not state. */
  rulesDecideConsequence: (tabID: string, { id, form, word_forms }: KeepAsked) =>
    call<RuleConsequence>("RulesDecideConsequence", tabID, id, form, word_forms ?? null),
  /** The atlas of the tab's project: rules, terms and content on their axes, over time. */
  projectContextAtlas: (tabID: string) => call<AtlasData>("ProjectContextAtlas", tabID),
  /** Record that the person looked now; returns the marker it replaced. */
  markProjectContextDigestSeen: (tabID: string) =>
    call<string>("MarkProjectContextDigestSeen", tabID),
  /** Keep a group of suggestions in one step. */
  keepContextGroup: (projectKey: string, ids: string[]) =>
    call<number>("KeepContextGroup", projectKey, ids),
  /** Settle a conflict: set the rivals aside and keep the chosen rule. */
  chooseContextSide: (req: ContextDecisionRequest) =>
    call<ContextFeedEntry>("ChooseContextSide", req),

  // Settings
  getSettings: () =>
    call<{
      theme: string;
      ui_language?: string;
      samples_dismissed?: boolean;
      start_here_dismissed?: boolean;
    }>("GetSettings"),
  saveSettings: (s: Record<string, unknown>) => call<void>("SaveSettings", s),
  // Usage data shares its answer with the kapi command line, in the kapi
  // configuration file rather than in the app's settings.json.
  /** Whether a yes would send anything, and whether there is one. */
  getTelemetry: () => call<{ available: boolean; on: boolean }>("GetTelemetry"),
  setTelemetryEnabled: (enabled: boolean) => call<void>("SetTelemetryEnabled", enabled),
  /** Send what waits from earlier. Returns whether to show the question now. */
  startTelemetry: () => call<boolean>("StartTelemetry"),
  reportUsage: (event: string, fields: Record<string, string>) =>
    call<void>("ReportUsage", event, fields),
  reportClick: (click: ScreenClick) => call<void>("ReportClick", click),
  dismissSamples: () => call<void>("DismissSamples"),
  /** Hide the home's Start here steps; Settings brings them back. */
  dismissStartHere: () => call<void>("DismissStartHere"),
  restoreStartHere: () => call<void>("RestoreStartHere"),
  getTheme: () => call<string>("GetTheme"),
  setTheme: (theme: string) => call<void>("SetTheme", theme),
  getUILanguage: () => call<string>("GetUILanguage"),
  setUILanguage: (lang: string) => call<void>("SetUILanguage", lang),

  // Recovery
  recoverResource: (path: string) => call<string>("RecoverResource", path),

  // Project resource handles
  getProjectMemoryHandle: (tabID: string) => call<string>("GetProjectMemoryHandle", tabID),
  getProjectTermsHandle: (tabID: string) => call<string>("GetProjectTermsHandle", tabID),
  getProjectHandles: (tabID: string) => call<ProjectHandles>("GetProjectHandles", tabID),

  // Adopt a user/ad-hoc flow into the active project's recipe.
  adoptUserFlowIntoProject: (tabID: string, flowID: string) =>
    call<AdoptFlowResult>("AdoptUserFlowIntoProject", tabID, flowID),

  // content memory
  listNamedMemories: () =>
    call<Array<{ name: string; path: string; size: number; modified: string }>>(
      "ListNamedMemories",
    ),
  getMemoryStats: (handle: string) =>
    call<{ count: number; path: string }>("GetMemoryStats", handle),
  getMemoryLocaleStats: (handle: string) =>
    call<Array<{ locale: string; count: number }>>("GetMemoryLocaleStats", handle),
  getMemoryActivityStats: (handle: string) =>
    call<Array<{ date: string; count: number }>>("GetMemoryActivityStats", handle),
  openMemory: (path: string) => call<string>("OpenMemory", path),
  openMemoryDialog: () => call<string>("OpenMemoryDialog"),
  createMemory: (path: string) => call<string>("CreateMemory", path),
  createNamedMemory: (name: string) => call<string>("CreateNamedMemory", name),
  closeMemory: (handle: string) => call<void>("CloseMemory", handle),
  searchMemoryEntries: (
    handle: string,
    query: string,
    anyLocale: string,
    requireLocale: string,
    offset: number,
    limit: number,
  ) => call<unknown>("SearchMemoryEntries", handle, query, anyLocale, requireLocale, offset, limit),
  getMemoryEntry: (handle: string, id: string) => call<unknown>("GetMemoryEntry", handle, id),
  addMemoryEntry: (handle: string, req: unknown) => call<void>("AddMemoryEntry", handle, req),
  updateMemoryEntry: (handle: string, req: unknown) => call<void>("UpdateMemoryEntry", handle, req),
  deleteMemoryEntry: (handle: string, id: string) => call<void>("DeleteMemoryEntry", handle, id),
  deleteMemoryEntries: (handle: string, ids: string[]) =>
    call<void>("DeleteMemoryEntries", handle, ids),
  lookupMemory: (handle: string, req: unknown) => call<unknown[]>("LookupMemory", handle, req),
  annotateEntities: (handle: string, req: unknown) =>
    call<unknown>("AnnotateEntities", handle, req),
  getMemoryFacets: (handle: string) => call<unknown>("GetMemoryFacets", handle),
  getMemoryFacetsFiltered: (
    handle: string,
    query: string,
    anyLocale: string,
    requireLocale: string,
    filter: unknown,
  ) => call<unknown>("GetMemoryFacetsFiltered", handle, query, anyLocale, requireLocale, filter),
  searchMemoryEntriesFiltered: (
    handle: string,
    query: string,
    anyLocale: string,
    requireLocale: string,
    filter: unknown,
    offset: number,
    limit: number,
  ) =>
    call<unknown>(
      "SearchMemoryEntriesFiltered",
      handle,
      query,
      anyLocale,
      requireLocale,
      filter,
      offset,
      limit,
    ),
  listMemoryImportSessions: (handle: string) => call<unknown[]>("ListMemoryImportSessions", handle),
  getMemoryImportSession: (handle: string, sessionID: string) =>
    call<unknown>("GetMemoryImportSession", handle, sessionID),
  deleteMemoryImportSession: (handle: string, sessionID: string) =>
    call<void>("DeleteMemoryImportSession", handle, sessionID),

  // Terms
  listNamedTerms: () =>
    call<Array<{ name: string; path: string; size: number; modified: string }>>("ListNamedTerms"),
  getTermsStats: (handle: string) => call<{ count: number }>("GetTermsStats", handle),
  getTermsLocaleStats: (handle: string) =>
    call<Array<{ locale: string; count: number }>>("GetTermsLocaleStats", handle),
  getTermsActivityStats: (handle: string) =>
    call<Array<{ date: string; count: number }>>("GetTermsActivityStats", handle),
  openTerms: (path: string) => call<string>("OpenTerms", path),
  openTermsDialog: () => call<string>("OpenTermsDialog"),
  createTerms: (path: string) => call<string>("CreateTerms", path),
  createNamedTerms: (name: string) => call<string>("CreateNamedTerms", name),
  closeTerms: (handle: string) => call<void>("CloseTerms", handle),
  searchTerms: (
    handle: string,
    query: string,
    srcLocale: string,
    tgtLocale: string,
    offset: number,
    limit: number,
  ) => call<unknown>("SearchTerms", handle, query, srcLocale, tgtLocale, offset, limit),
  getConcept: (handle: string, id: string) => call<unknown>("GetConcept", handle, id),
  addConcept: (handle: string, req: unknown) => call<void>("AddConcept", handle, req),
  updateConcept: (handle: string, req: unknown) => call<void>("UpdateConcept", handle, req),
  deleteConcept: (handle: string, id: string) => call<void>("DeleteConcept", handle, id),
  deleteConcepts: (handle: string, ids: string[]) => call<void>("DeleteConcepts", handle, ids),

  // Inspect — returns the editor ContentTree (as JSON) for a project content
  // file, the structure the PreviewKit (DocumentViewer) renders. The annotated
  // variant additionally carries source-anchored term / brand / check overlays.
  // See backend/inspect.go.
  inspectFile: (tabID: string, filePath: string) => call<string>("InspectFile", tabID, filePath),
  inspectFileAnnotated: (tabID: string, filePath: string) =>
    call<string>("InspectFileAnnotated", tabID, filePath),
  // The file as the next merge will write it for a locale: the same reader,
  // writer and recipe configuration `kapi merge` materializes with. An empty
  // locale returns the source file.
  writtenBackFile: (tabID: string, filePath: string, locale: string) =>
    call<string>("WrittenBackFile", tabID, filePath, locale),
  // Archive (ZIP/TAR/TAR.GZ) container support — list inner entries and preview
  // one of them (the desktop equivalent of the `archive.zip!entry` locator).
  listArchiveEntries: (filePath: string) =>
    call<Array<{ name: string; format: string; size: number }>>("ListArchiveEntries", filePath),
  inspectArchiveEntry: (tabID: string, archivePath: string, entry: string) =>
    call<string>("InspectArchiveEntry", tabID, archivePath, entry),
  // Reads a media file (image/audio/video) from disk and returns a base64 data:
  // URL the DocumentViewer can render directly. The path is a tree media node's URI.
  mediaDataURL: (path: string) => call<string>("MediaDataURL", path),

  // Preview
  previewFlow: (
    tabID: string,
    flowName: string,
    sampleText: string,
    sourceLang: string,
    targetLang: string,
  ) => call<unknown>("PreviewFlow", tabID, flowName, sampleText, sourceLang, targetLang),

  // Trace
  /** The last run's retained traces (null before any run). */
  listRunTraces: () => call<RunTraces>("ListRunTraces"),
  /**
   * A trace retained from the last run: the last completed file's with no
   * arguments, else the named input file's (its newest locale pass unless one
   * is given). Null when nothing retained matches.
   */
  getProjectLastTrace: (tabID: string, filePath: string, locale: string) =>
    call<FlowTrace>("GetProjectLastTrace", tabID, filePath, locale),

  // Outputs — generated target files per source file in a content collection.
  listOutputs: (tabID: string) => call<Record<string, OutputFileInfo[]>>("ListOutputs", tabID),
  inspectOutput: (tabID: string, relative: string) =>
    call<string>("InspectOutput", tabID, relative),

  // System
  getVersion: () => call<VersionInfo>("GetVersion"),
  getHomeDir: () => call<string>("GetHomeDir"),
} as const;

export interface SampleInfo {
  is_sample: boolean;
  name?: string;
  display_name?: string;
  on_disk_revision: number;
  current_revision: number;
  upgrade_available: boolean;
}

export interface VersionInfo {
  version: string;
  commit: string;
  build_date: string;
}

export interface OutputFileInfo {
  lang: string;
  path: string;
  relative: string;
  format?: string;
  exists: boolean;
  size: number;
  mod_time?: string;
}

export type Api = typeof api;
