import { useCallback, useEffect, useMemo } from "react";
import { Link, useNavigate, useRouteContext, useSearch } from "@tanstack/react-router";
import { ContextOnboarding, ExplorerSection } from "@neokapi/ui";
import type { ExplorerPlace } from "@neokapi/ui";
import type { NavItem, PeriodLink, ScopeTuple } from "@neokapi/context-explorer";
import { usePlatform } from "../../platform";
import type { WorkspaceRouteContext } from "..";
import { passagePage } from "../../passage-link";
import { inProject } from "../project-scope";

/**
 * The point a link carries, mirrored in the URL so a reader can share where
 * they were standing. Only the dimensions the reader moved appear — an address
 * that always spelled every axis would be noise on the common case. `view`,
 * `node` and `zoom` say which view shows and what it shows: a Focus page's
 * node, or the point the Map is zoomed into. `group` and `where` are the
 * Map's slice: the axis it groups by and its filters, each `axis=value`.
 * `lens` and `period` say which lens the Map draws through, and the time
 * lens's period.
 */
export interface ExplorerSearch {
  project?: string;
  stream?: string;
  collection?: string;
  path?: string;
  coordinate?: string;
  locale?: string;
  view?: "map" | "focus" | "impact";
  node?: string;
  zoom?: string;
  group?: string;
  where?: string[];
  lens?: string;
  period?: string;
  term?: string;
}

export function ExplorerRoute() {
  const navigate = useNavigate();
  const platform = usePlatform();
  const { activeWorkspace, contextScanAvailable } = useRouteContext({
    strict: false,
  }) as WorkspaceRouteContext;
  const search = useSearch({ strict: false }) as ExplorerSearch;

  useEffect(() => {
    if (activeWorkspace) {
      document.title = `Explore · Context · ${activeWorkspace.name} · Bowrain`;
    }
  }, [activeWorkspace]);

  const scope = useMemo<ScopeTuple>(
    () => ({
      project: search.project,
      stream: search.stream,
      collection: search.collection,
      path: search.path,
      coordinate: search.coordinate,
      locale: search.locale,
    }),
    [
      search.project,
      search.stream,
      search.collection,
      search.path,
      search.coordinate,
      search.locale,
    ],
  );

  const place = useMemo<ExplorerPlace>(
    () => ({
      view: search.view ?? "map",
      node: search.node,
      zoom: search.zoom,
      group: search.group,
      where: search.where,
      lens: search.lens,
      period: search.period,
      term: search.term,
    }),
    [
      search.view,
      search.node,
      search.zoom,
      search.group,
      search.where,
      search.lens,
      search.period,
      search.term,
    ],
  );

  const onScopeChange = useCallback(
    (next: ScopeTuple) => {
      void navigate({
        to: ".",
        search: (prev: ExplorerSearch) => ({
          ...prev,
          project: next.project,
          stream: next.stream,
          collection: next.collection,
          path: next.path,
          coordinate: next.coordinate,
          locale: next.locale,
        }),
        replace: true,
      });
    },
    [navigate],
  );

  // A move between views or nodes is a step the reader can go back from, so
  // it pushes; a scope change inside one view replaces.
  const onPlaceChange = useCallback(
    (next: ExplorerPlace, nextScope?: ScopeTuple) => {
      void navigate({
        to: ".",
        search: (prev: ExplorerSearch) => ({
          ...prev,
          ...(nextScope ? { project: nextScope.project, stream: nextScope.stream } : {}),
          view: next.view === "map" ? undefined : next.view,
          node: next.node,
          zoom: next.zoom,
          group: next.group,
          where: next.where,
          lens: next.lens,
          period: next.period,
          term: next.term,
        }),
      });
    },
    [navigate],
  );

  // An approved translation is sent back where it is edited.
  const onSendBack = useCallback(
    (decision: NavItem, projectId: string) => {
      void navigate({
        to: "/$workspace/p/$projectId/s/$stream/translate/$",
        params: {
          workspace: activeWorkspace?.slug ?? "",
          projectId,
          stream: search.stream || "main",
          _splat: decision.document ?? "",
        },
        search: { locale: decision.locale },
      });
    },
    [navigate, activeWorkspace?.slug, search.stream],
  );

  // A period of the time lens opens the project's feed for that period,
  // narrowed by the Map's category filters.
  const onOpenFeed = useCallback(
    (projectId: string, period: PeriodLink) => {
      const at = Object.entries(period.coordinates).map(([a, v]) => `${a}:${v}`);
      void navigate({
        to: "/$workspace",
        params: { workspace: activeWorkspace?.slug ?? "" },
        search: {
          ...inProject(projectId, search.stream),
          since: period.since,
          until: period.until,
          at: at.length ? at : undefined,
        },
      });
    },
    [navigate, activeWorkspace?.slug, search.stream],
  );

  return (
    <ExplorerSection
      scope={scope}
      onScopeChange={onScopeChange}
      place={place}
      onPlaceChange={onPlaceChange}
      onSendBack={onSendBack}
      onOpenFeed={onOpenFeed}
      link={({ project = "", stream, ...at }, props) => (
        <Link
          {...passagePage(
            { ws: activeWorkspace?.slug ?? "", projectId: project, stream: stream || "main" },
            at,
          )}
          {...props}
        />
      )}
      onboarding={
        <ContextOnboarding
          workspaceName={activeWorkspace?.name}
          serverUrl={platform.kind === "web" ? window.location.origin : undefined}
          onScanVoice={
            contextScanAvailable
              ? () =>
                  void navigate({
                    to: "/$workspace/context/scan",
                    params: { workspace: activeWorkspace?.slug ?? "" },
                  })
              : undefined
          }
        />
      }
      onOpenPinned={() =>
        void navigate({
          to: "/$workspace/context/explorer/pinned",
          params: { workspace: activeWorkspace?.slug ?? "" },
        })
      }
    />
  );
}
