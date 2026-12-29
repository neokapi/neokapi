import { useMemo, useState, type ReactNode } from "react";
import { One, Other, Plural, t } from "@neokapi/i18n-react/runtime";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import {
  Badge,
  Button,
  ChangeButton,
  Card,
  cn,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  Input,
  Label,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
  Skeleton,
  PageContainer,
  PageHeader,
  SettingsRow,
} from "@neokapi/ui-primitives";
import {
  AlertTriangle,
  Clock,
  FileText,
  FolderOpen,
  GitPullRequest,
  Globe,
  Loader2,
  Palette,
  Plug,
  Plus,
  Trash2,
} from "./icons";
import { ConfirmDialog } from "./ConfirmDialog";
import { FilesNotRead } from "./FilesNotRead";
import { useApi } from "../context/ApiContext";
import { useAnalytics } from "../context/AnalyticsContext";
import { AnalyticsEvents } from "../analytics-events";
import { fetchConnectorStatuses } from "../api/connector-status";
import type {
  ConnectorInfo,
  ConnectorContentItem,
  ConnectorSyncStatus,
  PullRequestCommentMode,
} from "../types/api";
import { ConnectionsShape, RowCardsShape } from "./skeletons";

// ---------------------------------------------------------------------------
// Connector type catalog
// ---------------------------------------------------------------------------

interface ConnectorField {
  key: string;
  label: string;
  placeholder?: string;
  /** Renders a password input and never round-trips the value back to the UI. */
  secret?: boolean;
  required?: boolean;
  help?: string;
}

interface ConnectorType {
  type: string;
  label: string;
  /** Human category shown in the picker; the server echoes its own on the connector. */
  category: string;
  description: string;
  /** Docs page slug under the connectors section ("" = link to the section itself). */
  docsSlug: string;
  icon: ReactNode;
  fields: ConnectorField[];
  /** Config injected verbatim on create — settings the form never asks for. */
  fixed?: Record<string, string>;
  /** Inject the panel's project id as config.project_id on create. */
  projectScoped?: boolean;
}

// Remote connectors plus the GitHub forge connector are configurable from the
// browser — local files and plain git checkouts stay a server-side concern
// (kapi owns local files). Fields mirror the connector structs in
// bowrain/connector/*.go exactly.
const CONNECTOR_TYPES: ConnectorType[] = [
  {
    type: "forge",
    label: "GitHub",
    category: "Code",
    description:
      "Send this project's translations to a GitHub repository as one pull request, updated when something changes. Uses the server's GitHub App. Install it on the repository first; there are no tokens to paste.",
    docsSlug: "",
    icon: <GitPullRequest className="size-4" />,
    projectScoped: true,
    fixed: { auth: "app" },
    fields: [
      {
        key: "name",
        label: "Display name",
        placeholder: "Website",
        help: "Optional label shown in this list.",
      },
      {
        key: "repo",
        label: "Repository URL",
        placeholder: "https://github.com/acme/website.git",
        required: true,
        help: "The https clone URL of a repository the GitHub App is installed on.",
      },
      {
        key: "branch",
        label: "Tracked branch",
        placeholder: "main",
        help: "Pushes to this branch trigger the loop; deliveries open a pull request against it.",
      },
      {
        key: "patterns",
        label: "Content patterns",
        placeholder: "src/locales/**/*.json",
        help: "Comma-separated globs for the source content to ingest.",
      },
    ],
  },
  {
    type: "wordpress",
    label: "WordPress",
    category: "CMS",
    description: "Read the posts of a WordPress site over its REST API.",
    docsSlug: "wordpress",
    icon: <Globe className="size-4" />,
    fields: [
      {
        key: "name",
        label: "Display name",
        placeholder: "Marketing site",
        help: "Optional label shown in this list.",
      },
      {
        key: "url",
        label: "Site URL",
        placeholder: "https://example.com",
        required: true,
      },
      {
        key: "username",
        label: "Username",
        placeholder: "editor",
        help: "Only for a site whose REST API requires a sign-in.",
      },
      {
        key: "password",
        label: "Application password",
        secret: true,
        help: "A WordPress application password, not your login password.",
      },
    ],
  },
  {
    type: "figma",
    label: "Figma",
    category: "Design",
    description: "Read the text layers of a Figma file.",
    docsSlug: "figma",
    icon: <Palette className="size-4" />,
    fields: [
      {
        key: "name",
        label: "Display name",
        placeholder: "Product design file",
        help: "Optional label shown in this list.",
      },
      {
        key: "file_key",
        label: "File key",
        placeholder: "abc123XYZ",
        required: true,
        help: "The key in the file URL: figma.com/file/<file-key>/…",
      },
      {
        key: "token",
        label: "Access token",
        secret: true,
        required: true,
        help: "A personal access token with file read scope.",
      },
    ],
  },
  {
    type: "hubspot",
    label: "HubSpot",
    category: "Marketing",
    description: "Read the titles and meta descriptions of your HubSpot site pages.",
    docsSlug: "hubspot",
    icon: <Plug className="size-4" />,
    fields: [
      {
        key: "name",
        label: "Display name",
        placeholder: "HubSpot portal",
        help: "Optional label shown in this list.",
      },
      {
        key: "api_key",
        label: "API key",
        secret: true,
        required: true,
        help: "A private app access token with content scopes.",
      },
    ],
  },
];

const CONNECTOR_TYPE_BY_ID = new Map(CONNECTOR_TYPES.map((t) => [t.type, t]));

/** What a secret is called where the server needs it again. */
function secretLabel(connectorType: string | undefined, key: string): string {
  const field = CONNECTOR_TYPE_BY_ID.get(connectorType ?? "")?.fields.find((f) => f.key === key);
  if (field) return field.label;
  return key === "webhook_secret" ? t("Webhook secret") : t("Access token");
}

function iconForCategory(category: string): ReactNode {
  switch (category.toLowerCase()) {
    case "cms":
      return <Globe className="size-4" />;
    case "design":
      return <Palette className="size-4" />;
    default:
      return <Plug className="size-4" />;
  }
}

// The server echoes lowercase category ids ("cms", …); render friendly labels.
const CATEGORY_LABELS: Record<string, string> = {
  cms: "CMS",
  design: "Design",
  marketing: "Marketing",
  tms: "TMS",
};

function categoryLabel(category: string): string {
  return CATEGORY_LABELS[category.toLowerCase()] ?? category;
}

function errorMessage(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

// ---------------------------------------------------------------------------
// Panel
// ---------------------------------------------------------------------------

export interface ConnectorsPanelProps {
  /** The page's title. It names the project. */
  title: string;
  /** Buttons before the page's own in its header. */
  actions?: ReactNode;
  workspaceSlug: string;
  projectId: string;
  /** Base URL of the connectors docs section (no trailing slash). */
  docsBaseUrl?: string;
  /** What a row shows about the files of its first import that are not translated yet. */
  firstImport?: (of: { projectId: string; files: number }) => ReactNode;
}

export function ConnectorsPanel({
  title,
  actions,
  workspaceSlug,
  projectId,
  docsBaseUrl = "https://bowrain.cloud/docs/server/connectors",
  firstImport,
}: ConnectorsPanelProps) {
  const api = useApi();
  const queryClient = useQueryClient();
  const connectorsKey = ["connectors", workspaceSlug];

  const [addOpen, setAddOpen] = useState(false);
  const [removeTarget, setRemoveTarget] = useState<ConnectorInfo | null>(null);

  const {
    data: connectors,
    isLoading,
    error: listError,
  } = useQuery({
    queryKey: connectorsKey,
    queryFn: () => api.listConnectors(workspaceSlug),
    staleTime: 15_000,
  });

  const removeMutation = useMutation({
    mutationFn: (connectorId: string) => api.removeConnector(workspaceSlug, connectorId),
    onSuccess: () => {
      setRemoveTarget(null);
      void queryClient.invalidateQueries({ queryKey: connectorsKey });
    },
  });

  const list = connectors ?? [];
  const connectorIds = list.map((c) => c.id);

  // One read for the whole panel rather than a request per row. The panel is
  // the explicit manual surface, so it probes: the deep read supplies the item
  // counts and pending pull/push each status line renders, at the same cost as
  // the cheap one. The "probe" leaf keeps the deep result out of the cache
  // entry the polling surfaces share, and the ["connector-status", ws] prefix
  // the fetch mutation invalidates covers both.
  const statusesQuery = useQuery({
    queryKey: ["connector-status", workspaceSlug, "batch", connectorIds.join(","), "probe"],
    queryFn: () => fetchConnectorStatuses(api, workspaceSlug, connectorIds, { probe: true }),
    enabled: connectorIds.length > 0,
    staleTime: 30_000,
    retry: false,
  });

  return (
    <PageContainer width="standard">
      <PageHeader
        title={title}
        actions={
          <>
            {actions}
            {list.length > 0 && (
              <ChangeButton
                size="sm"
                onClick={() => setAddOpen(true)}
                data-testid="add-connector-btn"
              >
                <Plus className="size-4" />
                Add connector
              </ChangeButton>
            )}
          </>
        }
      />

      {listError && (
        <Card className="border-destructive/40 bg-destructive/10 text-destructive mt-4 flex items-start gap-2 p-3 text-sm">
          <AlertTriangle className="mt-0.5 size-4 shrink-0" />
          <span>Couldn't load connectors: {errorMessage(listError)}</span>
        </Card>
      )}

      {isLoading ? (
        <div className="mt-4">
          <ConnectionsShape />
        </div>
      ) : list.length === 0 ? (
        <EmptyState onAdd={() => setAddOpen(true)} docsBaseUrl={docsBaseUrl} />
      ) : (
        <div className="mt-4 flex flex-col gap-3">
          {list.map((c) => (
            <ConnectorRow
              key={c.id}
              connector={c}
              workspaceSlug={workspaceSlug}
              projectId={projectId}
              status={statusesQuery.data?.[c.id]}
              statusLoading={statusesQuery.isLoading}
              statusError={statusesQuery.error ? errorMessage(statusesQuery.error) : null}
              onRemove={() => setRemoveTarget(c)}
              firstImport={firstImport}
            />
          ))}
        </div>
      )}

      <AddConnectorDialog
        open={addOpen}
        onOpenChange={setAddOpen}
        workspaceSlug={workspaceSlug}
        projectId={projectId}
        docsBaseUrl={docsBaseUrl}
        onAdded={() => {
          setAddOpen(false);
          void queryClient.invalidateQueries({ queryKey: connectorsKey });
        }}
      />

      <ConfirmDialog
        open={removeTarget !== null}
        onOpenChange={(open) => {
          if (!open) setRemoveTarget(null);
        }}
        title="Remove connector?"
        description={
          removeTarget
            ? `Remove "${removeTarget.name || removeTarget.id}"? This stops syncing; content already fetched into the project is kept.`
            : ""
        }
        confirmLabel="Remove"
        variant="destructive"
        loading={removeMutation.isPending}
        onConfirm={() => {
          if (removeTarget) removeMutation.mutate(removeTarget.id);
        }}
      />
    </PageContainer>
  );
}

// ---------------------------------------------------------------------------
// Connector row
// ---------------------------------------------------------------------------

function ConnectorRow({
  connector,
  workspaceSlug,
  projectId,
  status,
  statusLoading,
  statusError,
  onRemove,
  firstImport,
}: {
  connector: ConnectorInfo;
  workspaceSlug: string;
  projectId: string;
  /** This connector's slice of the panel's batch status read. */
  status?: ConnectorSyncStatus;
  statusLoading: boolean;
  statusError: string | null;
  onRemove: () => void;
  firstImport: ConnectorsPanelProps["firstImport"];
}) {
  const api = useApi();
  const queryClient = useQueryClient();
  const [browseOpen, setBrowseOpen] = useState(false);
  const [secretsOpen, setSecretsOpen] = useState(false);
  const [feedback, setFeedback] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);

  // The list response carries only {id, name, category} — `name` is the
  // user-supplied label (may be empty), so fall back to the connector id.
  const displayName = connector.name || connector.id;

  const fetchMutation = useMutation({
    mutationFn: () => api.fetchConnector(workspaceSlug, connector.id, projectId),
    onMutate: () => {
      setFeedback(null);
      setActionError(null);
    },
    onSuccess: (res) => {
      // A string, not JSX, so the plural is ICU inside t() rather than <Plural>.
      setFeedback(
        t("{count, plural, one {Fetched # item.} other {Fetched # items.}}", {
          count: res.items_fetched,
        }),
      );
    },
    onError: (e) => setActionError(errorMessage(e)),
    // A fetch that failed changes the status too. The panel's status is one
    // batch entry, not a per-connector one, so the invalidation has to reach
    // the whole workspace prefix.
    onSettled: () =>
      void queryClient.invalidateQueries({ queryKey: ["connector-status", workspaceSlug] }),
  });

  const busy = fetchMutation.isPending;
  // The status repeats the error of a fetch started here, which is shown once.
  const problems = [...new Set([actionError, ...(status?.errors ?? [])])].filter(
    (problem): problem is string => !!problem,
  );
  const needsSecrets = (connector.needs_secrets ?? []).length > 0;

  return (
    <Card className="p-4" data-testid={`connector-${connector.id}`}>
      <div className="flex flex-wrap items-start justify-between gap-4 sm:flex-nowrap">
        <div className="flex min-w-0 items-start gap-3">
          <span className="text-muted-foreground bg-muted flex size-9 shrink-0 items-center justify-center rounded-md">
            {iconForCategory(connector.category)}
          </span>
          <div className="min-w-0">
            <div className="flex items-center gap-2">
              <span className="text-foreground truncate text-sm font-medium">{displayName}</span>
              {connector.category && (
                <Badge variant="secondary">{categoryLabel(connector.category)}</Badge>
              )}
            </div>
            {needsSecrets ? (
              <p className="text-destructive mt-1 flex items-center gap-1 text-xs">
                <AlertTriangle className="size-3.5 shrink-0" />
                <span>Stopped. It needs its password or key again.</span>
              </p>
            ) : (
              <StatusLine loading={statusLoading} error={statusError} status={status} />
            )}
            {!!status?.filesNotTranslated &&
              firstImport?.({
                projectId: connector.config?.project_id ?? projectId,
                files: status.filesNotTranslated,
              })}
            {!!status?.filesNotRead && (
              <FilesNotRead
                workspaceSlug={workspaceSlug}
                projectId={connector.config?.project_id ?? projectId}
                connectorId={connector.id}
                files={status.filesNotRead}
              />
            )}
          </div>
        </div>
        <div className="flex shrink-0 items-center gap-2">
          {needsSecrets ? (
            <ChangeButton
              variant="outline"
              size="sm"
              onClick={() => setSecretsOpen(true)}
              data-testid={`connector-secrets-${connector.id}`}
            >
              Enter it again
            </ChangeButton>
          ) : (
            <>
              <Button
                variant="outline"
                size="sm"
                disabled={busy}
                onClick={() => setBrowseOpen(true)}
                data-testid={`connector-browse-${connector.id}`}
              >
                <FileText className="size-4" />
                Browse content
              </Button>
              <ChangeButton
                variant="outline"
                size="sm"
                disabled={busy}
                onClick={() => fetchMutation.mutate()}
                data-testid={`connector-fetch-${connector.id}`}
              >
                {fetchMutation.isPending ? <Loader2 className="size-4 animate-spin" /> : null}
                Fetch now
              </ChangeButton>
            </>
          )}
          <Button
            variant="ghost"
            size="sm"
            disabled={busy}
            onClick={onRemove}
            aria-label={`Remove ${displayName}`}
            data-testid={`connector-remove-${connector.id}`}
          >
            <Trash2 className="size-4" />
          </Button>
        </div>
      </div>

      {connector.type === "forge" && (
        <PullRequestCommentSetting connector={connector} workspaceSlug={workspaceSlug} />
      )}

      {feedback && <p className="text-muted-foreground mt-3 text-xs">{feedback}</p>}
      {problems.map((problem) => (
        <p
          key={problem}
          className="text-destructive mt-3 flex items-start gap-1.5 text-xs"
          data-testid={`connector-error-${connector.id}`}
        >
          <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
          {/* The reason can quote a file. */}
          <span className="min-w-0 break-words" data-sensitive="">
            {problem}
          </span>
        </p>
      ))}

      <ContentBrowserSheet
        open={browseOpen}
        onOpenChange={setBrowseOpen}
        workspaceSlug={workspaceSlug}
        connectorId={connector.id}
        projectId={projectId}
        connectorName={displayName}
      />
      <SecretsDialog
        open={secretsOpen}
        onOpenChange={setSecretsOpen}
        workspaceSlug={workspaceSlug}
        connector={connector}
        connectorName={displayName}
      />
    </Card>
  );
}

// ---------------------------------------------------------------------------
// Secrets dialog
// ---------------------------------------------------------------------------

/**
 * Takes the secrets the server cannot open any more. The rest of the config
 * goes back as the list shows it, so the connector keeps it.
 */
function SecretsDialog({
  open,
  onOpenChange,
  workspaceSlug,
  connector,
  connectorName,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  workspaceSlug: string;
  connector: ConnectorInfo;
  connectorName: string;
}) {
  const api = useApi();
  const queryClient = useQueryClient();
  const [values, setValues] = useState<Record<string, string>>({});
  const [error, setError] = useState<string | null>(null);
  const keys = connector.needs_secrets ?? [];

  const handleOpenChange = (next: boolean) => {
    if (!next) {
      setValues({});
      setError(null);
    }
    onOpenChange(next);
  };

  const saveMutation = useMutation({
    mutationFn: () => {
      const config = { ...connector.config };
      for (const key of keys) config[key] = values[key]?.trim() ?? "";
      return api.updateConnector(workspaceSlug, connector.id, config);
    },
    onMutate: () => setError(null),
    onSuccess: () => {
      handleOpenChange(false);
      void queryClient.invalidateQueries({ queryKey: ["connectors", workspaceSlug] });
      void queryClient.invalidateQueries({ queryKey: ["connector-status", workspaceSlug] });
    },
    onError: (e) => setError(errorMessage(e)),
  });

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent data-testid="connector-secrets-form">
        <DialogHeader>
          <DialogTitle>Connect {connectorName} again</DialogTitle>
          <DialogDescription>
            The server's key changed, so it can't open what it had stored. All other settings stay.
          </DialogDescription>
        </DialogHeader>
        <div className="flex flex-col gap-4 py-1">
          {keys.map((key) => (
            <div key={key} className="flex flex-col gap-1.5">
              <Label htmlFor={`connector-secret-${key}`}>{secretLabel(connector.type, key)}</Label>
              <Input
                id={`connector-secret-${key}`}
                type="password"
                autoComplete="new-password"
                value={values[key] ?? ""}
                onChange={(e) => setValues((prev) => ({ ...prev, [key]: e.target.value }))}
                data-testid={`connector-secret-${key}`}
              />
            </div>
          ))}
          {error && (
            <p className="text-destructive flex items-start gap-1.5 text-xs">
              <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
              <span>{error}</span>
            </p>
          )}
        </div>
        <DialogFooter>
          <Button variant="outline" onClick={() => handleOpenChange(false)}>
            Cancel
          </Button>
          <Button
            onClick={() => saveMutation.mutate()}
            disabled={keys.some((key) => !values[key]?.trim()) || saveMutation.isPending}
          >
            {saveMutation.isPending ? <Loader2 className="size-4 animate-spin" /> : null}
            Save
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

// ---------------------------------------------------------------------------
// Pull request comment setting
// ---------------------------------------------------------------------------

function parseCommentMode(value: string | undefined): PullRequestCommentMode {
  return value === "always" || value === "never" ? value : "not_green";
}

/**
 * When the repository connection's pull request report adds a comment. The
 * check run appears on every pull request whatever this says.
 */
function PullRequestCommentSetting({
  connector,
  workspaceSlug,
}: {
  connector: ConnectorInfo;
  workspaceSlug: string;
}) {
  const api = useApi();
  const queryClient = useQueryClient();
  const stored = parseCommentMode(connector.config?.pr_comment);
  const [mode, setMode] = useState<PullRequestCommentMode>(stored);
  const [error, setError] = useState<string | null>(null);
  const controlId = `pr-comment-${connector.id}`;

  const saveMutation = useMutation({
    mutationFn: (next: PullRequestCommentMode) =>
      api.setPullRequestComment(workspaceSlug, connector.id, next),
    onMutate: () => setError(null),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["connectors", workspaceSlug] });
    },
    onError: (e) => {
      setMode(stored);
      setError(errorMessage(e));
    },
  });

  return (
    <div className="border-border mt-3 border-t pt-1">
      <SettingsRow
        label="Pull request comment"
        htmlFor={controlId}
        help={t(
          "Bowrain reports each pull request's content impact as a check. The comment repeats it on the pull request.",
        )}
      >
        <Select
          value={mode}
          disabled={saveMutation.isPending}
          onValueChange={(v) => {
            const next = parseCommentMode(v);
            setMode(next);
            saveMutation.mutate(next);
          }}
        >
          <SelectTrigger id={controlId} data-testid={`connector-pr-comment-${connector.id}`}>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="not_green">When the check has something to report</SelectItem>
            <SelectItem value="always">On every pull request</SelectItem>
            <SelectItem value="never">Never</SelectItem>
          </SelectContent>
        </Select>
        {error && <p className="text-destructive mt-1 text-xs">{error}</p>}
      </SettingsRow>
    </div>
  );
}

// ---------------------------------------------------------------------------
// Content browser
// ---------------------------------------------------------------------------

// A read-only listing of the content a connector can see. Fetches lazily when
// opened; no actions on items yet.
function ContentBrowserSheet({
  open,
  onOpenChange,
  workspaceSlug,
  connectorId,
  projectId,
  connectorName,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  workspaceSlug: string;
  connectorId: string;
  projectId: string;
  connectorName: string;
}) {
  const api = useApi();

  const {
    data: items,
    isLoading,
    error,
  } = useQuery({
    queryKey: ["connector-content", workspaceSlug, connectorId, projectId],
    queryFn: () => api.listConnectorContent(workspaceSlug, connectorId, projectId),
    enabled: open,
    staleTime: 15_000,
    retry: false,
  });

  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent className="flex w-full flex-col gap-0 sm:max-w-lg">
        <SheetHeader>
          <SheetTitle className="flex items-center gap-2">
            <FileText className="size-4 shrink-0" />
            <span className="truncate">Content · {connectorName}</span>
          </SheetTitle>
          <SheetDescription>
            Items this connector can read. Read-only: use “Fetch now” to pull them into the project.
          </SheetDescription>
        </SheetHeader>

        <div className="mt-4 flex-1 overflow-y-auto">
          {isLoading ? (
            <RowCardsShape rows={5} />
          ) : error ? (
            <Card className="border-destructive/40 bg-destructive/10 text-destructive flex items-start gap-2 p-3 text-sm">
              <AlertTriangle className="mt-0.5 size-4 shrink-0" />
              <span>Couldn't list content: {errorMessage(error)}</span>
            </Card>
          ) : !items || items.length === 0 ? (
            <div className="text-muted-foreground flex flex-col items-center gap-3 px-6 py-12 text-center">
              <span className="bg-muted flex size-12 items-center justify-center rounded-full">
                <FolderOpen className="size-6" />
              </span>
              <p className="text-sm">This connector reports no content yet.</p>
            </div>
          ) : (
            <ul className="flex flex-col gap-2">
              {items.map((item) => (
                <ContentItemRow key={item.ID} item={item} />
              ))}
            </ul>
          )}
        </div>
      </SheetContent>
    </Sheet>
  );
}

function ContentItemRow({ item }: { item: ConnectorContentItem }) {
  const title = item.Name || item.Path || item.ID;
  // Blocks is null on listings; show a count only if the payload ever carries one.
  const blockCount = item.Blocks?.length ?? 0;
  return (
    <li className="border-border/60 flex items-start gap-3 rounded-md border p-3">
      <FileText className="text-muted-foreground mt-0.5 size-4 shrink-0" />
      <div className="min-w-0 flex-1">
        <div className="flex items-center gap-2">
          <span className="text-foreground truncate text-sm font-medium">{title}</span>
          {item.Format && <Badge variant="secondary">{item.Format}</Badge>}
        </div>
        {item.Path && item.Path !== title && (
          <p className="text-muted-foreground mt-0.5 truncate text-xs">{item.Path}</p>
        )}
      </div>
      {blockCount > 0 && (
        <span className="text-muted-foreground shrink-0 text-xs">
          <Plural count={blockCount}>
            <One>{blockCount} block</One>
            <Other>{blockCount} blocks</Other>
          </Plural>
        </span>
      )}
    </li>
  );
}

function StatusLine({
  loading,
  error,
  status,
}: {
  loading: boolean;
  error: string | null;
  status?: ConnectorSyncStatus;
}) {
  if (loading) return <Skeleton className="mt-1.5 h-3.5 w-40" />;
  // No slice in the batch means the server could answer for neither the live
  // service nor the config store — the same "unavailable" as a failed call.
  if (error || !status) {
    return <p className="text-muted-foreground mt-1 text-xs">Status unavailable</p>;
  }

  const lastSync = status.lastSync ? new Date(status.lastSync) : null;
  const lastSyncValid = lastSync && !Number.isNaN(lastSync.getTime()) && lastSync.getTime() > 0;

  return (
    <div className="text-muted-foreground mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs">
      <span className="inline-flex items-center gap-1">
        <Clock className="size-3.5" />
        {lastSyncValid ? `Synced ${lastSync.toLocaleString()}` : "Never synced"}
      </span>
      <span>
        <Plural count={status.itemCount}>
          <One>{status.itemCount} item</One>
          <Other>{status.itemCount} items</Other>
        </Plural>
      </span>
      {status.pendingPull > 0 && <Badge variant="secondary">{status.pendingPull} to pull</Badge>}
      {status.pendingPush > 0 && <Badge variant="secondary">{status.pendingPush} to push</Badge>}
      {status.errors.length > 0 && (
        <Badge variant="destructive">
          <Plural count={status.errors.length}>
            <One>{status.errors.length} error</One>
            <Other>{status.errors.length} errors</Other>
          </Plural>
        </Badge>
      )}
    </div>
  );
}

// ---------------------------------------------------------------------------
// Empty state
// ---------------------------------------------------------------------------

function EmptyState({ onAdd, docsBaseUrl }: { onAdd: () => void; docsBaseUrl: string }) {
  return (
    <Card className="mt-4 flex flex-col items-center gap-3 px-6 py-12 text-center">
      <span className="text-muted-foreground bg-muted flex size-12 items-center justify-center rounded-full">
        <Plug className="size-6" />
      </span>
      <h2 className="text-foreground text-base font-medium">
        No connectors in the projects you can view
      </h2>
      <p className="text-muted-foreground max-w-md text-sm">
        Connect a website, a design file or a repository to fetch its content into this project. A
        repository also gets the translations back, as a pull request.
      </p>
      <div className="mt-1 flex items-center gap-3">
        <ChangeButton onClick={onAdd} data-testid="add-connector-btn">
          <Plus className="size-4" />
          Add connector
        </ChangeButton>
        <a
          href={docsBaseUrl}
          target="_blank"
          rel="noopener noreferrer"
          className="text-primary text-sm underline-offset-4 hover:underline"
        >
          Learn about connectors
        </a>
      </div>
    </Card>
  );
}

// ---------------------------------------------------------------------------
// Add dialog
// ---------------------------------------------------------------------------

function AddConnectorDialog({
  open,
  onOpenChange,
  workspaceSlug,
  projectId,
  docsBaseUrl,
  onAdded,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  workspaceSlug: string;
  projectId: string;
  docsBaseUrl: string;
  onAdded: () => void;
}) {
  const api = useApi();
  const { capture } = useAnalytics();
  const [type, setType] = useState("");
  const [values, setValues] = useState<Record<string, string>>({});
  const [error, setError] = useState<string | null>(null);

  const typeDef = type ? CONNECTOR_TYPE_BY_ID.get(type) : undefined;

  const reset = () => {
    setType("");
    setValues({});
    setError(null);
  };

  const handleOpenChange = (next: boolean) => {
    if (!next) reset();
    onOpenChange(next);
  };

  const missingRequired = useMemo(() => {
    if (!typeDef) return true;
    return typeDef.fields.some((f) => f.required && !values[f.key]?.trim());
  }, [typeDef, values]);

  const addMutation = useMutation({
    mutationFn: () => {
      const config: Record<string, string> = {};
      for (const [k, v] of Object.entries(values)) {
        if (v.trim()) config[k] = v.trim();
      }
      if (typeDef?.fixed) Object.assign(config, typeDef.fixed);
      if (typeDef?.projectScoped) config.project_id = projectId;
      return api.addConnector(workspaceSlug, type, config);
    },
    onSuccess: () => {
      capture(AnalyticsEvents.connectorAdded, { connector_type: type });
      reset();
      onAdded();
    },
    onError: (e) => setError(errorMessage(e)),
  });

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent
        data-testid="connector-form"
        onInteractOutside={(e: Event) => e.preventDefault()}
      >
        <DialogHeader>
          <DialogTitle>Add connector</DialogTitle>
          <DialogDescription>
            Connect a remote system to this workspace. Credentials are write-only: the server uses
            them to sync and this interface never displays them again.
          </DialogDescription>
        </DialogHeader>

        <div className="flex flex-col gap-4 py-1">
          <div className="flex flex-col gap-1.5">
            <Label>Type</Label>
            <Select
              value={type}
              onValueChange={(v) => {
                setType(v);
                setValues({});
                setError(null);
              }}
            >
              <SelectTrigger data-testid="connector-type">
                <SelectValue placeholder="Select a system…" />
              </SelectTrigger>
              <SelectContent>
                {CONNECTOR_TYPES.map((t) => (
                  <SelectItem key={t.type} value={t.type}>
                    <span className="flex items-center gap-2">
                      {t.icon}
                      {t.label} · {t.category}
                    </span>
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            {typeDef && (
              <p className="text-muted-foreground text-xs">
                {typeDef.description}{" "}
                <a
                  href={typeDef.docsSlug ? `${docsBaseUrl}/${typeDef.docsSlug}` : docsBaseUrl}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="text-primary underline-offset-4 hover:underline"
                >
                  Setup guide
                </a>
              </p>
            )}
          </div>

          {typeDef?.fields.map((f) => (
            <div key={f.key} className="flex flex-col gap-1.5">
              <Label htmlFor={`connector-field-${f.key}`}>
                {f.label}
                {f.required && <span className="text-destructive"> *</span>}
              </Label>
              <Input
                id={`connector-field-${f.key}`}
                type={f.secret ? "password" : "text"}
                autoComplete={f.secret ? "new-password" : "off"}
                value={values[f.key] ?? ""}
                placeholder={f.placeholder}
                onChange={(e) => setValues((prev) => ({ ...prev, [f.key]: e.target.value }))}
                data-testid={`connector-field-${f.key}`}
              />
              {f.help && <p className="text-muted-foreground text-xs">{f.help}</p>}
            </div>
          ))}

          {error && (
            <p
              className={cn(
                "text-destructive flex items-start gap-1.5 text-xs",
                !typeDef && "hidden",
              )}
            >
              <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
              <span>{error}</span>
            </p>
          )}
        </div>

        <DialogFooter>
          <Button variant="outline" onClick={() => handleOpenChange(false)}>
            Cancel
          </Button>
          <Button
            onClick={() => addMutation.mutate()}
            disabled={!typeDef || missingRequired || addMutation.isPending}
          >
            {addMutation.isPending ? <Loader2 className="size-4 animate-spin" /> : null}
            Add connector
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
