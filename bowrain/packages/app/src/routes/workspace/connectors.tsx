import { useRouteContext } from "@tanstack/react-router";
import { Card, ConnectorsPanel, PageContainer } from "@neokapi/ui";
import type { WorkspaceRouteContext } from "..";
import { useProjectScope } from "../project-scope";

/**
 * Project-scoped connectors surface. Connectors themselves are workspace-level
 * integrations (WordPress, Figma, HubSpot); this page lists them and binds
 * fetch/publish to the current project.
 */
export function ConnectorsRoute() {
  const { projectId } = useProjectScope();
  const { activeWorkspace } = useRouteContext({ strict: false }) as WorkspaceRouteContext;

  if (!activeWorkspace || !projectId) {
    return (
      <PageContainer width="narrow">
        <Card className="mt-8 p-8 text-center text-muted-foreground text-sm">
          Select a project to manage connectors
        </Card>
      </PageContainer>
    );
  }

  return <ConnectorsPanel workspaceSlug={activeWorkspace.slug} projectId={projectId} />;
}
