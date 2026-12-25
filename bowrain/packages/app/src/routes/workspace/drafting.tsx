// How AI drafting goes, for Home: what stands still until somebody acts, in the
// picked project or in all of them, and the state of one project's drafting.

import { Fragment, useMemo } from "react";
import { Link, useRouteContext } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  useApi,
  useCallerPermissions,
  type LocaleTranslationStats,
  type StoppedDrafting,
} from "@neokapi/ui";
import type { PausedWork } from "@neokapi/project-screens";
import { Button, LocaleLabel } from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { convergenceStreamQueryOptions, stoppedDraftingQueryOptions } from "../../queries";
import { passagePage } from "../../passage-link";
import type { WorkspaceRouteContext } from "..";
import { inProject } from "../project-scope";
import type { ScreensScope } from "./project-screens-port";
import { useRunNow } from "./run-now";

/** The most projects a paused row names. */
const NAMED = 2;

/** Why AI drafting stands still. */
function pauseReason(reason: string | undefined): string | undefined {
  switch (reason) {
    case "needs_credits":
      return t("No AI credits left");
    case "quota_exceeded":
      return t("The monthly AI limit is reached");
    case "needs_ai_key":
      return t("The AI provider refuses the key");
    case "provider_quota":
      return t("The AI provider's quota is used up");
    case "ai_unavailable":
      return t("The AI service does not answer. Drafting goes on when it does.");
    case "drafting_off":
      return t("Drafting is off for this stream");
    case "source_not_ready":
      return t("The source text is not approved yet");
    default:
      return undefined;
  }
}

/** The projects some stopped entries are in, the first ones by name. */
function projectNames(entries: StoppedDrafting[]): string {
  const names = entries.slice(0, NAMED).map((e) => e.project.name);
  const more = entries.length - names.length;
  return names.join(", ") + (more > 0 ? ` +${more}` : "");
}

/** Sends the drafts that kept failing back to drafting. */
function TryAgain({ ws, projectId, stream }: ScreensScope) {
  const api = useApi();
  const qc = useQueryClient();
  const again = useMutation({
    mutationFn: () => api.tryNeedsPersonAgain(ws, projectId, stream),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["stopped-drafting", ws] });
      void qc.invalidateQueries({ queryKey: ["convergenceRuns", ws, projectId] });
    },
  });
  return (
    <span className="flex shrink-0 items-center gap-2">
      {again.isError && (
        <span role="alert" className="text-xs text-destructive">
          {t("That did not go through")}
        </span>
      )}
      <Button size="sm" variant="outline" disabled={again.isPending} onClick={() => again.mutate()}>
        {t("Try again")}
      </Button>
    </span>
  );
}

/** The documents AI could not draft, each a link to it in its language. */
function Undrafted({ ws, entry }: { ws: string; entry: StoppedDrafting }) {
  return (
    <>
      {(entry.documents ?? []).map((d, i) => (
        <Fragment key={`${d.name}\n${d.locale}`}>
          {i > 0 && ", "}
          <Link
            {...passagePage(
              { ws, projectId: entry.project.id, stream: entry.stream },
              { doc: d.name, edition: d.locale },
            )}
            className="rounded-sm outline-none hover:text-foreground hover:underline focus-visible:ring-2 focus-visible:ring-ring"
          >
            <span translate="no">{d.name.split("/").pop()}</span>{" "}
            <LocaleLabel locale={d.locale} compact />
          </Link>
        </Fragment>
      ))}
    </>
  );
}

/** What stands still until the reader does something. Someone who cannot act on it is not told here. */
export function usePausedWork(ws: string, picked?: ScreensScope): PausedWork[] {
  const api = useApi();
  const { activeWorkspace } = useRouteContext({ strict: false }) as WorkspaceRouteContext;
  const { role } = activeWorkspace;
  const { data: stopped } = useQuery(
    stoppedDraftingQueryOptions(api, ws, picked?.projectId, picked?.stream),
  );
  return useMemo(() => {
    if (!stopped) return [];
    const params = { workspace: ws };
    const search = inProject(picked?.projectId, picked?.stream);
    const paused: PausedWork[] = [];
    // One row for each reason that holds for the whole workspace.
    const pause = (reason: string, action: PausedWork["action"]) => {
      const held = stopped.filter((s) => s.reason === reason);
      if (held.length === 0) return;
      paused.push({
        id: reason,
        title: t("AI drafting is paused"),
        detail: [pauseReason(reason), !picked && projectNames(held)].filter(Boolean).join(" · "),
        action,
      });
    };
    if (role === "owner") {
      pause(
        "needs_credits",
        <Button asChild size="sm" variant="outline">
          <Link to="/$workspace/settings/billing" params={params} search={search}>
            {t("Buy credits")}
          </Link>
        </Button>,
      );
    }
    if (role === "owner" || role === "admin") {
      for (const reason of ["quota_exceeded", "needs_ai_key", "provider_quota"]) {
        pause(
          reason,
          <Button asChild size="sm" variant="outline">
            <Link to="/$workspace/settings/connections" params={params} search={{}}>
              {t("AI settings")}
            </Link>
          </Button>,
        );
      }
    }
    for (const entry of stopped) {
      if (entry.reason !== "needs_person" || !entry.may_try_again) continue;
      paused.push({
        id: `${entry.project.id}\n${entry.stream}`,
        title: t("AI could not draft some documents"),
        detail: (
          <>
            {!picked && (
              <>
                <span translate="no">{entry.project.name}</span>
                {" · "}
              </>
            )}
            <Undrafted ws={ws} entry={entry} />
          </>
        ),
        action: <TryAgain ws={ws} projectId={entry.project.id} stream={entry.stream} />,
      });
    }
    return paused;
  }, [stopped, ws, picked, role]);
}

/** How many texts of a project still wait for a draft, over its languages. */
function textsToDraft(languages: LocaleTranslationStats[]): number {
  return languages.reduce(
    (sum, l) =>
      sum +
      Math.max(0, l.total_blocks - l.translated_blocks) +
      (l.stale_awaiting_draft_blocks ?? 0) +
      (l.rejected_awaiting_draft_blocks ?? 0),
    0,
  );
}

/** What drafting does in a project now, and the button that starts it. */
export function DraftingLine({
  scope,
  languages,
}: {
  scope: ScreensScope;
  languages: LocaleTranslationStats[];
}) {
  const api = useApi();
  const { ws, projectId, stream } = scope;
  const { data: permissions, can } = useCallerPermissions(projectId);
  const { data: state } = useQuery(convergenceStreamQueryOptions(api, ws, projectId, stream));
  const runNow = useRunNow(scope);
  const count = textsToDraft(languages);
  const working = state?.state === "working";
  const reason = state?.state === "held" ? pauseReason(state.hold_reason) : undefined;
  const texts =
    count > 0
      ? t("{count, plural, one {# text to draft} other {# texts to draft}}", { count })
      : t("Everything is drafted");

  return (
    <>
      <span className="min-w-0 text-muted-foreground">
        <Link
          to="/$workspace/runs"
          params={{ workspace: ws }}
          search={inProject(projectId, stream)}
          className="rounded-sm outline-none hover:text-foreground hover:underline focus-visible:ring-2 focus-visible:ring-ring"
        >
          {working ? t("Drafting now") : texts}
        </Link>
        {reason && <span className="block text-xs">{reason}</span>}
      </span>
      {permissions && can("translate") && !working && count > 0 && (
        <Button
          size="sm"
          variant="outline"
          className="shrink-0"
          disabled={runNow.starting}
          onClick={runNow.ask}
        >
          {t("Run now")}
        </Button>
      )}
      {runNow.dialog}
    </>
  );
}
