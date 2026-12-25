// Home, Activity: what changed in the picked project, narrowed to a period and
// to axis values when a period of the Explore time lens opened it.

import { useEffect, useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { FeedView, PageContainer, PageHeader, useApi, useWorkspace } from "@neokapi/ui";
import { t } from "@neokapi/i18n-react/runtime";
import { projectQueryOptions } from "../../queries";
import { inProject, useProjectScope } from "../project-scope";
import { useFeedLink } from "./feed-link";

export function ProjectFeedRoute() {
  const { projectId = "", stream } = useProjectScope();
  const search = useSearch({ strict: false }) as {
    since?: string;
    until?: string;
    at?: string[];
  };
  const coordinates = useMemo(() => {
    const out: Record<string, string> = {};
    for (const c of search.at ?? []) {
      const colon = c.indexOf(":");
      if (colon > 0) out[c.slice(0, colon)] = c.slice(colon + 1);
    }
    return out;
  }, [search.at]);
  const { activeWorkspace } = useWorkspace();
  const api = useApi();
  const navigate = useNavigate();
  const ws = activeWorkspace?.slug ?? "";
  const link = useFeedLink(ws, projectId);

  const project = useQuery({
    ...projectQueryOptions(api, ws, projectId, stream),
    enabled: !!ws && !!projectId,
  });

  useEffect(() => {
    if (activeWorkspace) {
      document.title = `${t("Activity")} · ${activeWorkspace.name} · Bowrain`;
    }
  }, [activeWorkspace]);

  return (
    <PageContainer width="standard">
      <FeedView
        workspace={ws}
        projectId={projectId}
        heading={<PageHeader className="mb-0" title={t("Activity")} />}
        languages={project.data?.target_languages ?? []}
        link={link}
        since={search.since}
        until={search.until}
        coordinates={coordinates}
        onClearNarrowing={
          search.since || search.until || search.at
            ? () =>
                void navigate({
                  to: "/$workspace/activity",
                  params: { workspace: ws },
                  search: inProject(projectId, stream),
                })
            : undefined
        }
      />
    </PageContainer>
  );
}
