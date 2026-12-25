import { useEffect } from "react";
import { useNavigate, useParams, useRouteContext } from "@tanstack/react-router";
import { ComplianceView } from "@neokapi/ui";
import type { WorkspaceRouteContext } from "..";
import { inProject, useProjectScope } from "../project-scope";

export function ContextComplianceRoute() {
  const navigate = useNavigate();
  const { workspace = "" } = useParams({ strict: false });
  const { projectId } = useProjectScope();
  const { activeWorkspace } = useRouteContext({ strict: false }) as WorkspaceRouteContext;

  useEffect(() => {
    if (activeWorkspace) {
      document.title = `Compliance · Voice · ${activeWorkspace.name} · Bowrain`;
    }
  }, [activeWorkspace]);

  return (
    <ComplianceView
      projectId={projectId}
      onOpenProject={(projectId) =>
        void navigate({ to: "/$workspace", params: { workspace }, search: inProject(projectId) })
      }
    />
  );
}
