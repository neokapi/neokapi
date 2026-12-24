import { useEffect } from "react";
import { useNavigate, useParams, useRouteContext, useSearch } from "@tanstack/react-router";
import { useSuspenseQuery } from "@tanstack/react-query";
import { ReviewSession, useApi, type ReviewQueueFilter, PageContainer } from "@neokapi/ui";
import { projectQueryOptions, translationDashboardQueryOptions } from "../../queries";
import type { WorkspaceRouteContext } from "..";
import { useProjectScope } from "../project-scope";

/**
 * ReviewSessionRoute is the project-level governed review session: the
 * dedicated surface (not a mode of the translation editor) that walks every
 * pending block across the project's items and locales in one focused,
 * keyboard-first flow. Every "review" entry point (run hand-off, dashboard
 * card, per-item review) routes here.
 */
export function ReviewSessionRoute() {
  const navigate = useNavigate();
  const { workspace } = useParams({ strict: false });
  const { projectId, stream } = useProjectScope();
  const search = useSearch({ strict: false }) as {
    collection?: string;
    ungrouped?: boolean;
    proposals?: boolean;
    pinned?: string;
  };
  const adapter = useApi();
  const { activeWorkspace } = useRouteContext({ strict: false }) as WorkspaceRouteContext;
  const ws = activeWorkspace.slug;
  const wsParam = workspace ?? ws;

  const { data: project } = useSuspenseQuery(projectQueryOptions(adapter, ws, projectId!, stream));
  const { data: stats } = useSuspenseQuery(
    translationDashboardQueryOptions(adapter, ws, projectId!, stream),
  );

  useEffect(() => {
    document.title = `Review · ${project.name} · Bowrain`;
  }, [project.name]);

  const params = { workspace: wsParam };

  // The collection the reviewer arrived from, pre-applied to the queue. The
  // collection-less bucket is the empty id, so it is a distinct scope rather
  // than the absence of one.
  // A pinned collection opens the queue of its blocks, as a review batch.
  const initialFilter: ReviewQueueFilter | undefined = search.pinned
    ? { pinned: search.pinned }
    : search.ungrouped
      ? { collectionId: "" }
      : search.collection
        ? { collectionId: search.collection }
        : undefined;

  return (
    <PageContainer width="full" className="px-6 py-5">
      <ReviewSession
        project={project}
        dashboardStats={stats}
        stream={stream}
        initialFilter={initialFilter}
        initialShowProposals={search.proposals}
        onBack={() => navigate({ to: "/$workspace/content", params })}
        onOpenDelivery={() => navigate({ to: "/$workspace/content/languages", params })}
        onOpenRuns={() => navigate({ to: "/$workspace/runs", params })}
        onOpenChangeset={(id) =>
          navigate({
            to: "/$workspace/review/changes/$id",
            params: { workspace: wsParam, id },
          })
        }
      />
    </PageContainer>
  );
}
