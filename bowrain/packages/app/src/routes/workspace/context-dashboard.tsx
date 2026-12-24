import { useEffect } from "react";
import { useNavigate, useParams, useRouteContext } from "@tanstack/react-router";
import { VoiceDashboardView } from "@neokapi/ui";
import type { WorkspaceRouteContext } from "..";
import { inProject } from "../project-scope";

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
          to: "/$workspace/review/changes/$id",
          params: { workspace: ws, id },
        })
      }
      onViewChanges={() =>
        void navigate({ to: "/$workspace/review/changes", params: { workspace: ws } })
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
      onOpenReview={(profileId) =>
        void navigate({
          to: "/$workspace/review/voice-rules",
          params: { workspace: ws },
          search: { profile: profileId },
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
