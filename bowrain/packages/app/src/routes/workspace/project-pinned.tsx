import { useCallback, useEffect } from "react";
import { useNavigate, useRouter, useSearch } from "@tanstack/react-router";
import { PageContainer, PinnedSection, serverOrigin, useWorkspace } from "@neokapi/ui";
import type { PinnedCollection, RelationSubject } from "@neokapi/context-explorer";
import { refString } from "@neokapi/context-explorer";
import { inProject, useProjectScope } from "../project-scope";

/**
 * A project's pinned collections, shared with its team. The collection in the
 * URL is selected, so a link to it is the way to share it. Each item opens its
 * page in the explorer.
 */
export function ProjectPinnedRoute() {
  const { projectId = "", stream } = useProjectScope();
  const search = useSearch({ strict: false }) as { collection?: string };
  const { activeWorkspace } = useWorkspace();
  const navigate = useNavigate();
  const router = useRouter();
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
        search: { ...inProject(projectId, stream), view: "focus", node: refString(ref) },
      }),
    [navigate, ws, projectId, stream],
  );

  const linkOf = useCallback(
    (c: PinnedCollection) => {
      const { href } = router.buildLocation({
        to: "/$workspace/context/explorer/pinned",
        params: { workspace: ws },
        search: { ...inProject(projectId, stream), collection: c.id },
      });
      return `${serverOrigin()}${href}`;
    },
    [router, ws, projectId, stream],
  );

  const onStartReview = useCallback(
    (c: PinnedCollection) =>
      void navigate({
        to: "/$workspace/review",
        params: { workspace: ws },
        search: { ...inProject(projectId, stream), kind: "translation", pinned: c.id },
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
