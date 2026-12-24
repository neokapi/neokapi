// The questions about a Bowrain project's suggestions, answered by a member, and
// the rules in force with who kept each.

import { useEffect } from "react";
import { useRouteContext, useSearch } from "@tanstack/react-router";
import {
  DecideScreen,
  KeptRulesScreen,
  type ProjectScreensPort,
  type ScreenTarget,
} from "@neokapi/project-screens";
import { PageContainer, PageHeader } from "@neokapi/ui";
import type { WorkspaceRouteContext } from "..";
import { useProjectScope } from "../project-scope";
import { bowrainOpens, useProjectScreensPort } from "./project-screens-port";
import { useScreenNavigate } from "./project-screens-nav";

export interface SuggestionsPageProps {
  port: ProjectScreensPort;
  /** The question to open on (`suggested:<id>`, `conflict:<id>`). */
  row?: string;
  /** Open on the questions assigned to the signed-in member. */
  assignedToMe?: boolean;
  navigate: (target: ScreenTarget) => void;
}

/** The questions of one project, read through the port it is given. */
export function SuggestionsPage({ port, row, assignedToMe, navigate }: SuggestionsPageProps) {
  return (
    <PageContainer width="full" data-slot="project-suggestions">
      <DecideScreen
        key={`${row}:${assignedToMe}`}
        port={port}
        defaultSelected={row}
        assignedToMe={assignedToMe}
        navigate={navigate}
        canNavigate={bowrainOpens}
      />
    </PageContainer>
  );
}

function usePort() {
  const { projectId = "", stream } = useProjectScope();
  const { activeWorkspace } = useRouteContext({ strict: false }) as WorkspaceRouteContext;
  const scope = { ws: activeWorkspace.slug, projectId, stream };
  return { scope, port: useProjectScreensPort(scope) };
}

/** Review, Suggestions: what a member decides about the project's suggestions. */
export function SuggestionsRoute() {
  const { row, assigned } = useSearch({ strict: false }) as { row?: string; assigned?: "me" };
  const { scope, port } = usePort();
  const navigate = useScreenNavigate(scope);

  useEffect(() => {
    document.title = `Suggestions · Bowrain`;
  }, []);

  return (
    <SuggestionsPage port={port} row={row} assignedToMe={assigned === "me"} navigate={navigate} />
  );
}

/** Context, Rules: the rules in force in the project, and who kept each. */
export function KeptRulesRoute() {
  const { port } = usePort();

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
