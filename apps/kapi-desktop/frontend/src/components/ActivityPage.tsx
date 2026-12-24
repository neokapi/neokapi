// Home → Activity: every operation recorded in the context, as a list of
// sessions beside a detail pane with the reset each session offers. With "All
// projects" picked it holds every project's; in a project it holds that
// project's own. The list and the pane scroll on their own, so the page fills
// the height it is given.

import { useEffect } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { t } from "@neokapi/i18n-react/runtime";
import { ErrorNotice, LoadingSpinner, PageHeader } from "@neokapi/ui-primitives";
import { api } from "../hooks/useApi";
import { qk } from "../lib/queryKeys";
import { ContextFeedPanel } from "./ContextFeedPanel";
import type { ContextFeed } from "../types/api";

export interface ActivityPageProps {
  /** The project's tab. Absent, the page holds every project's activity. */
  tabID?: string;
  /** The session to open on. Absent opens on the newest. */
  defaultSelected?: string;
  /** Pre-loaded feed for Storybook and tests, which reach no backend. */
  feed?: ContextFeed;
}

export function ActivityPage({ tabID, defaultSelected, feed }: ActivityPageProps) {
  return (
    <div data-slot="activity-page" className="flex h-full min-h-0 flex-col">
      <PageHeader help="activity" className="mb-0 shrink-0 px-6 pt-5 pb-3" title={t("Activity")} />
      <div className="min-h-0 flex-1 border-t border-border">
        {tabID ? (
          <ProjectActivity tabID={tabID} defaultSelected={defaultSelected} />
        ) : (
          <ContextFeedPanel feed={feed} defaultSelected={defaultSelected} />
        )}
      </div>
    </div>
  );
}

/**
 * The project's own feed. The feed is narrowed by the workspace's key for the
 * project, which the digest's first read carries; this shares that read.
 */
function ProjectActivity({ tabID, defaultSelected }: { tabID: string; defaultSelected?: string }) {
  const qc = useQueryClient();
  const digest = useQuery({
    queryKey: qk.projectContextDigest(tabID, ""),
    queryFn: () => api.projectContextDigest(tabID, ""),
  });
  const key = digest.data?.project;
  // Activity lists every operation, so opening it moves the "since you last
  // looked" marker: Home opens a project here when its news is a rule kept
  // elsewhere rather than something to decide.
  useEffect(() => {
    if (!key) return;
    void api.markProjectContextDigestSeen(tabID).then(() => {
      void qc.invalidateQueries({ queryKey: qk.workspaceProjects() });
    });
  }, [key, tabID, qc]);
  if (key) return <ContextFeedPanel projectKey={key} defaultSelected={defaultSelected} />;
  if (digest.isError) {
    return (
      <ErrorNotice
        className="px-6 py-4"
        error={digest.error}
        title="This project's activity could not be read"
        detailsLabel={t("Details")}
      />
    );
  }
  if (digest.isPending) return <LoadingSpinner />;
  return <p className="px-6 py-4 text-sm text-muted-foreground">Nothing is recorded yet.</p>;
}
