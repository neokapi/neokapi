import { useCallback, useEffect } from "react";
import { useNavigate, useParams, useRouteContext } from "@tanstack/react-router";
import { ConceptsSection, PageContainer } from "@neokapi/ui";
import type { WorkspaceRouteContext } from "..";
import { changeAddress } from "./review-address";

/**
 * ConceptsRoute is the workspace's concepts as a list beside a detail pane. It
 * renders at /terms and at /terms/$cid, and the segment is the selected
 * concept: a link from Activity, the dashboard or a review opens the list with
 * that concept selected, and selecting another rewrites the segment in place.
 */
export function ConceptsRoute() {
  const navigate = useNavigate();
  const { workspace, cid } = useParams({ strict: false });
  const { activeWorkspace } = useRouteContext({ strict: false }) as WorkspaceRouteContext;
  const ws = workspace ?? "";

  useEffect(() => {
    if (activeWorkspace) {
      document.title = `Terms · Context · ${activeWorkspace.name} · Bowrain`;
    }
  }, [activeWorkspace]);

  const onSelect = useCallback(
    (next: string) =>
      void navigate({
        to: "/$workspace/context/terms/$cid",
        params: { workspace: ws, cid: next },
        // The selection is not a page of its own: Back leaves the list rather
        // than stepping through every concept the keyboard passed over.
        replace: true,
      }),
    [navigate, ws],
  );

  return (
    <PageContainer width="full" className="px-6 py-5">
      <ConceptsSection
        selectedId={cid ?? null}
        onSelect={onSelect}
        onOpenChangeSet={(id) =>
          void navigate({
            to: "/$workspace/review",
            params: { workspace: ws },
            search: { item: changeAddress(id) },
          })
        }
      />
    </PageContainer>
  );
}
