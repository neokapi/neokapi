import { useEffect } from "react";
import { useNavigate, useParams, useRouteContext } from "@tanstack/react-router";
import { VoiceDashboardView } from "@neokapi/ui";
import type { WorkspaceRouteContext } from "..";
import { inProject } from "../project-scope";
import { changeAddress } from "./review-address";

export function ContextDashboardRoute() {
  const navigate = useNavigate();
  const { workspace } = useParams({ strict: false });
  const { activeWorkspace } = useRouteContext({ strict: false }) as WorkspaceRouteContext;

  useEffect(() => {
    if (activeWorkspace) {
      document.title = `Compliance · Voice · ${activeWorkspace.name} · Bowrain`;
    }
  }, [activeWorkspace]);

  const ws = workspace ?? "";

  return (
    <VoiceDashboardView
      onOpenChangeset={(id) =>
        void navigate({
          to: "/$workspace/review",
          params: { workspace: ws },
          search: { item: changeAddress(id) },
        })
      }
      onViewChanges={() =>
        void navigate({
          to: "/$workspace/review",
          params: { workspace: ws },
          search: { kind: "change" },
        })
      }
      onViewConcepts={() =>
        void navigate({ to: "/$workspace/context/terms", params: { workspace: ws } })
      }
      onViewVoice={() =>
        void navigate({ to: "/$workspace/context/voice", params: { workspace: ws } })
      }
      onOpenConcept={(cid) =>
        void navigate({ to: "/$workspace/context/terms/$cid", params: { workspace: ws, cid } })
      }
      onOpenReview={() =>
        void navigate({
          to: "/$workspace/review",
          params: { workspace: ws },
          search: { kind: "suggestion" },
        })
      }
      onViewActivity={() =>
        void navigate({ to: "/$workspace/activity/context", params: { workspace: ws } })
      }
      onOpenProject={(projectId) =>
        void navigate({
          to: "/$workspace",
          params: { workspace: ws },
          search: inProject(projectId),
        })
      }
    />
  );
}
