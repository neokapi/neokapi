import type { ReactNode } from "react";
import { t, tx, useNeokapi } from "@neokapi/i18n-react/runtime";
import type { ActivityInfo } from "../types/api";
import { cn } from "@neokapi/ui-primitives";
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
}

// ---------------------------------------------------------------------------
// Agent-specific helpers
// ---------------------------------------------------------------------------

/** Whether an activity type belongs to the @bravo agent subsystem. */
function isAgentActivity(type: string): boolean {
  return type.startsWith("agent.");
}

/**
 * The sentence for an agent event the server recorded no summary for, with the
 * actor in it as `{actor}`, so a translator puts the name where the language
 * wants it. Each variant is a message of its own.
 */
function agentSentence(activity: ActivityInfo, actor: ReactNode): ReactNode {
  const data = activity.data ?? {};
  switch (activity.type) {
    case "agent.conversation.created":
      return data.title
        ? tx('{actor} started a conversation: "{title}"', { actor, title: data.title })
        : tx("{actor} started a conversation with @bravo", { actor });
    case "agent.message.sent": {
      const count = Number(data.blocks_count);
      return data.blocks_count && Number.isFinite(count)
        ? tx(
            "{count, plural, one {{actor} asked @bravo to process # block} other {{actor} asked @bravo to process # blocks}}",
            { actor, count },
          )
        : tx("{actor} sent a message to @bravo", { actor });
    }
    case "agent.tool.executed":
      if (!data.tool) return tx("{actor} ran a tool", { actor });
      return data.duration
        ? tx("{actor} ran {tool} ({duration})", { actor, tool: data.tool, duration: data.duration })
        : tx("{actor} ran {tool}", { actor, tool: data.tool });
    case "agent.tool.approved":
      return data.tool
        ? tx("{actor} approved @bravo to run {tool}", { actor, tool: data.tool })
        : tx("{actor} approved a @bravo tool call", { actor });
    case "agent.tool.denied":
      return data.tool
        ? tx("{actor} denied @bravo from running {tool}", { actor, tool: data.tool })
        : tx("{actor} denied a @bravo tool call", { actor });
    case "agent.code.executed":
      if (!data.language) return tx("{actor} ran code in the sandbox", { actor });
      return data.exit_code === "0"
        ? tx("{actor} ran a {language} script", { actor, language: data.language })
        : tx("{actor} ran a {language} script, which failed", { actor, language: data.language });
    default:
      return tx("{actor} performed an action", { actor });
  }
}

/**
 * The sentence for a recorded activity. The server records a summary in
 * English that starts with the verb ("created a project"); the client cannot
 * word it, so the message only places the actor and the summary.
 */
function activitySentence(activity: ActivityInfo, actor: ReactNode): ReactNode {
  if (isAgentActivity(activity.type) && !activity.summary) {
    return agentSentence(activity, actor);
  }
  const summary = <span data-testid="activity-summary">{truncateSummary(activity.summary)}</span>;
  return tx("{actor} {summary}", "an activity: who acted, then what the server recorded", {
    actor,
    summary,
  });
}

/** Actor display name — use "@bravo" when the actor is the agent itself. */
function actorName(activity: ActivityInfo): string {
  if (isAgentActivity(activity.type)) {
    // For tool.executed and code.executed the actor is the agent.
    if (activity.type === "agent.tool.executed" || activity.type === "agent.code.executed") {
      return "@bravo";
    }
  }
  return activity.actor_name || t("System");
}

function activityColor(type: string): string {
  // Agent-specific colors
  if (type === "agent.tool.denied") return "text-destructive";
  if (type === "agent.tool.approved") return "text-success dark:text-success";
  if (type === "agent.conversation.created") return "text-info dark:text-info";
  if (type === "agent.tool.executed" || type === "agent.code.executed")
    return "text-purple-600 dark:text-purple-400";
  if (type === "agent.message.sent") return "text-info dark:text-info";

  // General colors
  if (type.includes("failed") || type.includes("drift")) return "text-destructive";
  if (type.includes("completed") || type.includes("passed") || type.includes("merged"))
    return "text-success dark:text-success";
  if (type.includes("created")) return "text-info dark:text-info";
  return "text-muted-foreground";
}

/**
 * Defensive truncation for activity summaries. Current push activities carry a
 * compact "pushed N files · M blocks" summary, but historical rows recorded
 * before that fix stored the full comma-joined path list — hundreds of paths in
 * one string. Cap the rendered length so no single row becomes a wall of text.
 */
const SUMMARY_MAX = 200;
function truncateSummary(summary: string): string {
  if (summary.length <= SUMMARY_MAX) return summary;
  return summary.slice(0, SUMMARY_MAX).trimEnd() + "…";
}

/** How long ago an activity happened, worded by the UI language. */
function timeAgo(dateStr: string, locale: string): string {
  const at = new Date(dateStr);
  const mins = Math.floor((Date.now() - at.getTime()) / 60000);
  if (mins < 1) return t("just now");
  let rtf: Intl.RelativeTimeFormat;
  try {
    rtf = new Intl.RelativeTimeFormat(locale || "en", { numeric: "auto", style: "narrow" });
  } catch {
    rtf = new Intl.RelativeTimeFormat("en", { numeric: "auto", style: "narrow" });
  }
  if (mins < 60) return rtf.format(-mins, "minute");
  const hours = Math.floor(mins / 60);
  if (hours < 24) return rtf.format(-hours, "hour");
  const days = Math.floor(hours / 24);
  if (days < 30) return rtf.format(-days, "day");
  return at.toLocaleDateString(locale || undefined);
}

export function ActivityFeed({
  activities,
  loading,
  hasMore,
  onLoadMore,
  onActivityClick,
  canNavigate,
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
        No activities yet
      </div>
    );
  }

  return (
    <div className="space-y-1">
      {activities.map((activity) => {
        const isAgent = isAgentActivity(activity.type);
        const actor = <span className="font-medium text-foreground">{actorName(activity)}</span>;
        const when = timeAgo(activity.created_at, locale);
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
                <p className="text-sm leading-snug text-muted-foreground">
                  {activitySentence(activity, actor)}
                </p>
                <p className="text-xs text-muted-foreground mt-0.5">
                  {activity.project_id && activity.data?.name
                    ? t("{time} in {project}", { time: when, project: activity.data.name })
                    : when}
                  {isAgent && (
                    <span className="ml-1 text-purple-600 dark:text-purple-400 font-medium">
                      @bravo
                    </span>
                  )}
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
