import { t, useNeokapi } from "@neokapi/i18n-react/runtime";
import type { ActivityInfo } from "../types/api";
import { cn, formatWhen } from "@neokapi/ui-primitives";
import { activityActor, activityNote, activitySentence } from "../project-feed/activitySentence";
import { ActivityFeedSkeleton } from "./skeletons";

export interface ActivityFeedProps {
  activities: ActivityInfo[];
  loading?: boolean;
  hasMore?: boolean;
  onLoadMore?: () => void;
  onActivityClick?: (activity: ActivityInfo) => void;
  /**
   * Per-row navigability. Rows for which this returns false render as plain
   * (non-clickable) entries even when onActivityClick is set — so the pointer
   * cursor only appears where a click actually goes somewhere. Defaults to all
   * rows navigable when onActivityClick is provided.
   */
  canNavigate?: (activity: ActivityInfo) => boolean;
  /** The name of a project by its id, shown beside the time of its rows. */
  projectName?: (projectId: string) => string | undefined;
}

function activityColor(type: string): string {
  if (type.includes("failed") || type.includes("drift")) return "text-destructive";
  if (type.includes("completed") || type.includes("passed") || type.includes("merged"))
    return "text-success dark:text-success";
  if (type.includes("created")) return "text-info dark:text-info";
  return "text-muted-foreground";
}

export function ActivityFeed({
  activities,
  loading,
  hasMore,
  onLoadMore,
  onActivityClick,
  canNavigate,
  projectName,
}: ActivityFeedProps) {
  const { locale } = useNeokapi();
  if (loading && activities.length === 0) {
    // Skeleton rows match the rendered row layout so the list doesn't jump
    // when real data mounts.
    return <ActivityFeedSkeleton />;
  }

  if (activities.length === 0) {
    return (
      <div className="flex items-center justify-center py-8 text-sm text-muted-foreground">
        No activity in the projects you can view
      </div>
    );
  }

  return (
    <div className="space-y-1">
      {activities.map((activity) => {
        const actor = (
          <span className="font-medium text-foreground">{activityActor(activity)}</span>
        );
        const when = formatWhen(activity.created_at, { relative: true, uiLocale: locale }).text;
        const project = activity.project_id ? projectName?.(activity.project_id) : undefined;
        const navigable = !!onActivityClick && (canNavigate ? canNavigate(activity) : true);

        return (
          <button
            key={activity.id}
            type="button"
            aria-disabled={!navigable}
            className={cn(
              "w-full text-left px-3 py-2 rounded-md transition-colors",
              "hover:bg-accent/50 focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring",
              navigable ? "cursor-pointer" : "cursor-default",
            )}
            onClick={() => {
              if (navigable) onActivityClick?.(activity);
            }}
          >
            <div className="flex items-start gap-3">
              <div
                className={cn(
                  "mt-0.5 w-2 h-2 rounded-full shrink-0",
                  activityColor(activity.type).replace("text-", "bg-"),
                )}
              />
              <div className="flex-1 min-w-0">
                <p
                  data-testid="activity-sentence"
                  className="text-sm leading-snug text-muted-foreground"
                >
                  {activitySentence(activity, locale, actor)}
                </p>
                <p className="text-xs text-muted-foreground mt-0.5">
                  {[
                    project ? t("{time} in {project}", { time: when, project }) : when,
                    activityNote(activity),
                  ]
                    .filter(Boolean)
                    .join(" · ")}
                </p>
              </div>
            </div>
          </button>
        );
      })}
      {hasMore && (
        <button
          type="button"
          className="w-full text-center py-2 text-sm text-muted-foreground hover:text-foreground transition-colors"
          onClick={onLoadMore}
          disabled={loading}
        >
          {loading ? "Loading..." : "Load more"}
        </button>
      )}
    </div>
  );
}
