import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Badge, Button, PageContainer, PageHeader, cn } from "@neokapi/ui-primitives";
import { ContextExplorer, ExploreMap, ScopeProvider } from "@neokapi/context-explorer";
import type {
  ContextDataSource,
  Dimension,
  RelationSubject,
  SliceState,
} from "@neokapi/context-explorer";
import { t } from "@neokapi/i18n-react/runtime";
import { createLocalContextSource } from "../lib/localContextSource";
import { call } from "../hooks/useApi";
import { qk } from "../lib/queryKeys";
import type { ProjectServer } from "../types/api";
import type { PassageAddress } from "@neokapi/contract-types";

/** Workspace, project and stream are the tab's; the reader moves the rest. */
const PINNED: Dimension[] = ["workspace", "project", "stream"];

/**
 * The stream a project is on when its recipe names none.
 *
 * The framework's own default, mirrored here for the case where the venue read
 * has not answered yet or the project binds no venue at all.
 */
const DEFAULT_STREAM = "main";

/** A place to open the explorer standing at, and what sent it there. */
export interface ContextPin {
  coordinate?: string;
  collection?: string;
  path?: string;
  /** The rule that fired, when a check finding opened this. */
  rule?: string;
}

export interface ContextExplorerViewProps {
  tabID: string;
  /** The open project's name — the ladder's project rung. */
  projectName: string;
  /** Injected in tests and stories; production reads the Wails backend. */
  source?: ContextDataSource;
  /** Injected in tests and stories; production reads the project's venue. */
  stream?: string;
  /** Pin the explorer at a point, and name the rule that sent it there. */
  pin?: ContextPin;
  /** Open a text in its document. */
  onOpenText: (at: PassageAddress) => void;
  /** Open the atlas: the same context on its axes and over time. */
  onOpenAtlas?: () => void;
}

/**
 * The context explorer for the open project.
 *
 * The same component set Bowrain renders across a workspace, with the
 * dimensions pinned to this tab: a desktop project is one project on one
 * stream, so the ladder starts at its collections and the panes state the
 * project reach of what they can see. The project map sits above the panes:
 * the project's files grouped by any axis they sit on, through the host's map
 * summary. A file tapped on it moves the panes to that file.
 */
export function ContextExplorerView({
  tabID,
  projectName,
  source,
  stream,
  pin,
  onOpenText,
  onOpenAtlas,
}: ContextExplorerViewProps) {
  const client = useMemo(() => source ?? createLocalContextSource(tabID), [source, tabID]);
  // The map's slice, kept while the reader moves between files.
  const [slice, setSlice] = useState<SliceState>({ where: [] });
  // The file opened from the map, which moves the panes below it.
  const [opened, setOpened] = useState<string | undefined>();
  // The stream comes from the project's own venue binding; a project that names
  // none is on the framework's default. Pinning a literal here would make every
  // project read as `main` whether or not it is.
  const server = useQuery({
    queryKey: qk.projectServer(tabID),
    queryFn: () => call<ProjectServer>("GetProjectServer", tabID),
    enabled: stream === undefined && !!tabID,
  });
  const scope = useMemo(
    () => ({
      project: projectName || "project",
      stream: stream ?? server.data?.stream ?? DEFAULT_STREAM,
      coordinate: pin?.coordinate,
      collection: opened ? undefined : pin?.collection,
      path: opened ?? pin?.path,
    }),
    [projectName, stream, server.data?.stream, pin?.coordinate, pin?.collection, pin?.path, opened],
  );
  const openFromMap = (ref: RelationSubject) => {
    if (ref.kind === "document") setOpened(ref.id);
  };

  return (
    <PageContainer width="full">
      <PageHeader
        help="search-and-explore"
        className="mb-0 shrink-0 px-6 pt-5 pb-3"
        title={t("Explore")}
        actions={
          onOpenAtlas && (
            <Button size="sm" variant="outline" data-slot="open-atlas" onClick={onOpenAtlas}>
              Open the atlas
            </Button>
          )
        }
      />
      <div className="min-h-0 flex-1 overflow-y-auto border-t border-border px-6 pb-6">
        {pin?.rule && (
          <div
            className="mt-3 flex flex-wrap items-center gap-2 rounded-lg border border-primary/40 bg-primary/5 px-3 py-2 text-xs"
            data-testid="explorer-pin"
          >
            <span className="text-muted-foreground">{t("Pinned by a check finding")}</span>
            <Badge variant="outline" className="font-mono text-[11px] font-normal">
              {pin.rule}
            </Badge>
            {pin.coordinate && (
              <Badge variant="secondary" className="font-normal">
                {pin.coordinate}
              </Badge>
            )}
          </div>
        )}
        {client.map && (
          <ExploreMap
            key={tabID}
            className="mt-4"
            source={client}
            project={projectName || "project"}
            slice={slice}
            onSlice={setSlice}
            onOpen={openFromMap}
          />
        )}
        {/* The provider takes its tuple once, so a file opened from the map starts it again. */}
        <ScopeProvider key={opened ?? ""} source={client} pinned={PINNED} scope={scope}>
          <ContextExplorer
            className="mt-6"
            link={({ doc, block, edition }, { className, ...props }) => (
              <button
                type="button"
                className={cn("text-left", className)}
                onClick={() => onOpenText({ doc, block, edition })}
                {...props}
              />
            )}
          />
        </ScopeProvider>
      </div>
    </PageContainer>
  );
}
