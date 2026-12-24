// A document of a project, opened at a place in it. This is what the link to a
// place opens, and what a screen that shows a passage opens for the rest of the
// document.

import { useCallback, useEffect, useMemo } from "react";
import { useNavigate, useParams, useRouteContext } from "@tanstack/react-router";
import type { PassageAddress } from "@neokapi/contract-types";
import { t } from "@neokapi/i18n-react/runtime";
import { passageLink } from "@neokapi/kapi-format";
import { Button, useUserDisplayNames } from "@neokapi/ui";
import { DocumentView } from "@neokapi/ui-primitives/passage";
import { passagePage, usePassageAddress } from "../../passage-link";
import type { WorkspaceRouteContext } from "..";
import { useStreamPassages } from "./passages";
import { useScreenNavigate } from "./project-screens-nav";

/** The page of a document, at the place its address names. */
export function DocumentRoute() {
  const at = usePassageAddress();
  const { projectId = "", stream = "main" } = useParams({ strict: false });
  const { activeWorkspace } = useRouteContext({ strict: false }) as WorkspaceRouteContext;
  const ws = activeWorkspace.slug;
  const scope = useMemo(() => ({ ws, projectId, stream }), [ws, projectId, stream]);
  const read = useStreamPassages(scope);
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
        server: window.location.origin,
        workspace: ws,
        project: projectId,
        stream,
      }),
    [ws, projectId, stream],
  );

  return (
    <div className="mx-auto w-full max-w-4xl px-6 pb-6 max-sm:px-3">
      <DocumentView
        at={at}
        read={read}
        onPlace={goTo}
        linkOf={linkOf}
        nameOf={nameOf}
        actions={
          <Button
            variant="outline"
            size="sm"
            onClick={() =>
              open({ kind: "reader", path: at.doc, ...(at.block ? { block: at.block } : {}) })
            }
          >
            {t("Findings and rules")}
          </Button>
        }
      />
    </div>
  );
}
