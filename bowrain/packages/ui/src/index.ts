// All UI primitives from the single source of truth: @neokapi/ui-primitives
export {
  // Utilities
  cn,
  useIsMobile,
  // Form layout primitives
  FormItem,
  FormLabel,
  FormDescription,
  FormMessage,
  FormControl,
  FormToggle,
  FormInputAction,
  FormFieldGroup,
  FormHelpText,
  // Code editor & tag input
  CodeInput,
  TagInput,
  // Primitives
  Alert,
  AlertTitle,
  AlertDescription,
  Avatar,
  AvatarImage,
  AvatarFallback,
  Button,
  buttonVariants,
  ChangeButton,
  ChangeMenuItem,
  ChangesOff,
  useChangesOff,
  Badge,
  badgeVariants,
  Card,
  CardHeader,
  CardTitle,
  CardAction,
  CardDescription,
  CardContent,
  CardFooter,
  ChartContainer,
  ChartTooltip,
  ChartTooltipContent,
  ChartLegend,
  ChartLegendContent,
  Collapsible,
  CollapsibleTrigger,
  CollapsibleContent,
  Combobox,
  ComboboxInput,
  ComboboxContent,
  ComboboxList,
  ComboboxItem,
  ComboboxEmpty,
  Command,
  CommandInput,
  CommandList,
  CommandEmpty,
  CommandGroup,
  CommandItem,
  CommandShortcut,
  CommandSeparator,
  Dialog,
  DialogTrigger,
  DialogContent,
  DialogHeader,
  DialogFooter,
  DialogTitle,
  DialogDescription,
  DialogClose,
  DropdownMenu,
  DropdownMenuTrigger,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuCheckboxItem,
  DropdownMenuRadioItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuShortcut,
  DropdownMenuGroup,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuRadioGroup,
  Input,
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
  InputGroupText,
  InputGroupInput,
  InputGroupTextarea,
  Label,
  Popover,
  PopoverTrigger,
  PopoverContent,
  PopoverAnchor,
  ScrollArea,
  ScrollBar,
  Select,
  SelectTrigger,
  SelectValue,
  SelectContent,
  SelectItem,
  Markdown,
  PageHeader,
  PageContainer,
  SettingsRow,
  SectionHeading,
  // Governance forms: the voice governing a point and a point's axes, the
  // same forms kapi desktop composes its recipe governance from.
  VoiceBindingSelect,
  CoordinatesEditor,
  incompleteAxes,
  // Flows: the outcome-first card, its empty state and the linear step editor
  // the platform's flow list and kapi desktop share.
  FlowCard,
  StepChips,
  FlowsEmptyState,
  LinearFlowEditor,
  ConfirmDeleteButton,
  SimpleTooltip,
  Separator,
  Sheet,
  SheetTrigger,
  SheetContent,
  SheetHeader,
  SheetFooter,
  SheetTitle,
  SheetDescription,
  SheetClose,
  Sidebar,
  SidebarContent,
  SidebarGroup,
  SidebarGroupContent,
  SidebarGroupLabel,
  SidebarHeader,
  SidebarInset,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarProvider,
  SidebarSeparator,
  SidebarTrigger,
  useSidebar,
  Skeleton,
  FieldsShape,
  LinesShape,
  LoadingFrame,
  RowsShape,
  TableShape,
  TextShape,
  Switch,
  EmptyState,
  ItemCard,
  PlaceTabs,
  Tabs,
  TabsList,
  TabsTrigger,
  TabsContent,
  Textarea,
  LicensesDialog,
  TooltipProvider,
  Tooltip,
  TooltipTrigger,
  TooltipContent,
  When,
  formatWhen,
  relativeTime,
} from "@neokapi/ui-primitives";
export type { ChartConfig, MarkdownProps, PageWidth } from "@neokapi/ui-primitives";
export type {
  FlowCardItem,
  LinearFlowEditorProps,
  LinearFlowSpec,
  LinearFlowStep,
  LinearFlowTool,
  VoiceBindingOption,
  VoiceBindingSelectProps,
  CoordinateAxisOption,
  CoordinatesEditorProps,
} from "@neokapi/ui-primitives";

// Icons (Lucide)
export * from "./components/icons";

// Shared error display: parseAppError + ErrorNotice + JSON highlighting.
export * from "./errors";
export { conceptChanges, voiceChanges } from "./api/fieldChanges";

// Shared PostHog surface init — registers the {surface, environment} taxonomy.
export { initPostHogSurface, type PostHogSurfaceOptions } from "./analytics/posthog-surface";

// Honest render-cap footer for capped lists.
export { ListCapRow, type ListCapRowProps } from "./components/ListCapRow";

// Components
export { WorkspaceIcon } from "./components/WorkspaceIcon";
export { AccountMenu } from "./components/AccountMenu";
export { ReadOnlyNotice, type ReadOnlyNoticeProps } from "./components/ReadOnlyNotice";
export { PlanNotice, type PlanNoticeProps } from "./components/billing/PlanNotice";
export { TrialOffer, hasTrialOffer, type TrialOfferProps } from "./components/billing/TrialOffer";
export { ConnectAssistant } from "./components/ConnectAssistant";
export { EmailSwitches } from "./components/EmailSwitches";
export { SettingLine } from "./components/SettingLine";
export { NotificationSettings } from "./components/NotificationSettings";
export type { DigestSettings } from "./components/NotificationSettings";
export { TopBar } from "./components/TopBar";
export type { TopBarProps } from "./components/TopBar";
export { ConnectionIndicator } from "./components/ConnectionIndicator";
export type { ConnectionIndicatorProps, ConnectionState } from "./components/ConnectionIndicator";
export { AppSidebar } from "./components/AppSidebar";
export type { AppSidebarProps } from "./components/AppSidebar";
// A consumer checks its own addresses against the places the shell draws.
export { placeItem, places } from "./components/places";
export type { Place, PlaceItem, PlaceTabItem } from "./components/places";
export { ProjectPicker } from "./components/ProjectPicker";
export type { ProjectPickerProps } from "./components/ProjectPicker";
export { UsageDataQuestion, UsageDataSetting, USAGE_DATA_DOCS_URL } from "./components/UsageData";
export type { UsageDataQuestionProps, UsageDataSettingProps } from "./components/UsageData";
export { AppShell } from "./components/AppShell";
export type { AppShellProps } from "./components/AppShell";
export { CreateWorkspaceDialog } from "./components/CreateWorkspaceDialog";
export type { CreateWorkspaceDialogProps } from "./components/CreateWorkspaceDialog";
export { WorkspaceSwitcher } from "./components/WorkspaceSwitcher";
export { LocaleSelect, MultiLocaleSelect } from "./components/LocaleSelect";
export { FirstRun } from "./home/FirstRun";
export type { FirstRunProps } from "./home/FirstRun";
export { LanguageStanding, ProjectStanding, ProjectStandings } from "./home/Standing";
export type {
  LanguageStandingProps,
  ProjectStandingProps,
  StandingLinkProps,
} from "./home/Standing";
// The assistant lane, shared by every surface that offers it.
export {
  StarterPromptCard,
  StarterPrompt,
  starterPromptText,
  STARTER_PACK_DOCS_URL,
} from "./components/StarterPromptCard";
export type { StarterPromptCardProps, StarterPromptProps } from "./components/StarterPromptCard";
export { OpenInDesktop } from "./components/OpenInDesktop";
export { serverOrigin, setServerOrigin } from "./serverOrigin";
export { TranslationEditor } from "./components/TranslationEditor";
export type { TranslateView } from "./components/TranslationEditor";

/** A place in a document, as a passage link names it. */
export type { PassageAddress } from "@neokapi/contract-types";
// The panes that decide an item of the review queue, one for each kind.
export type { Answered, EntryDetailProps } from "./components/review/entryDetail";
export { ChangeDetail, type ChangeDetailProps } from "./components/review/ChangeDetail";
export { ConflictDetail, type ConflictDetailProps } from "./components/review/ConflictDetail";
export { CorrectionDetail, type CorrectionDetailProps } from "./components/review/CorrectionDetail";
export { SourceDetail, type SourceDetailProps } from "./components/review/SourceDetail";
export { TermDetail } from "./components/review/TermDetail";
export {
  TranslationDetail,
  pendingTranslationQueryOptions,
  type TranslationDetailProps,
} from "./components/review/TranslationDetail";
export { TextContext, type TextContextProps } from "./components/document/TextContext";
export { AddTerm } from "./components/document/AddTerm";
export { DownloadTranslation } from "./components/document/DownloadTranslation";
export { ApprovePassing, type ApprovePassingProps } from "./components/review/ApprovePassing";
export {
  ReviewLanguagesDialog,
  type ReviewLanguagesDialogProps,
} from "./components/review/ReviewLanguagesDialog";
export { SuggestVoiceRuleDialog } from "./components/review/SuggestVoiceRuleDialog";
export type { SuggestVoiceRuleDialogProps } from "./components/review/SuggestVoiceRuleDialog";
export { ProposeSourceChangeDialog } from "./components/review/ProposeSourceChangeDialog";
export type { ProposeSourceChangeDialogProps } from "./components/review/ProposeSourceChangeDialog";
export {
  blockHasInlineCodes,
  hasInlineCodes,
  plainText,
  pluralOf,
  sourceRuns,
  targetRuns,
} from "@neokapi/editor";
export { blockToContentNode, blocksToContentTree } from "./preview/toContentTree";
export type {
  BlockEvidence,
  BlockFinding,
  BlockNodeOptions,
  BlockProjectionOptions,
  ContentTreeOptions,
} from "./preview/toContentTree";
export { PreProcessSurface } from "./components/PreProcessSurface";
export { ShipStateBadge, type ShipStateBadgeProps } from "./components/ShipStateBadge";
export { ConnectorDelivery, type DeliveryConnectorStatus } from "./components/ConnectorDelivery";
export { FilesNotRead, type FilesNotReadProps } from "./components/FilesNotRead";
export { TargetEditor } from "./components/TargetEditor";
export type {
  TargetEditorProps,
  TargetEditorHandle,
  TargetSaveResult,
} from "./components/TargetEditor";
export { blockEdition, editedRuns } from "./components/blockAdapter";
// The shared design vocabulary: one coordinate chip, one status badge and one
// way of naming a language, drawn from the primitives rather than re-declared
// per surface.
export {
  CoordinateChip,
  AXES,
  AXIS_IDS,
  axisMeta,
  unknownAxis,
  StatusBadge,
  CONTENT_STATUS_LADDER,
  SOURCE_STATUS_LADDER,
  ATTENTION_STATUSES,
  STATUS_LADDERS,
  statusMeta,
  LocaleLabel,
  formatLocale,
  resolveLocaleName,
  uiLocaleTag,
} from "@neokapi/ui-primitives";
export type {
  AxisId,
  AxisMeta,
  CoordinateChipProps,
  StatusLadder,
  ContentStatus,
  SourceStatus,
  AttentionStatus,
  LadderStatus,
  StatusTone,
  StatusMeta,
  StatusBadgeProps,
  LocaleLabelProps,
  FormatLocaleOptions,
  FormattedLocale,
  LocaleNameVariant,
} from "@neokapi/ui-primitives";
// The item-level read: a side sheet showing one file's document, from which the
// editors are reached explicitly.
export { FilePreview, type FilePreviewProps } from "./components/FilePreview";
export { InviteManager } from "./components/InviteManager";
export { WorkspaceMembers } from "./components/WorkspaceMembers";
export { SettingsSection, type SettingsSectionProps } from "./components/SettingsSection";
export { ApiTokenManager } from "./components/ApiTokenManager";
export { RoleTemplateManager } from "./components/RoleTemplateManager";
export { ProjectMemberManager } from "./components/ProjectMemberManager";
export { WorkspaceLanguageSettings } from "./components/WorkspaceLanguageSettings";
export { WorkspaceModelSettings } from "./components/WorkspaceModelSettings";
export { AutomationsPage } from "./components/AutomationsPage";
export { AutomationRuleEditor } from "./components/AutomationRuleEditor";
export { AutomationRunsPage } from "./components/AutomationRunsPage";
// The convergence run view AND the fold that feeds it are the shared Apache
// pieces (@neokapi/status-views), consumed by both the page of a run and
// kapi-desktop's Runner: one event protocol, one state machine, two surfaces.
// Re-exported here so bowrain's apps keep importing their UI from one place.
export { ConvergenceRunView } from "@neokapi/status-views";
export type { ConvergenceRunViewProps } from "@neokapi/status-views";
export { reduceRun, applyEvent, emptyRunModel } from "@neokapi/status-views";
export type {
  ConvergenceRunModel,
  ConvergencePassView,
  ConvergenceLocaleRow,
  LocaleRowState,
} from "@neokapi/status-views";
export { AutomationHistory } from "./components/AutomationHistory";
export { NotificationCenter } from "./components/NotificationCenter";
export { StreamSelector } from "./components/StreamSelector";
export type { StreamSelectorProps } from "./components/StreamSelector";
export {
  CollectionSelect,
  isEditableCollection,
  isUploadedDocument,
} from "./components/CollectionSelect";
export type { CollectionSelectProps } from "./components/CollectionSelect";
export { CreateCollectionDialog } from "./components/CreateCollectionDialog";
export type { CreateCollectionDialogProps } from "./components/CreateCollectionDialog";
export { FilterBar } from "./components/FilterBar";
export type {
  FilterBarProps,
  FilterToken,
  FilterField,
  FilterPreset,
} from "./components/FilterBar";
export { ConfirmDialog } from "./components/ConfirmDialog";
export type { ConfirmDialogProps } from "./components/ConfirmDialog";
export { DeleteWorkspaceDialog } from "./components/DeleteWorkspaceDialog";
export type { DeleteWorkspaceDialogProps } from "./components/DeleteWorkspaceDialog";
export { Goes, GoesList, paidMonth } from "./components/Goes";
export { ConnectorsPanel } from "./components/ConnectorsPanel";
export type { ConnectorsPanelProps } from "./components/ConnectorsPanel";
export { ProjectFormDialog } from "./components/ProjectFormDialog";
export type { ProjectFormDialogProps, ProjectFormData } from "./components/ProjectFormDialog";
export { AuditLogView } from "./components/AuditLogView";
export type { AuditLinkProps, AuditLogViewProps } from "./components/AuditLogView";
export { GovernanceSettings } from "./components/GovernanceSettings";
export { ArchivedProjectsView } from "./components/ArchivedProjectsView";
export type { ArchivedProjectsViewProps } from "./components/ArchivedProjectsView";
export { StreamCreateDialog } from "./components/StreamCreateDialog";
export type { StreamCreateDialogProps } from "./components/StreamCreateDialog";
export { StreamDiffView } from "./components/StreamDiffView";
export type { StreamDiffLinkProps, StreamDiffViewProps } from "./components/StreamDiffView";
export { StreamEditDialog } from "./components/StreamEditDialog";
export type { StreamEditDialogProps } from "./components/StreamEditDialog";
export { StreamMergeDialog } from "./components/StreamMergeDialog";
export type { StreamMergeDialogProps } from "./components/StreamMergeDialog";

// What a page, and a part of a page, shows while it loads for the first time
export {
  AppliesSkeleton,
  ArchivedProjectsSkeleton,
  AuditLogSkeleton,
  AutomationsSkeleton,
  BrowserSkeleton,
  ComplianceSkeleton,
  ConnectionsSkeleton,
  DocumentSkeleton,
  DocumentsSkeleton,
  EditorSkeleton,
  ExplorerSkeleton,
  FeedEntrySkeleton,
  FormSkeleton,
  HomeSkeleton,
  PinnedSkeleton,
  PlaceSkeleton,
  ProjectDocumentsSkeleton,
  ProjectExplorerSkeleton,
  ProjectPeopleSkeleton,
  ReviewSkeleton,
  RulesSkeleton,
  RunSkeleton,
  SettingsListSkeleton,
  SettingsSkeleton,
  SettingsTableSkeleton,
  VoiceProfileSkeleton,
  VoiceProfilesSkeleton,
  CenteredCardShape,
  RowCardsShape,
  StandingShape,
} from "./components/skeletons";

// Editor components: the read-only block views are in @neokapi/editor.
export {
  CollapsedTargetCell,
  EntityMarkPopover,
  EntityPopover,
  FormattedSourceDisplay,
  MarkedSource,
  RowTagWarning,
  SourceCellDisplay,
  entityLabel,
} from "@neokapi/editor";
// Editor components — re-exported from shared @neokapi/ui-primitives
export { InlineCodeEditor as TargetCellEditor } from "@neokapi/ui-primitives";
export { TagChipNode, $createTagChipNode, $isTagChipNode } from "@neokapi/ui-primitives";
export { TagChipComponent } from "@neokapi/ui-primitives";
export { TagPalette } from "@neokapi/ui-primitives";
export { TagValidationBar } from "@neokapi/ui-primitives";
export { InlinePreview } from "@neokapi/ui-primitives";
export { InlineCodeLegend } from "@neokapi/ui-primitives";
export { DocumentPreview } from "./components/editor/DocumentPreview";
export type { PreviewContentMode } from "./components/editor/visual-editor-types";
export { ContextPanel } from "./components/editor/ContextPanel";
export { EditorSurfaceTabs } from "./components/editor/EditorSurfaceTabs";
export type { EditorSurface } from "./components/editor/EditorSurfaceTabs";
export { TableView } from "./components/editor/TableView";
export {
  getBlockStatus,
  getTargetStatus,
  getTargetText,
  withTargetEntry,
  withTargetStatus,
  blockStatusTone,
  statusDotClass,
  statusBorderClass,
  statusRuleClass,
  memoryScoreClass,
  termStatusClass,
} from "@neokapi/editor";
export type { BlockStatus } from "@neokapi/editor";

// Editor utilities — re-exported from shared @neokapi/ui-primitives
export {
  semanticCategory,
  semanticLabel,
  semanticTooltip,
  tagColors,
  tagNameFromData,
  buildPairs,
  validateTags,
} from "@neokapi/ui-primitives";
export type {
  SemanticCategory,
  TagColorScheme,
  SpanPairInfo,
  TagValidationResult,
  TagValidationIssue,
} from "@neokapi/ui-primitives";
export { VocabularyRegistry, getDefaultRegistry } from "@neokapi/ui-primitives";
export type { SpanTypeInfo, ColorScheme, SpanConstraints } from "@neokapi/ui-primitives";

// Context
export { AuthProvider, useAuth } from "./context/AuthContext";
export { WorkspaceProvider, useWorkspace } from "./context/WorkspaceContext";
export { ApiProvider, useApi } from "./context/ApiContext";
export { ThemeProvider, useTheme } from "./context/ThemeContext";
export type { Theme } from "./context/ThemeContext";
export {
  BreadcrumbProvider,
  useBreadcrumb,
  useBreadcrumbExtra,
  useSetBreadcrumb,
  type BreadcrumbItem,
} from "./context/BreadcrumbContext";
export { BreadcrumbBar, type BreadcrumbBarProps } from "./components/BreadcrumbBar";
export { StreamProvider, useStream } from "./context/StreamContext";
export { StreamActionsProvider, useStreamActions } from "./context/StreamActionsContext";
export { AnalyticsProvider, useAnalytics } from "./context/AnalyticsContext";
export type { AnalyticsCaptureFn, AnalyticsContextValue } from "./context/AnalyticsContext";

// Product analytics event taxonomy (epic 018, workstream B)
export { AnalyticsEvents } from "./analytics-events";
export type { AnalyticsEventName } from "./analytics-events";
export { countBucket, creditBucket, percentBucket, sharePercentBucket } from "./analytics-buckets";

// API
export type { ApiAdapter } from "./api/adapter";
export type {
  PasskeyRequest,
  SignInApi,
  SignInDone,
  SignInFlow,
  SignInStatus,
} from "./api/sign-in";
export { fetchConnectorStatuses, CONNECTOR_STATUS_BATCH_SIZE } from "./api/connector-status";
export { RestApiAdapter, type ApiTransport } from "./api/rest-adapter";
export { newEntityId } from "./api/entityId";
export { flowDefinitionFromWire, flowDefinitionsFromWire } from "./api/flowDefinition";
// Content changes: the change sets the editor surfaces send.
export {
  ABSENT_REVISION,
  ChangeRefusedError,
  addNote,
  appendText,
  contentChangeSet,
  decideTranslation,
  decisionOutcome,
  markEntity,
  placeholderText,
  readOutcome,
  removeNote,
  renderedRevision,
  textRangeAnchor,
  translationRuns,
} from "@neokapi/editor";
export type {
  ChangeOutcome,
  ChangeSetOptions,
  ContentChangeSet,
  MarkedEntity,
} from "@neokapi/editor";
export { setTranslation, toChangeRuns } from "@neokapi/editor";
export type { TranslationContent } from "@neokapi/editor";
export type { ChangeResult } from "@neokapi/contract-types";
export { useContentChanges } from "./hooks/useContentChanges";
export { ChangePrompts } from "./components/editor/ChangePrompts";
export type { ChangePromptsProps } from "./components/editor/ChangePrompts";

// Collaboration
export { PresenceAvatars } from "./components/PresenceAvatars";
export type { PresenceAvatarsProps } from "./components/PresenceAvatars";
export { useCollaboration } from "./hooks/useCollaboration";
export type {
  CollabUser,
  CollabConnectionState,
  UseCollaborationOptions,
} from "./hooks/useCollaboration";

// Hooks
export { useProjectApi, useProjects } from "./hooks/useProjectApi";
export { useCallerPermissions, useCallerPermissionsIn } from "./hooks/useCallerPermissions";
export {
  useWorkspacePermissions,
  workspacePermissionsQueryOptions,
} from "./hooks/useWorkspacePermissions";
export { useEditorApi } from "./hooks/useEditorApi";
export { useProviderConfigs, useProviderApi } from "./hooks/useProviderApi";
export { useLocales } from "./hooks/useLocales";
export { useAutomationRunEvents } from "./hooks/useAutomationRunEvents";
export type { AutomationRunFrame, AutomationRunLive } from "./hooks/useAutomationRunEvents";
// useIsMobile re-exported from @neokapi/ui-primitives above

// Types
export type {
  User,
  Workspace,
  HandOverResponse,
  AccountDeletion,
  AccountWorkspace,
  WorkspaceDeletion,
  Membership,
  ConvergePolicy,
  ProjectInfo,
  ProjectReadOptions,
  ProjectItem,
  NotTakenTranslation,
  SkippedFile,
  UploadFilesResult,
  ConfigResponse,
  ProviderTypeInfo,
  PublicPlatformConfig,
  PlatformModel,
  PlatformMaintenance,
  WebVersionInfo,
  BlockInfo,
  TargetEntry,
  TargetInfo,
  TargetStatus,
  ReviewDemotion,
  ReviewPromotion,
  ReviewRung,
  ApprovePassingRequest,
  ApprovePassingResult,
  TranslationStats,
  WordCountResult,
  ProviderConfig,
  ProviderConfigWithKey,
  MemoryEntryInfo,
  MemorySearchResult,
  MemoryUpdateRequest,
  MemoryMatchInfo,
  TermInfo,
  ConceptInfo,
  TermSearchResult,
  AddConceptRequest,
  BlockTermMatch,
  TermEnforceResult,
  ReviewContext,
  ReviewQueueQuery,
  BlockNote,
  BlockHistoryEntry,
  CheckIssue,
  FileCheckResult,
  LocaleInfo,
  FormatInfo,
  ToolInfo,
  FlowNodePosition,
  FlowNodeInfo,
  FlowEdgeInfo,
  FlowDefinitionInfo,
  Invite,
  AcceptInviteResponse,
  ClaimProjectResponse,
  ApiToken,
  CreateApiTokenResponse,
  AutomationRule,
  AutomationCondition,
  AutomationAction,
  AutomationEvent,
  SaveAutomationRuleRequest,
  AutomationHistoryEntry,
  AutomationRun,
  AutomationStep,
  AutomationLogEntry,
  RunStatus,
  StepStatus,
  EntityInfo,
  NotificationInfo,
  StreamInfo,
  DashboardVisibility,
  StreamChange,
  StreamDiffResult,
  StreamMergeResult,
  CreateStreamRequest,
  StreamTag,
  StreamTagKind,
  CollectionInfo,
  DocumentsPage,
  DocumentsRequest,
  ReviewLanguagesInfo,
  CollectionKind,
  CreateCollectionRequest,
  AuditEntry,
  AuditPlace,
  AuditQuery,
  AuditChainVerification,
  BlockWorkflowStatus,
  SoDMode,
  Group,
  GroupRoleBinding,
  DenyRule,
  DenyRuleInput,
  RestorePointOptions,
  ArchivedProject,
  TranslationDashboardStats,
  TranslationDashboardItemOpts,
  DashboardItemSort,
  ShipState,
  ComplianceBasis,
  LocaleTranslationStats,
  ItemTranslationStats,
  CollectionTranslationStats,
  FeedActor,
  FeedActorKind,
  FeedEntry,
  FeedLedShow,
  FeedLedText,
  FeedLedTo,
  FeedLedToPage,
  FeedKind,
  FeedLink,
  FeedMember,
  FeedPage,
  FeedQuery,
  FeedRecipeDiff,
  FeedScreen,
  ConvergenceRun,
  ConvergenceStream,
  StoppedDrafting,
  FirstImport,
  FirstImportStarted,
  ConvergenceStreamState,
  ConvergenceRunState,
  ConvergenceLocaleStanding,
  ConvergenceEstimate,
  ConvergenceSourceReadiness,
  ConvergenceEstimateLocale,
  ConvergenceEstimateTotals,
  ConvergenceEstimateCredits,
  ConvergenceEvent,
  ConvergenceEventType,
  PendingReviewEntry,
  PreReviewInfo,
  RoleTemplate,
  ProjectMembership,
  NotificationPreference,
  NotificationPreferenceChange,
  DigestSettingsDTO,
  BillingPlan,
  BillingStatus,
  BillingSubscription,
  CreditAllocation,
  BillingOverview,
  BillingPlanInfo,
  BillingPlansResponse,
  BillingPrice,
  CreditLedgerEntry,
  BillingUsageBreakdown,
  ModelUsage,
  ModelUsageResponse,
  RunnerUsage,
  OnboardingStatus,
  SlugCheckResponse,
  EmailChange,
  GitHubAccount,
  Terms,
  UsageData,
  EmailChangeConfirmResponse,
  AccountSecurity,
  Passkey,
  PasskeyListResponse,
  PasskeyRegisterStartResponse,
  PasskeyRegisterFinishRequest,
  SlugReservation,
  ConnectorInfo,
  ConnectorDeliveryOutcome,
  ConnectorLastDelivery,
  ConnectorSyncStatus,
  ConnectorContentItem,
  InstallationRepo,
  BindInstallationRepoRequest,
  BindInstallationRepoResult,
  GitHubSignInResult,
  RepoDetection,
  RepoDetectOptions,
  RepoContentSignal,
  ModelSweepMeasurement,
  ModelSweepLocaleGroup,
  ModelRecommendationsResponse,
  BlockStatusBucket,
  BlockQueryOptions,
  BlockStatusCounts,
  BlockCounts,
  ItemInfo,
  FileTranslation,
  TranslatedFile,
  TranslatedFileRequest,
  BulkDeleteEntryResult,
  BulkDeleteResult,
  GovernedRefusal,
  ConnectorStatusBatch,
  AutomationHistoryPage,
  CreditLedgerQuery,
  CreditLedgerPage,
} from "./types/api";

// Voice
export {
  VoiceProfileCard,
  VoiceScoreGauge,
  VoiceFindingsList,
  VoiceDimensionBreakdown,
  VoiceProfileEditor,
  VoiceProfileList,
  VoiceIsSuggested,
  whoDecidesVoices,
  VoiceProfileWizard,
  StarterPackPicker,
  StarterPackCard,
  ToneSpectrumSelector,
  PersonalityTagPicker,
  VoicePreview,
  PatternListEditor,
  ExamplesEditor,
  DriftAlert,
  starterPacks,
  DEFAULT_MIN_SCORE,
  complianceBar,
  barForProfile,
  scoreBand,
  scoreTextClass,
  scoreStrokeClass,
  scoreFillClass,
  MIN_SCORE_HELP,
  minScoreFieldValue,
  parseMinScore,
} from "./voice";
export type { ScoreBand, HasMinScore, ProfileBarSource, ParsedMinScore } from "./voice";
// The voice bound at a point: the property key and the shared picker's options.
export { VOICE_PROFILE_KEY, voiceProfileOptions } from "./voice/binding";
export type {
  VoiceProfile,
  ToneProfile,
  StyleRules,
  Pattern,
  TermRule,
  VoiceExample,
  LocaleOverride,
  ChannelOverride,
  Dimension,
  VoiceCorrectionRequest,
  VoiceCorrectionResult,
  VoiceSeverity,
  VoiceFinding,
  DimensionScore,
  VoiceComplianceScore,
  VoiceLanguageSummary,
  VoiceSummary,
  ScoreTrend,
  CreateVoiceProfileRequest,
  DriftResult,
  VoiceTrend,
  VoiceRollupEntry,
  VoiceRollup,
  VoiceRollupOptions,
  StarterPackMeta,
} from "./voice";

// Voice hooks
export {
  useVoiceProfiles,
  useVoiceProfile,
  useCreateVoiceProfile,
  useUpdateVoiceProfile,
  useDeleteVoiceProfile,
  useVoiceSummary,
  useVoiceTrends,
  usePromoteVoiceRule,
  useRejectVoiceRule,
  useRecordVoiceCorrection,
  useVoiceDrift,
  useCreateFromStarter,
} from "./hooks/useVoiceApi";

// Context scan (AI brand onboarding — epic 016)
export {
  ContextScanInput,
  ContextScanProgress,
  ContextScanReview,
  ContextScanLiveTester,
  ContextScanLocalLaneCard,
  MAX_SCAN_URLS,
  MAX_SCAN_FILES,
} from "./context-scan";
export type {
  ContextScanInputProps,
  ContextScanProgressProps,
  ContextScanReviewProps,
  ContextScanLiveTesterProps,
  ContextScanLocalLaneCardProps,
} from "./context-scan";
export {
  useUploadContextScanSources,
  useStartContextScan,
  useContextScanJob,
  useCheckVoiceDraft,
  contextScanPollInterval,
} from "./hooks/useContextScanApi";
export type {
  ContextScanRequest,
  ContextScanUpload,
  ContextScanUploadResult,
  ContextScanFieldEvidence,
  ContextScanEvidence,
  ContextScanTerm,
  ContextScanSource,
  ContextScanDraft,
  ContextScanStatus,
  ContextScanJob,
  ContextScanCheckResult,
  ContextScanApprovedTerm,
  ContextScanApproveRequest,
  ApproveAxisRequest,
  PendingRecipeChange,
  ContextScanApproveResult,
  ProjectCheckStarted,
  JobState,
  ProposedChanges,
  DecideRuleRequest,
  SuggestionAssignment,
} from "./types/api";

// What the signed-in user may do on a project, and the catalog of permission
// names a role editor renders.
export { ALL_PERMISSIONS, PERMISSION_LABELS } from "./types/api";
export type {
  CallerPermissions,
  PermissionName,
  WorkspacePermissions,
  WorkspaceReadOnly,
  WorkspacePlanNotice,
} from "./types/api";

// Brand knowledge graph (AD-021) — concepts, graph, markets, change-sets
export {
  useConcept,
  useCreateConcept,
  useUpdateConcept,
  useDeleteConcept,
  useConceptStory,
  useConceptRelations,
  useAddConceptRelation,
  useDeleteConceptRelation,
  useConceptBlastRadius,
  useObservations,
  useAddObservation,
  useDeleteObservation,
  useConceptComments,
  useAddConceptComment,
  useResolveConceptComment,
  useDeleteConceptComment,
} from "./hooks/useConceptsApi";
export { useWorkspaceMembers, useUserDisplayNames, auditActorName } from "./hooks/useMembersApi";
export {
  useMarkets,
  useCreateMarket,
  useUpdateMarket,
  useDeleteMarket,
} from "./hooks/useMarketsApi";
export {
  useChangesets,
  useChangeset,
  useProposeChange,
  useRemoveChangesetOp,
  useSubmitChangeset,
  useApproveChangeset,
  useRejectChangeset,
  useMergeChangeset,
  useAbandonChangeset,
  useMeasureChangesetBlastRadius,
} from "./hooks/useChangesetsApi";
// Context hub (AD-021) — the governance profiles a workspace's content sits
// under, and the Concepts/Voice/Changes/Activity/Dashboard sections beneath
// them, built on the profile/concept/graph/change-set hooks.
export {
  ContextHub,
  // Profiles section — the hub's landing: one card per coordinate point.
  ProfilesView,
  ProfilesSkeleton,
  ContextOnboarding,
  ProfileDetailView,
  ProfileDetailSkeleton,
  ProfileCard,
  CoordinateReadout,
  CoordinateLine,
  useContextProfiles,
  useContextProfile,
  // Channel names — the workspace's slug-equivalence proposals, judged here
  // and resolved nowhere.
  ChannelProposalsPanel,
  useChannelProposals,
  useJudgeChannelProposal,
  channelProposalKey,
  TermStatusBadge,
  changeSetStatusLabel,
  RelationBadge,
  relationLabel,
  EmptyState as ContextHubEmptyState,
  formatDate as voiceHubFormatDate,
  formatRelative as voiceHubFormatRelative,
  // Concepts section — a list beside a detail pane on @neokapi/concept-ui's model.
  ConceptsSection,
  PendingConceptChanges,
  usePendingConceptChanges,
  ConceptDetail,
  GovernedEditDialog,
  ConceptEditDialog,
  createRestConceptSource,
  GovernedEditError,
  isGovernedEditError,
  asGovernedEditError,
  MemorySection,
  ComplianceView,
} from "./context-hub";
export type {
  ContextHubProps,
  ProfilesViewProps,
  ContextOnboardingProps,
  ProfileDetailViewProps,
  ProfileCardProps,
  ConceptsSectionProps,
  PendingConceptChangesProps,
  ConceptDetailProps,
  GovernedEditDialogProps,
  ConceptEditDialogProps,
  RestConceptSourceOptions,
  MemorySectionProps,
  ComplianceViewProps,
} from "./context-hub";

// Context explorer — the framework component set (@neokapi/context-explorer)
// with the dimensions free, over the workspace's own endpoints.
export { ExplorerSection } from "./context-explorer/ExplorerSection";
export type {
  ExplorerSectionProps,
  ExplorerPlace,
  ExplorerView,
} from "./context-explorer/ExplorerSection";
export { PinnedSection } from "./context-explorer/PinnedSection";
export type { PinnedSectionProps } from "./context-explorer/PinnedSection";
export { PinButton } from "./context-explorer/PinButton";
export type { PinButtonProps } from "./context-explorer/PinButton";
export { usePinned, pinnedKey } from "./context-explorer/usePinned";
export type { PinnedApi } from "./context-explorer/usePinned";
export {
  createRestContextSource,
  withProjectNavigation,
  WORKSPACE_FREE_DIMENSIONS,
} from "./context-explorer/restContextSource";

// Brand knowledge graph value exports (ordered constant arrays)
export { RELATION_TYPES, OBSERVATION_KINDS, CHANGE_SET_STATUSES } from "./types/brand-graph";
export type {
  TermStatus,
  TermSource,
  RelationType,
  Validity,
  Term,
  GraphConcept,
  ConceptRelation,
  ConceptStoryKind,
  ConceptStoryEntry,
  ConceptStory,
  ConceptRevision,
  ObservationKind,
  Observation,
  Comment,
  Market,
  OpType,
  ConceptCreatePayload,
  ConceptUpdatePayload,
  ConceptDeletePayload,
  TermAddPayload,
  TermUpdatePayload,
  TermRemovePayload,
  TermStatusPayload,
  RelationAddPayload,
  RelationRemovePayload,
  ChangeSetOpPayload,
  ChangeSetOp,
  AddChangeSetOpRequest,
  ChangeSetStatus,
  ReviewVerdict,
  ChangeSet,
  ChangeSetReview,
  Pilot,
  ChangeSetDetail,
  BlockSample,
  LocaleImpact,
  CollectionImpact,
  ProjectImpact,
  ChangeSetImpact,
  ProjectRef,
  ReachClass,
  Reach,
  ReachSummary,
  LocaleUsage,
  CollectionUsage,
  ProjectUsage,
  ConceptUsage,
  OpConflict,
  MergeEvent,
  MergeResult,
  AddConceptRelationRequest,
  AddObservationRequest,
  AddCommentRequest,
  MarketRequest,
  CreateChangeSetRequest,
  UpdateChangeSetRequest,
  ReviewRequest,
  ListConceptsParams,
  ConceptSort,
  ConceptStatusCounts,
  LocaleCoverage,
  LocaleCoverageReport,
  ImpactSummary,
  RelationScope,
} from "./types/brand-graph";

// Governance profiles — the shape of GET /:ws/profiles.
export type {
  ContextProfile,
  ContextProfileVoice,
  ContextProfileCollection,
  ContextProfileTerms,
  ContextProfileScan,
  ContextProfileChecks,
  ContextProfilesResponse,
} from "./types/context-profiles";

// Channel-slug equivalence — the shape of GET/POST
// /:ws/context/channel-proposals.
export type {
  ChannelAliasProposal,
  ChannelAliasProposalsResponse,
  ChannelAliasJudgement,
  ChannelProposalStatus,
} from "./types/channel-proposals";

// The workspace context graph's read surface — the shape of
// GET /:ws/context/concepts/:cid/projects.
export type {
  ConceptProjects,
  ConceptProjectsQuery,
  ConceptProjectUse,
  ConceptTermUse,
  ConceptUseRow,
} from "./types/context-graph";

// Billing
export {
  SubscriptionBadge,
  UsageBar,
  PlanCard,
  PlanComparisonTable,
  limitTexts,
  membersText,
  monthlyCreditsText,
  planName,
  soldPlans,
  suggestedPlan,
  PlanTooSmall,
  isPlanTooSmall,
  CreditLedger,
  ALL_OPERATIONS,
  operationLabel,
  ModelUsageTable,
  BillingView,
  BillingUnavailable,
  PaymentPage,
  boughtWith,
  orderTitle,
  formatCredits,
  formatDay,
  formatMoney,
  isUnlimited,
} from "./components/billing";
export type {
  SubscriptionBadgeProps,
  UsageBarProps,
  PlanCardProps,
  PlanFeature,
  PlanComparisonTableProps,
  ComparedPlan,
  ComparisonFeature,
  PlanTooSmallProps,
  CreditLedgerProps,
  ModelUsageTableProps,
  BillingViewProps,
  BillingActions,
  BillingMode,
  StripePage,
  Bought,
  Order,
  PaymentPageProps,
  PaymentFormProps,
} from "./components/billing";

// CodeFinder editor (from primitives)
export {
  CodeFinderEditor,
  type CodeFinderEditorProps,
  type CodeFinderRulesValue,
} from "@neokapi/ui-primitives";

// Schema-driven form (from primitives)
export {
  SchemaForm,
  type SchemaFormProps,
  type ComponentSchema,
  type PropertySchema,
  type ParameterGroup,
  type ConditionExpr,
  type LayoutHints,
  type FormatMeta,
  type ToolMeta,
  type ToolDoc,
  type ToolDocParam,
  type SchemaFormHost,
  type SchemaFormCredential,
} from "@neokapi/ui-primitives";

// The project feed (GET /:ws/:id/feed): a column of cards of how a project changes.
export { FeedView, feedKey } from "./project-feed/FeedView";
export { FeedCard, FeedAvatar } from "./project-feed/FeedCard";
export type { FeedLinkProps, FeedLinkTo, FeedTarget } from "./project-feed/FeedCard";
export type { FeedViewProps } from "./project-feed/FeedView";
export { FeedLedToView } from "./project-feed/FeedLedToView";
export type { FeedLedToViewProps } from "./project-feed/FeedLedToView";
export { FeedTouchedView, TOUCHING_KINDS } from "./project-feed/FeedTouchedView";
export type { FeedTouchedViewProps } from "./project-feed/FeedTouchedView";
