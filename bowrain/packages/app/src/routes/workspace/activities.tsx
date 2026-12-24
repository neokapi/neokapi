import { useEffect, useState, useCallback } from "react";
import { useQuery } from "@tanstack/react-query";
import { t } from "@neokapi/i18n-react/runtime";
import { useNavigate } from "@tanstack/react-router";
import {
  ActivityFeed,
  Button,
  ErrorNotice,
  useWorkspace,
  useApi,
  Card,
  PageHeader,
  PageContainer,
} from "@neokapi/ui";
import type { ActivityInfo } from "@neokapi/ui";
import { useProjectName } from "../../hooks/useProjectName";
import { inProject } from "../project-scope";

export function ActivitiesRoute() {
  const { activeWorkspace } = useWorkspace();
  const api = useApi();
  const navigate = useNavigate();
  const ws = activeWorkspace?.slug ?? "";
  const projectName = useProjectName(ws);

  const [allActivities, setAllActivities] = useState<ActivityInfo[]>([]);
  const [cursor, setCursor] = useState<string>("");
  const [hasMore, setHasMore] = useState(false);
  const LIMIT = 50;

  useEffect(() => {
    if (activeWorkspace) {
      document.title = `Activity · ${activeWorkspace.name} · Bowrain`;
    }
  }, [activeWorkspace]);

  const { data, isFetching, error, refetch } = useQuery({
    queryKey: ["activities", ws, cursor],
    queryFn: () => api.listActivities(ws, { limit: LIMIT, cursor: cursor || undefined }),
    enabled: !!ws,
    staleTime: 30_000,
  });

  useEffect(() => {
    if (data) {
      if (!cursor) {
        setAllActivities(data.activities);
      } else {
        // Dedupe by id: focus/staleness refetches re-deliver the same page.
        setAllActivities((prev) => {
          const seen = new Set(prev.map((a) => a.id));
          return [...prev, ...data.activities.filter((a) => !seen.has(a.id))];
        });
      }
      setHasMore(!!data.next_cursor);
    }
  }, [data, cursor]);

  const handleLoadMore = useCallback(() => {
    if (data?.next_cursor) {
      setCursor(data.next_cursor);
    }
  }, [data]);

  // Deep-link an activity to the project (and stream) it touched. Workspace-level
  // activities with no project stay non-navigable (ActivityFeed only shows a
  // pointer cursor for rows we can route).
  const handleActivityClick = useCallback(
    (activity: ActivityInfo) => {
      if (!activity.project_id) return;
      void navigate({
        to: "/$workspace/activity",
        params: { workspace: ws },
        search: inProject(activity.project_id, activity.stream),
      });
    },
    [navigate, ws],
  );

  if (!activeWorkspace) {
    return (
      <PageContainer width="narrow">
        <Card className="mt-8 p-8 text-center text-muted-foreground text-sm">
          Select a workspace
        </Card>
      </PageContainer>
    );
  }

  return (
    <PageContainer width="wide">
      <PageHeader
        title="Activity"
        actions={
          <Button
            variant="outline"
            size="sm"
            data-testid="open-context-activity"
            onClick={() =>
              void navigate({ to: "/$workspace/activity/context", params: { workspace: ws } })
            }
          >
            Changes to the context
          </Button>
        }
      />
      {error && !data ? (
        <ErrorNotice
          error={error}
          title={t("The activity could not be read")}
          onRetry={() => void refetch()}
        />
      ) : (
        <ActivityFeed
          activities={allActivities}
          loading={isFetching}
          hasMore={hasMore}
          onLoadMore={handleLoadMore}
          onActivityClick={handleActivityClick}
          canNavigate={(a) => !!a.project_id}
          projectName={projectName}
        />
      )}
    </PageContainer>
  );
}
