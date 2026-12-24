// ExplorerSection — the context explorer inside the Context hub.
//
// It frames @neokapi/context-explorer in the hub's page shell and drives it
// with a source built over the workspace's ApiAdapter. Two views share it:
//
//   • Map: the scope explorer (what governs, what lives, how it relates) at a
//     point in the workspace, with the chosen project's map of points above it.
//   • Focus: one node of a project's context graph as a page of shelves, with
//     the project map docked beside it.
//
// The same components run in Kapi Desktop against one project on disk; the
// only difference is which dimensions the mount pins. Here it pins the
// workspace and nothing else.
import { useMemo, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  ContextExplorer,
  ExploreMap,
  FocusPage,
  ImpactPreview,
  ScopeProvider,
  formatFilter,
  parseFilter,
  parseLens,
  parsePeriod,
  parseRef,
  refString,
} from "@neokapi/context-explorer";
import type {
  ContextDataSource,
  Dimension,
  DocumentPlace,
  NavItem,
  PeriodLink,
  RelationSubject,
  ScopeTuple,
  SliceState,
} from "@neokapi/context-explorer";
import { Button, EmptyState, ToggleGroup, ToggleGroupItem } from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { Activity, Focus, Map as MapIcon, Pin } from "lucide-react";
import { useApi } from "../context/ApiContext";
import { useWorkspace } from "../context/WorkspaceContext";
import { ContextHub } from "../context-hub/shell/ContextHub";
import { FilePreview } from "../components/FilePreview";
import { PinButton } from "./PinButton";
import { ShareButton } from "./ShareButton";
import { createRestContextSource, withProjectNavigation } from "./restContextSource";

/** The workspace is where the reader already is; everything below it moves. */
const PINNED: Dimension[] = ["workspace"];
/** What the picker over the page moves. */
const PICKED: Dimension[] = ["project", "stream"];

/** Which of the explorer's views is showing. */
export type ExplorerView = "map" | "focus" | "impact";

/** Where the explorer stands, beyond the scope tuple. */
export interface ExplorerPlace {
  view: ExplorerView;
  /** The node a Focus page shows, written `kind:id`. */
  node?: string;
  /** The point the Map view is zoomed into, on a source without slices. */
  zoom?: string;
  /** The axis the Map view groups the project's files by. */
  group?: string;
  /** The Map view's filters, each written `axis=value`. */
  where?: string[];
  /** The lens the Map view draws through: terms, voices, people or time; places when absent. */
  lens?: string;
  /** The time lens's period: `day` or `week`. */
  period?: string;
  /** The term an impact preview starts from. */
  term?: string;
  /** A block's Focus page opens its document at the block. */
  doc?: boolean;
}

export interface ExplorerSectionProps {
  /** The point to open at, when a link carried one. */
  scope?: ScopeTuple;
  /** Mirror the tuple into the URL, so a point can be linked to. */
  onScopeChange?: (next: ScopeTuple) => void;
  /** The view and node to show; the Map view when absent. */
  place?: ExplorerPlace;
  /** Mirror the view and node into the URL. */
  onPlaceChange?: (next: ExplorerPlace, scope?: ScopeTuple) => void;
  /** The page's actions for a Focus subject, such as Pin. */
  focusActions?: (subject: NavItem) => React.ReactNode;
  /** Hand a decision back to a person: the route opens the review for its language. */
  onSendBack?: (decision: NavItem, projectId: string) => void;
  /** Open the project's feed for a period of the time lens. */
  onOpenFeed?: (projectId: string, period: PeriodLink) => void;
  /** Open the pinned collections. */
  onOpenPinned?: () => void;
  /** What a workspace with no project shows instead: the ways to fill it. */
  onboarding?: ReactNode;
  /** Injected in tests and stories; production reads the workspace API. */
  source?: ContextDataSource;
}

export function ExplorerSection({
  scope,
  onScopeChange,
  place = { view: "map" },
  onPlaceChange,
  focusActions,
  onSendBack,
  onOpenFeed,
  onOpenPinned,
  onboarding,
  source,
}: ExplorerSectionProps) {
  const api = useApi();
  const { activeWorkspace } = useWorkspace();
  const ws = activeWorkspace?.slug ?? "";

  const projects = useQuery({
    queryKey: ["explorer", "projects", ws],
    queryFn: () => api.listProjects(ws),
    enabled: !!ws && !source,
    staleTime: 60_000,
  });
  // A link may name the project by id or by name; the navigation routes take an id.
  const project = projects.data?.find((p) => p.id === scope?.project || p.name === scope?.project);
  const stream = scope?.stream;

  const client = useMemo(
    () =>
      source ??
      withProjectNavigation(createRestContextSource(api, ws), api, ws, project?.id, stream),
    [source, api, ws, project?.id, stream],
  );
  const at = useMemo<ScopeTuple>(() => ({ workspace: ws, ...scope }), [ws, scope]);
  const node = parseRef(place.node);
  const slice = useMemo<SliceState>(
    () => ({
      groupBy: place.group,
      where: (place.where ?? []).flatMap((w) => parseFilter(w) ?? []),
      lens: parseLens(place.lens) === "places" ? undefined : parseLens(place.lens),
      period: parsePeriod(place.period),
    }),
    [place.group, place.where, place.lens, place.period],
  );
  const projectLabel = project?.name ?? scope?.project ?? "";
  // The document a block's page opened, read in the preview the review uses.
  const [docAt, setDocAt] = useState<DocumentPlace | null>(null);

  const go = (next: ExplorerPlace, nextScope?: ScopeTuple) => onPlaceChange?.(next, nextScope);
  // The slice travels with the reader between the views, so a Focus page's
  // docked map shows the slice the Map view stood at.
  const kept = { group: place.group, where: place.where, lens: place.lens, period: place.period };
  const openNode = (ref: RelationSubject | undefined) =>
    go({ view: "focus", node: ref ? refString(ref) : undefined, ...kept });
  const toSlice = (next: SliceState) =>
    go({
      view: "map",
      group: next.groupBy,
      where: next.where.length ? next.where.map(formatFilter) : undefined,
      lens: next.lens,
      period: next.period,
    });

  const headerActions = (
    <>
      {onOpenPinned && (
        <Button variant="outline" size="sm" onClick={onOpenPinned} data-testid="open-pinned">
          <Pin className="size-3.5" aria-hidden />
          {t("Pinned")}
        </Button>
      )}
      <ToggleGroup
        type="single"
        variant="outline"
        size="sm"
        value={place.view}
        onValueChange={(v: string) => v && go({ view: v as ExplorerView, ...kept })}
        aria-label={t("View")}
      >
        <ToggleGroupItem value="map" className="gap-1.5 text-xs">
          <MapIcon className="size-3.5" aria-hidden />
          {t("Map")}
        </ToggleGroupItem>
        <ToggleGroupItem value="focus" className="gap-1.5 text-xs">
          <Focus className="size-3.5" aria-hidden />
          {t("Focus")}
        </ToggleGroupItem>
        <ToggleGroupItem value="impact" className="gap-1.5 text-xs">
          <Activity className="size-3.5" aria-hidden />
          {t("Impact")}
        </ToggleGroupItem>
      </ToggleGroup>
    </>
  );

  // Every page offers its link; a term's page also offers to preview a change
  // to it.
  const actionsFor = (subject: NavItem) => (
    <>
      {focusActions?.(subject)}
      {project && !source && subject.ref.id && (
        <PinButton projectId={project.id} target={subject.ref} />
      )}
      {project && !source && (
        <ShareButton
          workspace={ws}
          projectId={project.id}
          target={subject.ref}
          title={subject.ref.label || subject.text || undefined}
        />
      )}
      {subject.ref.kind === "concept" && client.impact && (
        <Button
          variant="outline"
          size="sm"
          onClick={() => go({ view: "impact", term: subject.ref.label || subject.ref.id })}
        >
          {t("Preview a change")}
        </Button>
      )}
    </>
  );

  if (onboarding && projects.data?.length === 0) {
    return (
      <ContextHub title={t("Explore")} width="wide">
        {onboarding}
      </ContextHub>
    );
  }

  if (place.view === "impact") {
    return (
      <ContextHub title={t("Impact preview")} actions={headerActions} width="wide">
        {client.impact ? (
          <ImpactPreview
            key={place.term}
            source={client}
            initial={{ term: place.term }}
            applyNote={t(
              "Applying a change arrives when the server owns governance changes. Until then a person applies it through a change in Review.",
            )}
          />
        ) : (
          <ChooseProject
            projects={projects.data ?? []}
            loading={projects.isLoading}
            onChoose={(id) => go({ view: "impact" }, { ...scope, project: id })}
          />
        )}
      </ContextHub>
    );
  }

  if (place.view === "focus") {
    return (
      <ContextHub title={t("Explore")} actions={headerActions} width="full">
        {client.neighbours ? (
          <FocusPage
            source={client}
            node={node}
            project={projectLabel}
            scope={at}
            onOpen={openNode}
            actions={actionsFor}
            onSendBack={
              onSendBack && project ? (decision) => onSendBack(decision, project.id) : undefined
            }
            onRedraft={
              project && api.redraftBlock && !source
                ? (decision) =>
                    api.redraftBlock!(ws, project.id, { decision: decision.ref.id }, { stream })
                : undefined
            }
            slice={slice}
            onSlice={toSlice}
            onViewInDocument={project && !source ? setDocAt : undefined}
            openDocument={place.doc}
          />
        ) : (
          <ChooseProject
            projects={projects.data ?? []}
            loading={projects.isLoading}
            onChoose={(id) => go({ view: "focus" }, { ...scope, project: id })}
          />
        )}
        {project && docAt && (
          <FilePreview
            projectId={project.id}
            itemName={docAt.document}
            focusBlock={docAt.unit}
            targetLocales={project.target_languages}
            sourceLocale={project.default_source_language}
            onClose={() => {
              setDocAt(null);
              if (place.doc) go({ ...place, doc: undefined });
            }}
          />
        )}
      </ContextHub>
    );
  }

  return (
    <ContextHub title={t("Explore")} actions={headerActions} width="wide">
      <div className="flex flex-col gap-8">
        {client.map && (
          <ExploreMap
            key={project?.id}
            source={client}
            project={projectLabel}
            point={place.zoom}
            onZoom={(zoom) => go({ view: "map", zoom })}
            slice={slice}
            onSlice={toSlice}
            onOpen={openNode}
            onOpenPeriod={
              project && onOpenFeed ? (period) => onOpenFeed(project.id, period) : undefined
            }
          />
        )}
        <ScopeProvider
          source={client}
          pinned={PINNED}
          outside={PICKED}
          scope={at}
          onScopeChange={onScopeChange}
        >
          <ContextExplorer />
        </ScopeProvider>
      </div>
    </ContextHub>
  );
}

/** Focus walks one project's graph, so it starts by asking which. */
function ChooseProject({
  projects,
  loading,
  onChoose,
}: {
  projects: { id: string; name: string }[];
  loading: boolean;
  onChoose: (id: string) => void;
}) {
  if (loading) return null;
  return (
    <div className="mx-auto w-full max-w-xl">
      <EmptyState
        title={projects.length ? t("Choose a project to explore") : t("No projects yet")}
        action={
          projects.length ? (
            <div className="flex flex-wrap justify-center gap-2">
              {projects.map((p) => (
                <Button key={p.id} variant="outline" size="sm" onClick={() => onChoose(p.id)}>
                  {p.name}
                </Button>
              ))}
            </div>
          ) : undefined
        }
      />
    </div>
  );
}
