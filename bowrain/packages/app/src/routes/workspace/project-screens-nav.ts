// Where the project screens lead in the web app: each ScreenTarget the app
// opens, as an address on the project.

import { useCallback } from "react";
import { useNavigate } from "@tanstack/react-router";
import type { ScreenTarget } from "@neokapi/project-screens";
import { passagePage } from "../../passage-link";
import { inProject } from "../project-scope";
import type { ScreensScope } from "./project-screens-port";

/** Opens a target the web app opens (bowrainOpens), and ignores any other. */
export function useScreenNavigate(scope: ScreensScope): (target: ScreenTarget) => void {
  const navigate = useNavigate();
  const { ws, projectId, stream } = scope;
  return useCallback(
    (target: ScreenTarget) => {
      const params = { workspace: ws };
      const search = inProject(projectId, stream);
      switch (target.kind) {
        case "overview":
          void navigate({ to: "/$workspace", params, search });
          return;
        case "reader":
          if (target.at) {
            void navigate(passagePage({ ws, projectId, stream }, target.at));
            return;
          }
          void navigate({
            to: "/$workspace/p/$projectId/s/$stream/read/$",
            params: { ...params, projectId, stream, _splat: target.path },
            search: target.block ? { block: target.block } : {},
          });
          return;
        case "rules":
          void navigate({
            to: "/$workspace/review/suggestions",
            params,
            search: { ...search, row: target.row },
          });
          return;
        case "kept":
          void navigate({ to: "/$workspace/context/rules", params, search });
          return;
        case "blocks":
          void navigate({ to: "/$workspace/content", params, search });
          return;
      }
    },
    [navigate, ws, projectId, stream],
  );
}
