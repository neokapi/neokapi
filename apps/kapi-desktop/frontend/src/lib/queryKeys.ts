import type { ProjectFilter } from "../types/api";

/**
 * Query-key factory for Kapi Desktop react-query usage.
 *
 * Centralising the keys keeps invalidation (`hooks/useInvalidateOnEvent`) and
 * the query sites in agreement — a Wails event names the domain to invalidate,
 * and the components read the same key here.
 *
 * Keys are grouped by domain. Tab-scoped data includes the tab id so switching
 * tabs reads the correct cache entry.
 */
export const qk = {
  // Formats / filter docs
  formats: () => ["formats"] as const,
  formatSchema: (name: string) => ["formats", "schema", name] as const,
  formatPresets: (name: string) => ["formats", "presets", name] as const,
  formatPresetsAll: (name: string) => ["formats", "presets-all", name] as const,
  pluginDocsSummary: () => ["plugin-docs", "summary"] as const,
  filterDoc: (id: string) => ["plugin-docs", "filter", id] as const,
  stepDoc: (id: string) => ["plugin-docs", "step", id] as const,

  // Tools
  tools: () => ["tools"] as const,
  projectTools: (tabID: string) => ["tools", "project", tabID] as const,
  toolSchema: (name: string) => ["tools", "schema", name] as const,

  // The last run's retained traces; the whole family is invalidated by a run event
  runTraces: () => ["run-traces"] as const,
  runTrace: (tabID: string, filePath: string, locale: string) =>
    ["run-traces", tabID, "trace", filePath, locale] as const,

  // Flows (project-scoped + user/ad-hoc)
  flows: (tabID: string) => ["flows", tabID] as const,
  flow: (tabID: string, name: string) => ["flows", tabID, name] as const,
  userFlows: () => ["user-flows"] as const,
  userFlow: (id: string) => ["user-flows", id] as const,

  // Plugins
  plugins: () => ["plugins"] as const,
  availablePlugins: () => ["plugins", "available"] as const,
  pluginUpdates: () => ["plugins", "updates"] as const,

  // Credentials / AI providers + models
  providers: () => ["providers"] as const,
  providerTypes: () => ["providers", "types"] as const,
  /** Combined AI-model bundle (providers + types + catalog + default + detection). */
  aiModelData: () => ["ai", "model-data"] as const,
  /** The provider/model a run will actually use, per (project, locale) scope. */
  effectiveModel: (tabID: string, locale: string) =>
    ["ai", "effective-model", tabID, locale] as const,
  defaultModel: () => ["ai", "default-model"] as const,
  aiModels: () => ["ai", "models"] as const,
  aiDetection: () => ["ai", "detection"] as const,

  // Locales
  allLocales: () => ["locales", "all"] as const,
  knownLocales: () => ["locales", "known"] as const,

  // Presets
  presets: () => ["presets"] as const,

  // Project content / outputs
  projectFiles: (tabID: string) => ["project-files", tabID] as const,
  matchContent: (tabID: string) => ["project-content", tabID] as const,
  outputs: (tabID: string) => ["outputs", tabID] as const,

  // content memory
  namedMemories: () => ["tm", "named"] as const,
  memoryStats: (handle: string) => ["tm", "stats", handle] as const,
  memoryLocaleStats: (handle: string) => ["tm", "locale-stats", handle] as const,
  memoryActivityStats: (handle: string) => ["tm", "activity-stats", handle] as const,

  // Terms
  namedTerms: () => ["terms", "named"] as const,
  termsStats: (handle: string) => ["terms", "stats", handle] as const,
  termsLocaleStats: (handle: string) => ["terms", "locale-stats", handle] as const,
  termsActivityStats: (handle: string) => ["terms", "activity-stats", handle] as const,

  // Settings / system
  settings: () => ["settings"] as const,
  workspaceProjects: () => ["workspace-projects"] as const,
  /** The rules a person applied to every project in the workspace. */
  workspaceRules: () => ["workspace-rules"] as const,
  /** What removing one project from the workspace will delete. */
  workspaceRemoval: (key: string) => ["workspace-removal", key] as const,
  /** The resolved context for one file, as an agent receives it. */
  agentContext: (tabID: string, path: string) => ["agent-context", tabID, path] as const,
  /** A tab's Assistants page. */
  assistants: (tabID: string) => ["assistants", tabID] as const,
  /** Which assistants a tab's project is connected to. */
  agentHosts: (tabID: string) => ["agent-hosts", tabID] as const,
  /** The rules files kapi writes for a tab's project, with their sections. */
  rulesFiles: (tabID: string) => ["rules-files", tabID] as const,
  /** The Share page of a tab: the rung, the place and how far apart it stands. */
  shareView: (tabID: string) => ["share-view", tabID] as const,
  /** Recorded context operations: the workspace's, or one project's. */
  contextFeed: (projectKey: string) => ["context-feed", projectKey] as const,
  /** The digest of the project a tab holds, read from one instant. */
  projectContextDigest: (tabID: string, since: string) => ["context-digest", tabID, since] as const,
  /** The questions Decide asks about the project a tab holds. */
  rulesDecide: (tabID: string) => ["rules-decide", tabID] as const,
  /** What keeping a name with a form the person typed does. */
  rulesDecideConsequence: (tabID: string, id: string, form: string) =>
    ["rules-decide", tabID, "consequence", id, form] as const,
  /** The atlas of the project a tab holds. */
  projectContextAtlas: (tabID: string) => ["context-atlas", tabID] as const,
  /** Where one rule would answer once widened. */
  contextWidenReach: (projectKey: string, id: string, to: string) =>
    ["context-widen-reach", projectKey, id, to] as const,
  /** What resetting to before a point would set aside. */
  contextResetScope: (projectKey: string, before: string) =>
    ["context-reset-scope", projectKey, before] as const,
  /** The values one context dimension can take in a project. */
  contextOptions: (tabID: string, dimension: string) =>
    ["context-options", tabID, dimension] as const,
  version: () => ["version"] as const,
  homeDir: () => ["home-dir"] as const,

  // Voice — the profile resolved at every point the recipe declares
  projectVoice: (tabID: string) => ["project-voice", tabID] as const,
  /** The values each constrained profile field accepts. */
  voiceFieldValues: () => ["voice", "field-values"] as const,
  voiceStarterPacks: () => ["voice", "starter-packs"] as const,
  /** The axes, channels and profiles the open recipe can name. */
  recipeGovernance: (tabID: string) => ["recipe-governance", tabID] as const,
  /** Every coordinate point the recipe declares, and what governs there. */
  projectPoints: (tabID: string) => ["project-points", tabID] as const,
  /** The channel map: where content sits, and what governs and how much. */
  channelMap: (tabID: string) => ["channel-map", tabID] as const,

  // Project model / handles
  project: (tabID: string) => ["project", tabID] as const,
  projectHandles: (tabID: string) => ["project-handles", tabID] as const,

  // Project state / convergence / review
  projectStatus: (tabID: string) => ["project-status", tabID] as const,
  keptConflicts: (tabID: string) => ["project-status", tabID, "conflicts"] as const,
  workspaceDocumentConflicts: () => ["workspace", "document-conflicts"] as const,
  convergence: (tabID: string) => ["convergence", tabID] as const,
  convergePlan: (tabID: string) => ["converge-plan", tabID] as const,
  projectServer: (tabID: string) => ["project-server", tabID] as const,
  projectFilters: (tabID: string) => ["project-filters", tabID] as const,
  extractResult: (tabID: string) => ["extract-result", tabID] as const,
  storeSync: (tabID: string) => ["store-sync", tabID] as const,
  overviewSummary: (tabID: string) => ["overview-summary", tabID] as const,
  keptRules: (tabID: string) => ["kept-rules", tabID] as const,
  deeperLookModel: (tabID: string) => ["ai", "deeper-look-model", tabID] as const,
  /** What is found in a file, and the rules there for text in each language. */
  readerFile: (tabID: string, relPath: string) => ["reader-file", tabID, relPath] as const,
  documentFormat: (tabID: string, doc: string) => ["document-format", tabID, doc] as const,
  checks: (tabID: string, filterID: string) => ["checks", tabID, filterID] as const,

  // Places read in their documents, by request.
  passages: (tabID: string) => ["passages", tabID] as const,
  /** Pictures out of the files of the project, by document and id. */
  pictures: (tabID: string) => ["pictures", tabID] as const,
  reviewQueue: (tabID: string) => ["review-queue", tabID] as const,
  /** Under reviewQueue, so whatever moves the list moves its counts. */
  reviewCounts: (tabID: string, filter: ProjectFilter | null) =>
    ["review-queue", tabID, "counts", filter] as const,
  reviewUnits: (tabID: string) => ["review-unit", tabID] as const,
  reviewUnit: (tabID: string, locale: string, file: string, key: string) =>
    ["review-unit", tabID, locale, file, key] as const,

  // Inspect / preview / archives
  inspectFile: (tabID: string, filePath: string, annotated: boolean) =>
    ["inspect", tabID, filePath, annotated] as const,
  inspectArchiveEntry: (tabID: string, archivePath: string, entry: string) =>
    ["inspect-archive", tabID, archivePath, entry] as const,
  archiveEntries: (filePath: string) => ["archive-entries", filePath] as const,
  writtenBackFile: (tabID: string, filePath: string, locale: string) =>
    ["written-back", tabID, filePath, locale] as const,
} as const;
