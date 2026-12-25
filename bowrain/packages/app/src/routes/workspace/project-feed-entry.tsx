import { useCallback, useEffect, useMemo } from "react";
import type { InfiniteData } from "@tanstack/react-query";
import { useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate, useParams } from "@tanstack/react-router";
import { FeedTouchedView, PageContainer, feedKey, useWorkspace } from "@neokapi/ui";
import type { FeedEntry, FeedPage } from "@neokapi/ui";
import { t } from "@neokapi/i18n-react/runtime";
import { refString } from "@neokapi/context-explorer";
import type { RelationSubject } from "@neokapi/context-explorer";
import { passagePage } from "../../passage-link";
import { inProject, useProjectScope } from "../project-scope";

/** An entry of the feed already loaded, when the reader arrived from it. */
export function useLoadedEntry(ws: string, entryId: string): FeedEntry | undefined {
  const queryClient = useQueryClient();
  return useMemo(() => {
    const cached = queryClient.getQueriesData<InfiniteData<FeedPage>>({ queryKey: feedKey(ws) });
    for (const [, data] of cached) {
      for (const page of data?.pages ?? []) {
        const hit = page.entries.find((e) => e.id === entryId);
        if (hit) return hit;
      }
    }
    return undefined;
  }, [queryClient, ws, entryId]);
}

/**
 * One feed entry's own feed: what a push wrote, a review decided on, or a
 * context change touched. The entry's card comes from the feed already
 * loaded, when the reader arrived from it; a direct link shows the list alone.
 */
export function ProjectFeedEntryRoute() {
  const { entry: entryId = "" } = useParams({ strict: false });
  const { projectId = "", stream } = useProjectScope();
  const { activeWorkspace } = useWorkspace();
  const navigate = useNavigate();
  const ws = activeWorkspace?.slug ?? "";
  const entry = useLoadedEntry(ws, entryId);

  useEffect(() => {
    if (activeWorkspace)
      document.title = `${t("What changed")} · ${activeWorkspace.name} · Bowrain`;
  }, [activeWorkspace]);

  const onOpenNode = useCallback(
    (ref: RelationSubject) =>
      void navigate({
        to: "/$workspace/context/explorer",
        params: { workspace: ws },
        search: { ...inProject(projectId, stream), view: "focus", node: refString(ref) },
      }),
    [navigate, ws, projectId, stream],
  );

  return (
    <PageContainer width="wide">
      <FeedTouchedView
        workspace={ws}
        projectId={projectId}
        stream={stream}
        entryId={entryId}
        entry={entry}
        onOpenNode={onOpenNode}
        link={(at, props) => (
          <Link {...passagePage({ ws, projectId, stream: stream || "main" }, at)} {...props} />
        )}
        onBack={() =>
          void navigate({
            to: "/$workspace",
            params: { workspace: ws },
            search: inProject(projectId, stream),
          })
        }
      />
    </PageContainer>
  );
}
