import { useEffect } from "react";
import { useNavigate, useParams, useRouteContext } from "@tanstack/react-router";
import { ActivityView, PageContainer } from "@neokapi/ui";
import type { WorkspaceRouteContext } from "..";

/**
 * ContextActivityRoute is the workspace's context activity as a list of
 * sessions beside a detail pane. An operation about a concept opens it in the
 * Terms list; one about a change opens its review.
 */
export function ContextActivityRoute() {
  const navigate = useNavigate();
  const { workspace } = useParams({ strict: false });
  const { activeWorkspace } = useRouteContext({ strict: false }) as WorkspaceRouteContext;

  useEffect(() => {
    if (activeWorkspace) {
      document.title = `Changes to the context · Activity · ${activeWorkspace.name} · Bowrain`;
    }
  }, [activeWorkspace]);

  const ws = workspace ?? "";

  return (
    <PageContainer width="full" className="px-6 py-5">
      <ActivityView
        onOpenConcept={(cid) =>
          void navigate({
            to: "/$workspace/context/terms/$cid",
            params: { workspace: ws, cid },
          })
        }
        onOpenChangeset={(id) =>
          void navigate({
            to: "/$workspace/review/changes/$id",
            params: { workspace: ws, id },
          })
        }
      />
    </PageContainer>
  );
}
