import { useEffect } from "react";
import { useNavigate, useParams, useRouteContext } from "@tanstack/react-router";
import { ChangesView } from "@neokapi/ui";
import type { WorkspaceRouteContext } from "..";

export function ChangesRoute() {
  const navigate = useNavigate();
  const { workspace } = useParams({ strict: false });
  const { activeWorkspace } = useRouteContext({ strict: false }) as WorkspaceRouteContext;

  useEffect(() => {
    if (activeWorkspace) {
      document.title = `Changes · Context · ${activeWorkspace.name} · Bowrain`;
    }
  }, [activeWorkspace]);

  return (
    <ChangesView
      onOpenChangeset={(id) =>
        void navigate({
          to: "/$workspace/context/changes/$id",
          params: { workspace: workspace ?? "", id },
        })
      }
    />
  );
}
