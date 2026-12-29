// Share: how far one project's rules reach, as two rungs in one list. On this
// Mac, the workspace every clone and worktree here reads. Managed on Bowrain,
// the server a recipe's `server:` block connects to, which keeps the context
// every machine that syncs the project reads.
//
// The list marks the rung the project stands on: Bowrain's once the backend
// reports that the server keeps the context, this Mac's otherwise. The facts
// and actions sit under the rung they belong to: the workspace under this
// Mac's while it is current, and the server, the counts and Sync now under
// Bowrain's once the recipe connects to one. Sync now is the sync `kapi
// context sync` runs, and `kapi pull`, `push` and `up` run it too. Its result,
// or its error word for word, stays under the rung until the next sync.

import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import type { OverviewPort } from "@neokapi/project-screens";
import { t } from "@neokapi/i18n-react/runtime";
import { ExternalLink, Eye, Laptop, Server, TriangleAlert } from "lucide-react";
import {
  Badge,
  Button,
  ErrorNotice,
  LoadingSpinner,
  RowsShape,
  PageHeader,
  SimpleTooltip,
  When,
  parseAppError,
} from "@neokapi/ui-primitives";
import { qk } from "../lib/queryKeys";
import { useInvalidateOnEvent } from "../hooks/useInvalidateOnEvent";
import { useShortenHome } from "../hooks/useShortenHome";
import { VenuePreviewSheet } from "./VenuePreviewSheet";
import { usePreviewPort } from "../lib/previewPort";
import { api } from "../hooks/useApi";
import type {
  ContextSyncResult,
  WaitingChange,
  ProjectServer,
  ProjectSharing,
  ShareRungID,
  ShareView,
  SyncStatus,
} from "../types/api";

/**
 * Where About Bowrain leads. Bowrain's own docs describe it; the kapi docs the
 * Help panel reads describe kapi alone.
 */
export const BOWRAIN_ABOUT_URL = "https://bowrain.cloud/docs/getting-started/kapi-vs-bowrain";

/** The command that connects a project to a Bowrain server. */
export const BOWRAIN_SHARE_COMMAND = "kapi init --server";

/** The rungs of the ladder, nearest first. */
export const RUNGS: ShareRungID[] = ["machine", "server"];

/** True when Bowrain keeps the project's context, so a sync has a place to reach. */
export function syncsThroughVenue(sharing: ProjectSharing): boolean {
  return sharing.kind === "server";
}

/** The rung a project stands on: Bowrain's once the server keeps its context. */
export function currentRung(view: ShareView): ShareRungID {
  return syncsThroughVenue(view.sharing) ? "server" : "machine";
}

/** The rungs a project has reached. This Mac always is; Bowrain's once the recipe connects to a server. */
export function reachedRungs(view: ShareView): Record<ShareRungID, boolean> {
  return {
    machine: true,
    server: currentRung(view) === "server",
  };
}

/** The last `n` segments of a path, so `…/kapi/workspaces/default` reads `workspaces/default`. */
export function lastSegments(path: string, n: number): string {
  return path
    .split(/[\\/]+/)
    .filter(Boolean)
    .slice(-n)
    .join("/");
}

/** True when a sync wrote or removed any rules file. */
export function syncWroteRulesFiles(result: ContextSyncResult): boolean {
  return (result.rules_files?.files ?? []).some((f) => f.action !== "unchanged");
}

export interface SharePanelProps {
  tabID: string;
  /** The open project's name, which the preview sheet shows. */
  projectName?: string;
  /** A pre-loaded page for Storybook and tests, which reach no backend. */
  view?: ShareView;
  /**
   * A tab over a project's context alone, with no checkout here. Sharing is
   * named in kapi.yaml, so no rung can be set up from it.
   */
  contextOnly?: boolean;
  /** What Preview reads through, for Storybook and tests; the tab's own project otherwise. */
  previewPort?: OverviewPort;
}

export function SharePanel({
  tabID,
  projectName,
  view: given,
  contextOnly,
  previewPort: givenPort,
}: SharePanelProps) {
  const qc = useQueryClient();
  const [previewing, setPreviewing] = useState(false);
  const [result, setResult] = useState<ContextSyncResult | null>(null);
  const [syncError, setSyncError] = useState<string | null>(null);

  const key = qk.shareView(tabID);
  const query = useQuery({
    queryKey: key,
    queryFn: () => api.shareView(tabID),
    enabled: !given,
    placeholderData: (previous) => previous,
  });
  // A sync from a terminal or another machine moves the counts.
  useInvalidateOnEvent("workspace:changed", [key]);

  const refresh = () => {
    void qc.invalidateQueries({ queryKey: key });
    void qc.invalidateQueries({ queryKey: qk.workspaceProjects() });
  };

  const sync = useMutation({
    mutationFn: () => api.syncProjectContext(tabID),
    onMutate: () => {
      setResult(null);
      setSyncError(null);
    },
    onSuccess: (r) => setResult(r ?? null),
    onError: (e) => setSyncError(parseAppError(e).title),
    onSettled: refresh,
  });

  const view = given ?? query.data ?? null;
  const preview = usePreviewPort(tabID, view);
  const previewPort = givenPort ?? preview.port;
  if (query.error && !given) {
    return (
      <ErrorNotice
        error={query.error}
        title="How far this project's rules reach could not be read"
      />
    );
  }
  if (!view) {
    return query.isLoading ? (
      <div>
        <PageHeader help="share" className="mb-5" title={t("Sharing")} />
        <RowsShape look="card" rows={RUNGS.length} mark="icon" second />
      </div>
    ) : null;
  }

  const reached = reachedRungs(view);
  const current = currentRung(view);

  return (
    <div data-slot="share-panel">
      <PageHeader help="share" className="mb-5" title={t("Sharing")} />
      <ol
        data-slot="share-ladder"
        aria-label={t("How far your rules reach")}
        className="divide-y divide-border rounded-lg border border-border"
      >
        {RUNGS.map((rung) => (
          <RungRow
            key={rung}
            rung={rung}
            view={view}
            current={current === rung}
            reached={reached[rung]}
          >
            {rung === "machine" && current === "machine" && (
              <MachineDetail view={view} contextOnly={contextOnly} />
            )}
            {rung === "server" && (
              <VenueDetail
                view={view}
                contextOnly={contextOnly}
                onPreview={contextOnly ? undefined : () => setPreviewing(true)}
              />
            )}
            {rung === "server" && syncsThroughVenue(view.sharing) && (
              <SyncDetail
                sharing={view.sharing}
                onSync={() => sync.mutate()}
                syncing={sync.isPending}
                result={result}
                syncError={syncError}
              />
            )}
          </RungRow>
        ))}
      </ol>

      {!contextOnly && (
        <VenuePreviewSheet
          open={previewing}
          onOpenChange={setPreviewing}
          projectName={projectName || t("This project")}
          port={previewPort}
          source={preview.source}
          serverURL={venueServer(view.sharing.venue_url)}
          projectURL={venueLink(view.sharing)}
          signedOut={!!view.sharing.venue_host && !view.signed_in}
        />
      )}
    </div>
  );
}

/** One rung: its mark, name and reach, the Current badge, and what sits under it. */
function RungRow({
  rung,
  view,
  current,
  reached,
  children,
}: {
  rung: ShareRungID;
  view: ShareView;
  current: boolean;
  reached: boolean;
  children?: React.ReactNode;
}) {
  return (
    <li
      data-slot="share-rung"
      data-rung={rung}
      data-current={current || undefined}
      data-reached={reached || undefined}
      aria-current={current ? "step" : undefined}
      className="px-4 py-3"
    >
      <div className="flex min-h-6 items-center gap-3">
        <RungIcon rung={rung} reached={reached} />
        <div className="min-w-0 flex-1">
          <p className="text-sm font-medium">
            <RungName rung={rung} />
          </p>
          <p data-slot="share-reach" className="text-[11px] text-muted-foreground">
            <RungReach rung={rung} view={view} />
          </p>
        </div>
        {current && (
          <Badge variant="secondary" data-slot="share-current" className="shrink-0">
            Current
          </Badge>
        )}
      </div>
      {children}
    </li>
  );
}

/** A rung's name, written here so it is translated. */
function RungName({ rung }: { rung: ShareRungID }) {
  switch (rung) {
    case "machine":
      return <>On this Mac</>;
    case "server":
      return <>Managed on Bowrain</>;
  }
}

/**
 * What reaching a rung changes for the person. Once Bowrain keeps the
 * context, its rung says instead how many rules travel and when this Mac
 * last synced.
 */
function RungReach({ rung, view }: { rung: ShareRungID; view: ShareView }) {
  switch (rung) {
    case "machine":
      return <>Your rules, your assistants</>;
    case "server":
      return syncsThroughVenue(view.sharing) ? (
        <SyncStanding view={view} />
      ) : (
        <>A team queue, who kept what, the same screens in a browser</>
      );
  }
}

/** "12 rules · synced 10:03", for a project whose context Bowrain keeps. */
function SyncStanding({ view }: { view: ShareView }) {
  const contacted = view.sharing.status?.contacted;
  return (
    <span data-slot="share-sync-standing">
      {view.rules !== undefined && (
        <span className="tabular-nums">
          {t("{count, plural, one {# rule} other {# rules}}", { count: view.rules })}
        </span>
      )}
      {view.rules !== undefined && " · "}
      {contacted ? (
        <span data-slot="share-last-sync">
          synced <ContactTime iso={contacted} />
        </span>
      ) : (
        <span data-slot="share-last-sync">not synced from this Mac yet</span>
      )}
    </span>
  );
}

function RungIcon({ rung, reached }: { rung: ShareRungID; reached: boolean }) {
  const props = {
    size: 15,
    "aria-hidden": true,
    className: reached ? "shrink-0 text-foreground" : "shrink-0 text-muted-foreground",
  };
  switch (rung) {
    case "machine":
      return <Laptop {...props} />;
    case "server":
      return <Server {...props} />;
  }
}

/** The facts under a rung, one labelled row each. */
function Facts({ children }: { children: React.ReactNode }) {
  return (
    <dl className="mt-3 ml-7 grid grid-cols-[auto_minmax(0,1fr)] items-center gap-x-4 gap-y-1.5">
      {children}
    </dl>
  );
}

function Fact({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <>
      <dt className="text-[11px] text-muted-foreground">{label}</dt>
      <dd className="flex min-w-0 items-center gap-1.5 text-sm">{children}</dd>
    </>
  );
}

/** A path, place, host or command: a value of the project's own, in the mono font. */
function MonoChip({ slot, children }: { slot: string; children: React.ReactNode }) {
  return (
    <Badge
      variant="outline"
      data-slot={slot}
      translate="no"
      className="max-w-full truncate font-mono text-[11px] font-normal text-muted-foreground"
    >
      {children}
    </Badge>
  );
}

/** The actions under a rung, in one row. */
function Actions({ children }: { children: React.ReactNode }) {
  return <div className="mt-3 ml-7 flex flex-wrap items-center gap-2">{children}</div>;
}

/** Why a context-only tab offers no change. */
function NeedsCheckout() {
  return (
    <p data-slot="share-needs-checkout" className="mt-3 ml-7 text-[11px] text-muted-foreground">
      Sharing is set in the project&apos;s <span translate="no">kapi.yaml</span>, so it needs the
      project&apos;s files on this computer.
    </p>
  );
}

/** What reading the recipe reported, word for word. */
function ViewError({ error }: { error: string }) {
  return (
    <div className="mt-3 ml-7">
      <p className="flex items-center gap-1.5 text-sm text-warning-ink">
        <TriangleAlert size={14} aria-hidden className="shrink-0" />
        <span>kapi.yaml could not be read.</span>
      </p>
      <p
        data-slot="share-view-error"
        className="mt-1 font-mono text-[11px] text-muted-foreground"
        translate="no"
      >
        {error}
      </p>
    </div>
  );
}

function MachineDetail({ view, contextOnly }: { view: ShareView; contextOnly?: boolean }) {
  const shorten = useShortenHome();
  const workspace = view.sharing.workspace;
  return (
    <>
      <Facts>
        <Fact label={t("Workspace")}>
          <SimpleTooltip content={<span translate="no">{shorten(workspace)}</span>}>
            <span
              tabIndex={0}
              className="inline-flex min-w-0 rounded-md outline-none focus-visible:ring-2 focus-visible:ring-ring/50"
            >
              <MonoChip slot="share-workspace">{lastSegments(workspace, 2)}</MonoChip>
            </span>
          </SimpleTooltip>
        </Fact>
      </Facts>
      {view.error && <ViewError error={view.error} />}
      {contextOnly && <NeedsCheckout />}
    </>
  );
}

/** Under Bowrain's rung once it keeps the context: the counts, Sync now and its result. */
function SyncDetail({
  sharing,
  onSync,
  syncing,
  result,
  syncError,
}: {
  sharing: ProjectSharing;
  onSync: () => void;
  syncing: boolean;
  result: ContextSyncResult | null;
  syncError: string | null;
}) {
  const status = sharing.status;
  return (
    <>
      <Facts>
        <Standing status={status} />
      </Facts>
      {status?.error && (
        <div className="mt-3 ml-7">
          <p className="flex items-center gap-1.5 text-sm text-warning-ink">
            <TriangleAlert size={14} aria-hidden className="shrink-0" />
            <span>The server could not be reached.</span>
          </p>
          <p
            data-slot="share-status-error"
            className="mt-1 font-mono text-[11px] text-muted-foreground"
            translate="no"
          >
            {status.error}
          </p>
        </div>
      )}
      <Actions>
        <Button size="sm" data-slot="share-sync" disabled={syncing} onClick={onSync}>
          Sync now
        </Button>
        {syncing && <LoadingSpinner size="sm" />}
      </Actions>
      {result && <SyncResultLine result={result} />}
      {syncError && (
        <p
          data-slot="share-sync-error"
          role="alert"
          className="mt-2 ml-7 font-mono text-xs whitespace-pre-wrap text-destructive"
          translate="no"
        >
          {syncError}
        </p>
      )}
    </>
  );
}

/**
 * How far apart this Mac and the place were at the last sync. When that was
 * is on the rung's own line above.
 */
function Standing({ status }: { status?: SyncStatus }) {
  const contacted = status?.contacted;
  return (
    <>
      <Fact label={t("To push")}>
        <span data-slot="share-to-push" className="tabular-nums">
          {status?.to_push ?? 0}
        </span>
      </Fact>
      <Fact label={t("To pull")}>
        <span data-slot="share-to-pull" className="tabular-nums">
          {contacted ? status?.to_pull : <>Known after the first sync</>}
        </span>
      </Fact>
    </>
  );
}

/** The time of the last contact; the date too when it was not today. */
function ContactTime({ iso }: { iso: string }) {
  const d = new Date(iso);
  const today = new Date();
  const sameDay =
    d.getFullYear() === today.getFullYear() &&
    d.getMonth() === today.getMonth() &&
    d.getDate() === today.getDate();
  return <When iso={iso} dateStyle={sameDay ? "none" : "medium"} timeStyle="short" />;
}

/** What applies in this checkout until somebody approves the change. */
function untilApproved({ kind, change }: WaitingChange): string {
  const voice = kind === "voice";
  switch (change) {
    case "removed":
      return t("still applies");
    case "changed":
      return voice ? t("applies in its old version") : t("applies in its old wording");
    default:
      return voice ? t("doesn't apply") : t("is a suggestion, and a check doesn't fail on it");
  }
}

/** What one sync did: "Pulled 3, pushed 2, rules files written". */
function SyncResultLine({ result }: { result: ContextSyncResult }) {
  const pulled = result.pull?.merged ?? 0;
  const pushed = result.push?.pushed ?? 0;
  return (
    <div data-slot="share-sync-result" className="mt-2 ml-7">
      <p className="text-sm">
        {syncWroteRulesFiles(result)
          ? t("Pulled {pulled}, pushed {pushed}, rules files written", { pulled, pushed })
          : t("Pulled {pulled}, pushed {pushed}", { pulled, pushed })}
      </p>
      {(result.pull?.passed_over?.length ?? 0) > 0 && (
        <p data-slot="share-sync-passed-over" className="mt-1 text-[11px] text-muted-foreground">
          {t("Passed over, not read:")}{" "}
          <span className="font-mono" translate="no">
            {result.pull?.passed_over?.map((name) => JSON.stringify(name)).join(", ")}
          </span>
          {(result.pull?.passed_over_total ?? 0) > (result.pull?.passed_over?.length ?? 0) &&
            t(", and {more} more", {
              more: (result.pull?.passed_over_total ?? 0) - (result.pull?.passed_over?.length ?? 0),
            })}
        </p>
      )}
      {(result.pull?.waiting?.length ?? 0) > 0 && (
        <div data-slot="share-sync-waiting" className="mt-1 text-xs text-muted-foreground">
          <p>{t("These changes wait for approval. Until then:")}</p>
          <ul className="list-disc pl-4">
            {/* Two rules can name the same word, so the position is part of the key. */}
            {result.pull?.waiting?.map((change, i) => (
              <li key={`${i} ${change.kind} ${change.name}`}>
                <span translate="no" className="font-medium text-foreground">
                  {change.name}
                </span>{" "}
                {untilApproved(change)}
              </li>
            ))}
          </ul>
        </div>
      )}
      {(result.push?.in_effect?.length ?? 0) > 0 && (
        <p data-slot="share-sync-in-effect" className="mt-1 text-xs text-muted-foreground">
          {t(
            "In effect without a review, because you own the workspace and nobody else can approve this:",
          )}{" "}
          <span translate="no">{result.push?.in_effect?.join("; ")}</span>
        </p>
      )}
      {(result.push?.left_to_review?.length ?? 0) > 0 && (
        <p data-slot="share-sync-left-to-review" className="mt-1 text-xs text-muted-foreground">
          {t("Saved as a suggestion. A reviewer decides the change already proposed to:")}{" "}
          <span translate="no">{result.push?.left_to_review?.join("; ")}</span>
        </p>
      )}
      {(result.push?.outside_region?.length ?? 0) > 0 && (
        <p data-slot="share-sync-outside-region" className="mt-1 text-xs text-muted-foreground">
          {t("Saved as a suggestion, because these terms are outside the region you manage:")}{" "}
          <span translate="no">{result.push?.outside_region?.join("; ")}</span>
        </p>
      )}
      {result.rules_files_error && (
        <p className="mt-1 text-[11px] text-muted-foreground">
          The rules files could not be written:{" "}
          <span className="font-mono" translate="no">
            {result.rules_files_error}
          </span>
        </p>
      )}
    </div>
  );
}

/**
 * Under Bowrain's rung: Preview, which draws the project as a Bowrain project
 * page draws it, beside a link. Until the recipe connects to a server the
 * link reads about Bowrain, followed by the command that connects it, which
 * needs the kapi-bowrain plugin; once it does, the server and workspace, and
 * the link opens the project there. A tab with no checkout leaves out the
 * command and Preview, since neither reads anything from there.
 */
function VenueDetail({
  view,
  contextOnly,
  onPreview,
}: {
  view: ShareView;
  contextOnly?: boolean;
  /** Open the preview. Absent, the rung draws no Preview. */
  onPreview?: () => void;
}) {
  const sharing = view.sharing;
  const preview = onPreview && (
    <Button size="sm" variant="secondary" data-slot="share-preview-venue" onClick={onPreview}>
      <Eye size={13} aria-hidden />
      Preview
    </Button>
  );
  if (currentRung(view) !== "server") {
    return (
      <Actions>
        {preview}
        <Button size="sm" variant="outline" asChild>
          <a
            href={BOWRAIN_ABOUT_URL}
            target="_blank"
            rel="noopener noreferrer"
            data-slot="share-about-bowrain"
          >
            About Bowrain
            <ExternalLink size={13} aria-hidden />
          </a>
        </Button>
        {!contextOnly && <MonoChip slot="share-bowrain-command">{BOWRAIN_SHARE_COMMAND}</MonoChip>}
        {!contextOnly && !view.bowrain_plugin && (
          <span data-slot="share-bowrain-plugin" className="text-[11px] text-muted-foreground">
            Needs the <span translate="no">kapi-bowrain</span> plugin
          </span>
        )}
      </Actions>
    );
  }
  const venue = venueParts(sharing.venue_url);
  const link = venueLink(sharing);
  return (
    <>
      <Facts>
        <Fact label={t("Server")}>
          <MonoChip slot="share-server">{sharing.venue_host || t("A Bowrain server")}</MonoChip>
        </Fact>
        {venue.workspace && (
          <Fact label={t("Workspace")}>
            <MonoChip slot="share-venue-workspace">{venue.workspace}</MonoChip>
          </Fact>
        )}
      </Facts>
      {(preview || link) && (
        <Actions>
          {preview}
          {link && (
            <Button size="sm" variant="outline" asChild>
              <a
                href={link}
                target="_blank"
                rel="noopener noreferrer"
                data-slot="share-open-bowrain"
              >
                Open the project
                <ExternalLink size={13} aria-hidden />
              </a>
            </Button>
          )}
        </Actions>
      )}
    </>
  );
}

/**
 * The project's Bowrain URL when it is safe to open: http or https, on the
 * host the recipe names. The URL comes from the recipe's `server:` block,
 * which anyone who can commit to the project writes, so any other scheme,
 * such as `javascript:`, is refused rather than handed to the webview.
 */
export function venueLink(
  sharing: Pick<ProjectSharing, "venue_url" | "venue_host">,
): string | null {
  if (!sharing.venue_url) return null;
  let url: URL;
  try {
    url = new URL(sharing.venue_url);
  } catch {
    return null;
  }
  if (url.protocol !== "https:" && url.protocol !== "http:") return null;
  // The host may carry a port, as the backend reports it from the URL's host.
  const host = sharing.venue_host;
  if (host && url.hostname !== host && url.host !== host) return null;
  return url.href;
}

/**
 * The project's Review on its Bowrain server, where the team decides, when the
 * URL is safe to open and names the workspace and the project.
 */
export function venueReviewLink(server: ProjectServer | null | undefined): string | null {
  const link = venueLink({ venue_url: server?.url, venue_host: server?.host });
  const { workspace, project } = venueParts(link ?? undefined);
  if (!link || !workspace || !project) return null;
  const url = new URL(`/${workspace}/review`, link);
  url.searchParams.set("project", project);
  if (server?.stream && server.stream !== "main") url.searchParams.set("stream", server.stream);
  return url.href;
}

/** The server a Bowrain project URL is on: its scheme and host. */
export function venueServer(url?: string): string | undefined {
  if (!url) return undefined;
  try {
    return new URL(url).origin;
  } catch {
    return undefined;
  }
}

/** The workspace and project a Bowrain URL names: its path, without slashes. */
export function venueProject(url?: string): string {
  if (!url) return "";
  try {
    return new URL(url).pathname.replace(/^\/+|\/+$/g, "");
  } catch {
    return "";
  }
}

/**
 * A Bowrain project URL's workspace and project. A URL of two segments names
 * both, and `/projects/<id>` names a project with no workspace.
 */
export function venueParts(url?: string): { workspace?: string; project?: string } {
  const segments = venueProject(url).split("/").filter(Boolean);
  if (segments.length === 2 && segments[0] !== "projects") {
    return { workspace: segments[0], project: segments[1] };
  }
  return { project: segments[segments.length - 1] };
}
