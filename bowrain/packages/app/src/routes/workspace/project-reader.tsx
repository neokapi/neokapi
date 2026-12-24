// The Reader: one item of a Bowrain project with its findings and the rules
// at it. A Fix files a source proposal; the proposal's id opens the list of
// open proposals, where a person with the permission approves it.

import { useEffect, useState } from "react";
import { useParams, useRouteContext, useSearch } from "@tanstack/react-router";
import { SourceProposalsDialog } from "@neokapi/ui";
import { ReaderScreen, type ProjectScreensPort, type ScreenTarget } from "@neokapi/project-screens";
import { t } from "@neokapi/i18n-react/runtime";
import { usePassageAddress } from "../../passage-link";
import type { WorkspaceRouteContext } from "..";
import { useProjectScope } from "../project-scope";
import { bowrainOpens, useProjectScreensPort } from "./project-screens-port";
import { useScreenNavigate } from "./project-screens-nav";

export interface ProjectReaderPageProps {
  port: ProjectScreensPort;
  projectId: string;
  /** The item, as the route's splat names it. */
  path: string;
  block?: string;
  navigate: (target: ScreenTarget) => void;
}

/** The Reader on one item, read through the port it is given. */
export function ProjectReaderPage({
  port,
  projectId,
  path,
  block,
  navigate,
}: ProjectReaderPageProps) {
  const [proposals, setProposals] = useState(false);
  return (
    <>
      <ReaderScreen
        port={port}
        path={path}
        focusBlockID={block}
        navigate={navigate}
        canNavigate={bowrainOpens}
        onBack={() => navigate({ kind: "blocks" })}
        backLabel={t("Documents")}
        onOpenProposal={() => setProposals(true)}
      />
      {proposals && (
        <SourceProposalsDialog open onOpenChange={setProposals} projectId={projectId} />
      )}
    </>
  );
}

/** The Reader in the app: one document of the project and stream the address names. */
function ReaderPage({ doc, block }: { doc: string; block?: string }) {
  const { projectId = "", stream } = useProjectScope();
  const { activeWorkspace } = useRouteContext({ strict: false }) as WorkspaceRouteContext;
  const scope = { ws: activeWorkspace.slug, projectId, stream };
  const port = useProjectScreensPort(scope);
  const navigate = useScreenNavigate(scope);

  useEffect(() => {
    document.title = `${doc} · Bowrain`;
  }, [doc]);

  return (
    <ProjectReaderPage
      port={port}
      projectId={projectId}
      path={doc}
      block={block}
      navigate={navigate}
    />
  );
}

export function ProjectReaderRoute() {
  const { _splat = "" } = useParams({ strict: false });
  const { block } = useSearch({ strict: false }) as { block?: string };
  return <ReaderPage doc={_splat} block={block} />;
}

/** What a link to a place in a document opens: the document, at the block. */
export function PassageRoute() {
  const { doc, block } = usePassageAddress();
  return <ReaderPage doc={doc} block={block} />;
}
