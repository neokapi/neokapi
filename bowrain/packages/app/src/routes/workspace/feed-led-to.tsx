import { Link, useNavigate, useParams, useRouteContext, useSearch } from "@tanstack/react-router";
import { FeedLedToView, PageContainer, type FeedLedShow } from "@neokapi/ui";
import type { WorkspaceRouteContext } from "..";
import { passagePage } from "../../passage-link";
import { useProjectScope } from "../project-scope";
import { useLoadedEntry } from "./project-feed-entry";

/** The texts behind a number of a decision's entry, in the picked project or in all. */
export function FeedLedToRoute() {
  const { entry = "" } = useParams({ strict: false });
  const { show = "checked" } = useSearch({ strict: false }) as { show?: FeedLedShow };
  const { projectId } = useProjectScope();
  const { activeWorkspace } = useRouteContext({ strict: false }) as WorkspaceRouteContext;
  const navigate = useNavigate();
  const ws = activeWorkspace.slug;
  return (
    <PageContainer width="wide">
      <FeedLedToView
        workspace={ws}
        projectId={projectId}
        entryId={entry}
        entry={useLoadedEntry(ws, entry)}
        show={show}
        onShow={(next) =>
          void navigate({ to: ".", search: (prev) => ({ ...prev, show: next }), replace: true })
        }
        link={({ project, stream, place }, props) => (
          <Link {...passagePage({ ws, projectId: project.id, stream }, place)} {...props} />
        )}
        onBack={() => void navigate({ to: "/$workspace", params: { workspace: ws } })}
      />
    </PageContainer>
  );
}
