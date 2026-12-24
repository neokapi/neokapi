// A document of a project, opened at a place in it. This is what the link to a
// place opens, and what a screen that shows a passage opens for the rest of the
// document. The findings of the document and the rules at it stand beside it.

import { useCallback, useEffect, useMemo } from "react";
import { useNavigate, useParams, useRouteContext } from "@tanstack/react-router";
import type { PassageAddress } from "@neokapi/contract-types";
import { t } from "@neokapi/i18n-react/runtime";
import { passageLink } from "@neokapi/kapi-format";
import { DocumentChecks } from "@neokapi/project-screens";
import { OpenInDesktop, serverOrigin, useUserDisplayNames } from "@neokapi/ui";
import { DocumentView, type DocumentPanel } from "@neokapi/ui-primitives/passage";
import { passagePage, usePassageAddress } from "../../passage-link";
import { usePlatform } from "../../platform";
import type { WorkspaceRouteContext } from "..";
import { useDocumentFixes } from "./document-fixes";
import { useStreamPassages } from "./passages";
import { useScreenNavigate } from "./project-screens-nav";
import { bowrainOpens, useProjectScreensPort } from "./project-screens-port";

/** The page of a document, at the place its address names. */
export function DocumentRoute() {
  const at = usePassageAddress();
  const { projectId = "", stream = "main" } = useParams({ strict: false });
  const { activeWorkspace } = useRouteContext({ strict: false }) as WorkspaceRouteContext;
  const platform = usePlatform();
  const ws = activeWorkspace.slug;
  const scope = useMemo(() => ({ ws, projectId, stream }), [ws, projectId, stream]);
  const read = useStreamPassages(scope);
  const port = useProjectScreensPort(scope);
  const { fixes, fixAll } = useDocumentFixes(scope);
  const { nameOf } = useUserDisplayNames();
  const navigate = useNavigate();
  const open = useScreenNavigate(scope);

  useEffect(() => {
    document.title = `${at.doc} · Bowrain`;
  }, [at.doc]);

  // The page stays where it is while the reader goes on in it, and the way back
  // leads to where the document was opened from.
  const goTo = useCallback(
    (to: PassageAddress) =>
      void navigate({ ...passagePage(scope, to), replace: true, resetScroll: false }),
    [navigate, scope],
  );
  const linkOf = useCallback(
    (to: PassageAddress) =>
      passageLink({
        ...to,
        server: serverOrigin(),
        workspace: ws,
        project: projectId,
        stream,
      }),
    [ws, projectId, stream],
  );
  const panel: DocumentPanel = {
    label: t("Findings and rules"),
    render: (close) => (
      <DocumentChecks
        port={port}
        path={at.doc}
        translated={at.edition !== undefined}
        place={at.block}
        onPlace={(block) => {
          close();
          goTo({ doc: at.doc, block, ...(at.edition && { edition: at.edition }) });
        }}
        fixAll={fixAll}
        navigate={open}
        canNavigate={bowrainOpens}
      />
    ),
  };

  return (
    <div className="mx-auto w-full max-w-6xl px-6 pb-6 max-sm:px-3">
      {platform.kind === "web" && <OpenInDesktop page={linkOf(at)} className="mt-4" />}
      <DocumentView
        at={at}
        read={read}
        onPlace={goTo}
        linkOf={linkOf}
        nameOf={nameOf}
        fixes={fixes}
        panel={panel}
      />
    </div>
  );
}
