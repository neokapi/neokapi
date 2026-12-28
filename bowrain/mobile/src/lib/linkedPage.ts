// A page that a link opens: a document in Content, or a page of Context. The
// link has the project in it, so the page opens that project when no project
// is open yet. The tab behind the page then shows the project, not the list of
// projects to choose from.
import { useEffect, useRef } from "react";

import { useOpenParam } from "../components/Pane";
import { clearHeldLink } from "./exploreLink";
import { useProjectsOf } from "./explore";
import { useReadState } from "./readState";
import { setRecentProject, useRecentProject } from "./recentProject";

/**
 * Called by each page a link can open. It opens the project once the
 * workspace lists it, so a project the person has no access to stays closed. A
 * project that is open already stays open.
 */
export function useLinkedPage(ws: string, project: string): void {
  const none = useRecentProject() === null;
  const name = useProjectsOf(ws, none).data?.find((p) => p.id === project)?.name;
  // Once for each page: signing out closes the project, and it stays closed.
  const opens = useRef(none);
  useEffect(() => {
    if (!opens.current || name === undefined) return;
    opens.current = false;
    if (none) setRecentProject({ ws, project, name });
  }, [none, ws, project, name]);

  // A link held through sign-in has reached its page.
  useEffect(() => clearHeldLink(), []);
}

/** Whether the page beside this list is about to open its project. */
export function useProjectOpening(): boolean {
  const none = useRecentProject() === null;
  const ws = useOpenParam("ws");
  const project = useOpenParam("project");
  const opening = none && !!ws && !!project;
  const read = useReadState(useProjectsOf(ws ?? "", opening));
  return opening && read === "loading";
}
