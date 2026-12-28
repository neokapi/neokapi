// Home: what needs the reader and what changed, in the picked project or in
// every project they may open. The number of "Needs you" is the one beside
// Review in the menu, read by the same query. Beside them stands how the
// translations are doing: by language in a project, by project in a workspace.

import { useEffect, useMemo, useState, type ReactNode } from "react";
import { Link, useNavigate, useRouteContext, useSearch } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient, useSuspenseQuery } from "@tanstack/react-query";
import {
  AnalyticsEvents,
  ConnectorDelivery,
  FeedView,
  FilesNotRead,
  FirstRun,
  LanguageStanding,
  ProjectFormDialog,
  ProjectStanding,
  ProjectStandings,
  StandingShape,
  fetchConnectorStatuses,
  useAnalytics,
  useApi,
  type ProjectFormData,
  type ProjectInfo,
} from "@neokapi/ui";
import { NeedsYou } from "@neokapi/project-screens";
import {
  Button,
  ChangeButton,
  EmptyState,
  ErrorNotice,
  PageContainer,
  PageHeader,
  SectionHeading,
  useIsMobile,
} from "@neokapi/ui-primitives";
import { Plus } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";
import {
  projectQueryOptions,
  projectsQueryOptions,
  reviewCountsQueryOptions,
  translationDashboardQueryOptions,
} from "../../queries";
import { usePlatform } from "../../platform";
import type { WorkspaceRouteContext } from "..";
import type { UploadOutcome } from "../../passage-link";
import { inProject, useProjectScope } from "../project-scope";
import { DraftingLine, useFirstImportAsked, usePausedWork } from "./drafting";
import { feedCoordinates, type FeedSearch } from "./feed-address";
import { useFeedLink } from "./feed-link";
import type { ScreensScope } from "./project-screens-port";

/** How many projects the list shows at first, and how many more it adds. */
const PROJECTS = 8;
/** How many it shows on a phone, where it stands above what changed. */
const PROJECTS_ON_A_PHONE = 3;

function useHomeWorkspace() {
  return useRouteContext({ strict: false }) as WorkspaceRouteContext;
}

/** The two questions of Home, with `children` beside them. */
function HomePage({
  title,
  actions,
  picked,
  languages,
  empty,
  children,
}: {
  title: string;
  actions?: ReactNode;
  /** The picked project. Without one the page is about all of them. */
  picked?: ScreensScope;
  /** The languages to narrow the feed to. */
  languages?: string[];
  /** Stands where nothing changed yet. */
  empty?: ReactNode;
  children: ReactNode;
}) {
  const api = useApi();
  const ws = useHomeWorkspace().activeWorkspace.slug;
  const { projectId, stream } = picked ?? {};
  const counts = useQuery(reviewCountsQueryOptions(api, ws, projectId, stream));
  const paused = usePausedWork(ws, picked);
  const link = useFeedLink(ws, projectId);
  const navigate = useNavigate();
  const { since, until, at } = useSearch({ strict: false }) as FeedSearch;
  const coordinates = useMemo(() => feedCoordinates({ at }), [at]);

  useEffect(() => {
    document.title = `${title} · Bowrain`;
  }, [title]);

  return (
    <PageContainer width="wide" data-testid="home">
      <PageHeader title={title} actions={actions} />
      <div className="grid gap-x-10 gap-y-8 lg:grid-cols-[minmax(0,1fr)_21rem] lg:grid-rows-[auto_1fr]">
        <NeedsYou
          counts={counts.data}
          error={counts.data ? undefined : counts.error}
          paused={paused}
          link={(to, props) => (
            <Link
              to="/$workspace/review"
              params={{ workspace: ws }}
              search={{ ...inProject(projectId, stream), ...to }}
              {...props}
            />
          )}
        />
        {/* On a narrow page this stands between the two. */}
        <aside className="min-w-0 space-y-8 lg:col-start-2 lg:row-span-2 lg:row-start-1">
          {children}
        </aside>
        <FeedView
          workspace={ws}
          projectId={projectId}
          heading={<SectionHeading>{t("What changed")}</SectionHeading>}
          languages={languages}
          link={link}
          empty={empty}
          since={since}
          until={until}
          coordinates={coordinates}
          onClearNarrowing={() =>
            void navigate({
              to: "/$workspace",
              params: { workspace: ws },
              search: inProject(projectId, stream),
            })
          }
        />
      </div>
    </PageContainer>
  );
}

interface NewProject {
  name: string;
  source: string;
  targets: string[];
  files?: File[];
  sample?: true;
}

/** Creates a project, puts the files in it, and opens it, at its documents when a file was not taken. */
function useCreateProject() {
  const api = useApi();
  const navigate = useNavigate();
  const qc = useQueryClient();
  const { capture } = useAnalytics();
  const ws = useHomeWorkspace().activeWorkspace.slug;
  return useMutation({
    mutationFn: async ({ name, source, targets, files = [], sample }: NewProject) => {
      const project = await api.createProject(ws, name, source, targets);
      // Counts and languages, never the name.
      capture(AnalyticsEvents.projectCreateSubmitted, {
        source_language: source,
        target_count: targets.length,
        file_count: files.length,
        ...(sample && { sample }),
      });
      if (files.length === 0) return { project };
      // The project is there either way, and its documents page takes the files
      // again.
      const upload = await api.uploadFiles(ws, project.id, files).then(
        (result): UploadOutcome => ({ result }),
        (err: unknown): UploadOutcome => ({
          failed: err instanceof Error ? err.message : String(err),
        }),
      );
      return { project, upload };
    },
    onSuccess: ({ project, upload }) => {
      void qc.invalidateQueries({ queryKey: ["projects", ws] });
      const { failed, result } = upload ?? {};
      const refused = !!failed || !!result?.skipped?.length || !!result?.not_taken?.length;
      void navigate({
        to: refused ? "/$workspace/content" : "/$workspace",
        params: { workspace: ws },
        search: inProject(project.id),
        ...(refused && { state: { upload } }),
      });
    },
  });
}

/** Home of every project of the workspace. */
export function WorkspaceHomeRoute() {
  const api = useApi();
  const navigate = useNavigate();
  const platform = usePlatform();
  const { activeWorkspace, contextScanAvailable } = useHomeWorkspace();
  const ws = activeWorkspace.slug;
  const { data: projects } = useSuspenseQuery(projectsQueryOptions(api, ws));
  const create = useCreateProject();
  const [creating, setCreating] = useState(false);
  const [files, setFiles] = useState<File[]>([]);

  const dialog = (
    <ProjectFormDialog
      open={creating}
      onOpenChange={(open) => {
        setCreating(open);
        // Dropped files stay for another try.
        if (!open) create.reset();
      }}
      workspaceLanguages={activeWorkspace.languages}
      saving={create.isPending}
      error={create.error}
      onSubmit={(p: ProjectFormData) =>
        create.mutate({
          name: p.name,
          source: p.default_source_language,
          targets: p.target_languages,
          files,
        })
      }
    />
  );

  if (projects.length === 0) {
    const open = (to: "/$workspace/context/scan" | "/$workspace/settings/people") => () =>
      void navigate({ to, params: { workspace: ws } });
    return (
      <>
        {create.error && !creating && (
          <ErrorNotice error={create.error} title={t("The project was not created")} />
        )}
        <FirstRun
          workspaceName={activeWorkspace.name}
          serverUrl={platform.kind === "web" ? window.location.origin : undefined}
          pendingFileCount={files.length}
          onStartCreate={() => setCreating(true)}
          onDropFiles={(dropped) => {
            setFiles(dropped);
            setCreating(true);
          }}
          onCreateSampleProject={() =>
            create.mutate({
              name: "Sample Project",
              source: "en",
              targets: ["fr", "de", "ja"],
              sample: true,
            })
          }
          onScanVoice={contextScanAvailable ? open("/$workspace/context/scan") : undefined}
          onInviteTeam={open("/$workspace/settings/people")}
        />
        {dialog}
      </>
    );
  }

  return (
    <>
      <HomePage
        title={activeWorkspace.name}
        actions={
          // The server lets every member but a viewer create one.
          activeWorkspace.role !== "viewer" && (
            <ChangeButton size="sm" data-testid="new-project-btn" onClick={() => setCreating(true)}>
              <Plus />
              {t("New project")}
            </ChangeButton>
          )
        }
      >
        <Projects projects={projects} />
      </HomePage>
      {dialog}
    </>
  );
}

/** The projects of the workspace, the ones changed last first. */
function Projects({ projects }: { projects: ProjectInfo[] }) {
  const first = useIsMobile() ? PROJECTS_ON_A_PHONE : PROJECTS;
  const [added, setAdded] = useState(0);
  const shown = first + added;
  const latest = [...projects].sort((a, b) => b.modified_at.localeCompare(a.modified_at));
  return (
    <section className="space-y-2">
      <SectionHeading>{t("Projects")}</SectionHeading>
      <ProjectStandings>
        {latest.slice(0, shown).map((p) => (
          <ProjectRow key={p.id} project={p} />
        ))}
      </ProjectStandings>
      {latest.length > shown && (
        <Button variant="ghost" size="sm" onClick={() => setAdded((n) => n + PROJECTS)}>
          {t("Show {count, number} more", { count: Math.min(PROJECTS, latest.length - shown) })}
        </Button>
      )}
    </section>
  );
}

function ProjectRow({ project }: { project: ProjectInfo }) {
  const api = useApi();
  const ws = useHomeWorkspace().activeWorkspace.slug;
  const { data: stats } = useQuery({
    ...translationDashboardQueryOptions(api, ws, project.id, project.default_stream),
    enabled: project.target_languages.length > 0,
  });
  return (
    <ProjectStanding
      name={project.name}
      languages={project.target_languages.length}
      stats={stats?.locale_stats}
      link={(props) => (
        <Link
          to="/$workspace"
          params={{ workspace: ws }}
          search={inProject(project.id, project.default_stream)}
          data-testid={`project-card-${project.id}`}
          {...props}
        />
      )}
    />
  );
}

/** Home of the picked project. */
export function ProjectHomeRoute() {
  const api = useApi();
  const { activeWorkspace } = useHomeWorkspace();
  const ws = activeWorkspace.slug;
  const { projectId = "", stream } = useProjectScope();
  const { data: project } = useSuspenseQuery(projectQueryOptions(api, ws, projectId, stream));
  const { data: stats, isLoading } = useQuery({
    ...translationDashboardQueryOptions(api, ws, projectId, stream),
    enabled: project.target_languages.length > 0,
  });
  const scope = useMemo(() => ({ ws, projectId, stream }), [ws, projectId, stream]);
  const search = inProject(projectId, stream);

  return (
    <HomePage
      title={project.name}
      picked={scope}
      languages={project.target_languages}
      empty={
        project.item_count === 0 && (
          <EmptyState
            title={t("No documents yet")}
            action={
              <ChangeButton asChild size="sm" variant="outline">
                <Link to="/$workspace/content" params={{ workspace: ws }} search={search}>
                  {t("Add documents")}
                </Link>
              </ChangeButton>
            }
          />
        )
      }
    >
      {isLoading && (
        <section className="space-y-2">
          <SectionHeading>{t("Languages")}</SectionHeading>
          <StandingShape rows={Math.min(project.target_languages.length, 5)} />
        </section>
      )}
      {stats && stats.locale_stats.length > 0 && (
        <section className="space-y-2">
          <SectionHeading>{t("Languages")}</SectionHeading>
          <LanguageStanding
            languages={stats.locale_stats}
            link={({ locale, failing }, props) => (
              <Link
                to="/$workspace/content"
                params={{ workspace: ws }}
                search={{ ...search, locale, ...(failing && { show: "failing" as const }) }}
                {...props}
              />
            )}
          >
            <DraftingLine scope={scope} languages={stats.locale_stats} />
          </LanguageStanding>
        </section>
      )}
      <Delivery {...scope} />
    </HomePage>
  );
}

/** What the connectors of a project fetched and delivered last. */
function Delivery({ ws, projectId, stream }: ScreensScope) {
  const api = useApi();
  const { data: all = [] } = useQuery({
    queryKey: ["connectors", ws],
    queryFn: () => api.listConnectors(ws),
    staleTime: 15_000,
    retry: false,
  });
  // A connector is of one project, which its settings name.
  const connectors = all.filter((c) => c.config?.project_id === projectId);
  const ids = connectors.map((c) => c.id);
  // One read for all of them, which asks the connected services nothing.
  const { data: statuses } = useQuery({
    queryKey: ["connector-status", ws, "batch", ids.join(",")],
    queryFn: () => fetchConnectorStatuses(api, ws, ids),
    enabled: ids.length > 0,
    staleTime: 30_000,
    retry: false,
  });
  // The answer to that question starts the reading of the files too.
  const asked = useFirstImportAsked({ ws, projectId, stream });
  if (connectors.length === 0) return null;
  return (
    <section className="space-y-2">
      <SectionHeading>{t("Delivery")}</SectionHeading>
      <ul className="divide-y divide-border/60 rounded-xl border bg-card">
        {connectors.map((c) => {
          const status = statuses?.[c.id];
          const errors = status?.errors ?? [];
          return (
            <li key={c.id} className="px-4 py-3">
              <ConnectorDelivery
                connector={{
                  id: c.id,
                  name: c.name || c.id,
                  lastSync: status?.lastSync,
                  // The last error is the stored failure, which the next sync
                  // that succeeds clears.
                  lastError: errors[errors.length - 1],
                  lastDelivery: status?.lastDelivery,
                }}
              >
                {!!status?.filesNotRead && !asked && (
                  <FilesNotRead
                    workspaceSlug={ws}
                    projectId={projectId}
                    connectorId={c.id}
                    files={status.filesNotRead}
                  />
                )}
              </ConnectorDelivery>
            </li>
          );
        })}
      </ul>
      <Button asChild variant="ghost" size="sm">
        <Link
          to="/$workspace/settings/connections"
          params={{ workspace: ws }}
          search={inProject(projectId, stream)}
        >
          {t("Connections")}
        </Link>
      </Button>
    </section>
  );
}
