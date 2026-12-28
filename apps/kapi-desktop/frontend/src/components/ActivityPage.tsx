// Activity: every operation recorded in the context, as a list of sessions
// beside a detail pane with the reset each session offers. It opens from "What
// changed" on Home, and from a session on the Assistants page. With "All
// projects" picked it holds every project's; in a project it holds that
// project's own. The list and the pane scroll on their own, so the page fills
// the height it is given.

import { useEffect } from "react";
import { ArrowLeft } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";
import { Button, ErrorNotice, ListDetailShape, PageHeader } from "@neokapi/ui-primitives";
import { api } from "../hooks/useApi";
import { useProjectKey } from "../hooks/useProjectKey";
import { pageCommand } from "../lib/places";
import { ContextFeedPanel } from "./ContextFeedPanel";
import { PageCommand } from "./PlaceFrame";
import type { ContextFeed } from "../types/api";

export interface ActivityPageProps {
  /** The project's tab. Absent, the page holds every project's activity. */
  tabID?: string;
  /** The session to open on. Absent opens on the newest. */
  defaultSelected?: string;
  /** Go back to Home. Absent where Activity is all that Home has. */
  onBack?: () => void;
  /** Pre-loaded feed for Storybook and tests, which reach no backend. */
  feed?: ContextFeed;
}

export function ActivityPage({ tabID, defaultSelected, onBack, feed }: ActivityPageProps) {
  const command = pageCommand("home", "activity", null);
  return (
    <div data-slot="activity-page" className="flex h-full min-h-0 flex-col">
      <PageHeader
        help="activity"
        className="mb-0 shrink-0 px-6 pt-5 pb-3"
        title={t("Activity")}
        backButton={
          onBack && (
            <Button size="sm" variant="ghost" data-slot="activity-back" onClick={onBack}>
              <ArrowLeft size={14} />
              {t("Home")}
            </Button>
          )
        }
        actions={command && <PageCommand command={command} />}
      />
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

/** The project's own feed, narrowed by the workspace's key for the project. */
function ProjectActivity({ tabID, defaultSelected }: { tabID: string; defaultSelected?: string }) {
  const { key, isPending, error } = useProjectKey(tabID);
  // Activity lists every operation, so opening it moves the "since you last
  // looked" marker.
  useEffect(() => {
    if (!key) return;
    void api.markProjectContextDigestSeen(tabID);
  }, [key, tabID]);
  if (key) return <ContextFeedPanel projectKey={key} defaultSelected={defaultSelected} />;
  if (error) {
    return (
      <ErrorNotice
        className="px-6 py-4"
        error={error}
        title="This project's activity could not be read"
        detailsLabel={t("Details")}
      />
    );
  }
  if (isPending) return <ListDetailShape listWidth={340} />;
  return <p className="px-6 py-4 text-sm text-muted-foreground">Nothing is recorded yet.</p>;
}
