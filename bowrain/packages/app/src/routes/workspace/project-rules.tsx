// Context, Rules: the rules in force in a project, and who kept each.

import { useEffect } from "react";
import { useRouteContext } from "@tanstack/react-router";
import { KeptRulesScreen } from "@neokapi/project-screens";
import { PageContainer, PageHeader } from "@neokapi/ui";
import type { WorkspaceRouteContext } from "..";
import { useProjectScope } from "../project-scope";
import { useProjectScreensPort } from "./project-screens-port";

export function KeptRulesRoute() {
  const { projectId = "", stream } = useProjectScope();
  const { activeWorkspace } = useRouteContext({ strict: false }) as WorkspaceRouteContext;
  const port = useProjectScreensPort({ ws: activeWorkspace.slug, projectId, stream });

  useEffect(() => {
    document.title = `Rules · Bowrain`;
  }, []);

  return (
    <PageContainer width="wide" data-slot="project-rules">
      <PageHeader title="Rules" />
      <KeptRulesScreen port={port} />
    </PageContainer>
  );
}
