import { useCallback, useEffect } from "react";
import { useNavigate, useParams, useSearch } from "@tanstack/react-router";
import { PageContainer, PinnedSection, useWorkspace } from "@neokapi/ui";
import type { PinnedCollection, RelationSubject } from "@neokapi/context-explorer";
import { refString } from "@neokapi/context-explorer";

/**
 * A project's pinned collections, shared with its team. The collection in the
 * URL is selected, so a link to it is the way to share it. Each item opens its
 * page in the explorer.
 */
export function ProjectPinnedRoute() {
  const { projectId = "", stream = "main" } = useParams({ strict: false });
  const search = useSearch({ strict: false }) as { collection?: string };
  const { activeWorkspace } = useWorkspace();
  const navigate = useNavigate();
  const ws = activeWorkspace?.slug ?? "";

  useEffect(() => {
    if (activeWorkspace) document.title = `Pinned · ${activeWorkspace.name} · Bowrain`;
  }, [activeWorkspace]);

  const onSelect = useCallback(
    (id: string) =>
      void navigate({
        to: ".",
        search: (prev: { collection?: string }) => ({ ...prev, collection: id }),
        replace: true,
      }),
    [navigate],
  );

  const onOpen = useCallback(
    (ref: RelationSubject) =>
      void navigate({
        to: "/$workspace/context/explorer",
        params: { workspace: ws },
        search: { project: projectId, stream, view: "focus", node: refString(ref) },
      }),
    [navigate, ws, projectId, stream],
  );

  const linkOf = useCallback(
    (c: PinnedCollection) => {
      const path = `/${ws}/p/${encodeURIComponent(projectId)}/s/${encodeURIComponent(stream)}/pinned`;
      return `${window.location.origin}${path}?collection=${encodeURIComponent(c.id)}`;
    },
    [ws, projectId, stream],
  );

  const onStartReview = useCallback(
    (c: PinnedCollection) =>
      void navigate({
        to: "/$workspace/p/$projectId/s/$stream/review",
        params: { workspace: ws, projectId, stream },
        search: { pinned: c.id },
      }),
    [navigate, ws, projectId, stream],
  );

  return (
    <PageContainer width="full" className="flex h-full min-h-0 flex-col px-6 py-5">
      <PinnedSection
        projectId={projectId}
        selectedId={search.collection}
        onSelect={onSelect}
        onOpen={onOpen}
        linkOf={linkOf}
        onStartReview={onStartReview}
      />
    </PageContainer>
  );
}
