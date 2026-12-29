// How AI drafting goes: what stands still until somebody acts, in the picked
// project or in all of them, why, and the state of one project's drafting.

import { Fragment, useMemo, type ReactNode } from "react";
import { Link, useRouteContext } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  useApi,
  useCallerPermissions,
  type LocaleTranslationStats,
  type StoppedDrafting,
} from "@neokapi/ui";
import type { PausedWork } from "@neokapi/project-screens";
import { Button, ChangeButton, LocaleLabel, uiLocaleTag } from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import {
  convergenceStreamQueryOptions,
  olderPromptQueryOptions,
  stoppedDraftingQueryOptions,
} from "../../queries";
import { passagePage } from "../../passage-link";
import type { WorkspaceRouteContext } from "..";
import { inProject, type ProjectSearch } from "../project-scope";
import { CreditsRemedyLink, useCreditsRemedy, type CreditsRemedy } from "./credits";
import { TranslateFirstImport } from "./first-import";
import type { ScreensScope } from "./project-screens-port";
import { useRunNow } from "./run-now";

/** The most projects a paused row names. */
const NAMED = 2;

const formatCount = (n: number) => new Intl.NumberFormat(uiLocaleTag()).format(n);

/** How a held source text is let through. */
export const sourceRemedy = () => t("Correct or approve it in kapi, then push.");

/** Why AI drafting stands still. */
export function pauseReason(reason: string | undefined): string | undefined {
  switch (reason) {
    case "needs_credits":
      return t("No AI credits left");
    case "quota_exceeded":
      return t("The monthly AI limit is reached");
    case "needs_ai_key":
      return t("The AI provider rejects the key");
    case "provider_quota":
      return t("The AI provider's quota is used up");
    case "read_only":
      return t("The workspace is read-only. Drafting continues when the owner subscribes.");
    case "ai_unavailable":
      return t("The AI service is not available. Drafting continues when it is back.");
    case "drafting_off":
      return t("Drafting is off for this stream");
    case "source_not_ready":
      return t("The source text is not ready yet");
    case "needs_person":
      return t("AI could not draft some documents");
    case "first_import":
      return t("First import not translated");
    default:
      return undefined;
  }
}

/** The reasons that hold for a whole workspace, and end when somebody changes its settings. */
const SETTINGS_REASONS = ["needs_credits", "quota_exceeded", "needs_ai_key", "provider_quota"];

/**
 * The page where a reader with `role` can end a pause, or undefined when that is not theirs to do.
 * `credits` is what they can do about credits that are used up (useCreditsRemedy).
 */
export function pauseRemedy(
  reason: string | undefined,
  {
    ws,
    role,
    search,
    credits,
  }: { ws: string; role?: string; search: ProjectSearch; credits?: CreditsRemedy },
): ReactNode {
  if (!reason || !SETTINGS_REASONS.includes(reason)) return undefined;
  const mine = role === "owner" || role === "admin" ? "own_key" : undefined;
  const remedy = reason === "needs_credits" ? credits : mine;
  return remedy ? (
    <Button asChild size="sm" variant="outline">
      <CreditsRemedyLink remedy={remedy} ws={ws} search={search} />
    </Button>
  ) : undefined;
}

/** The projects some stopped entries are in, the first ones by name. */
function projectNames(entries: StoppedDrafting[]): string {
  const names = entries.slice(0, NAMED).map((e) => e.project.name);
  const more = entries.length - names.length;
  return names.join(", ") + (more > 0 ? ` +${more}` : "");
}

/** Sends the drafts that kept failing back to drafting. */
export function TryAgain({ ws, projectId, stream }: ScreensScope) {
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
      <ChangeButton
        size="sm"
        variant="outline"
        disabled={again.isPending}
        onClick={() => again.mutate()}
      >
        {t("Try again")}
      </ChangeButton>
    </span>
  );
}

/** The AI translations of a project made with an older prompt: translate them again, or keep them. */
function OlderPromptChoice({ ws, projectId, stream }: ScreensScope) {
  const api = useApi();
  const qc = useQueryClient();
  const decide = useMutation({
    mutationFn: (choice: "again" | "keep") =>
      choice === "keep"
        ? api.keepOlderPrompt(ws, projectId)
        : api.retranslateOlderPrompt(ws, projectId, stream ?? "main"),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: olderPromptQueryOptions(api, ws, projectId).queryKey });
      void qc.invalidateQueries({ queryKey: ["convergenceRuns", ws, projectId] });
    },
  });
  return (
    <span className="flex shrink-0 flex-wrap items-center gap-2">
      {decide.isError && (
        <span role="alert" className="text-xs text-destructive">
          {t("That did not go through")}
        </span>
      )}
      <ChangeButton
        size="sm"
        variant="outline"
        disabled={decide.isPending}
        onClick={() => decide.mutate("again")}
      >
        {t("Translate again")}
      </ChangeButton>
      <Button
        size="sm"
        variant="ghost"
        disabled={decide.isPending}
        onClick={() => decide.mutate("keep")}
      >
        {t("Keep")}
      </Button>
    </span>
  );
}

/** The documents drafting stopped at, each a link to it, in the language it stopped in. */
function StoppedAt({ ws, entry, named }: { ws: string; entry: StoppedDrafting; named?: boolean }) {
  return (
    <>
      {named && (
        <>
          <span translate="no">{entry.project.name}</span>
          {" · "}
        </>
      )}
      {(entry.documents ?? []).map((d, i) => (
        <Fragment key={`${d.name}\n${d.locale}`}>
          {i > 0 && ", "}
          <Link
            {...passagePage(
              { ws, projectId: entry.project.id, stream: entry.stream },
              { doc: d.name, ...(d.locale && { edition: d.locale }) },
            )}
            className="rounded-sm outline-none hover:text-foreground hover:underline focus-visible:ring-2 focus-visible:ring-ring"
          >
            <span translate="no">{d.name.split("/").pop()}</span>
            {d.locale && (
              <>
                {" "}
                <LocaleLabel locale={d.locale} compact />
              </>
            )}
          </Link>
        </Fragment>
      ))}
      {!!entry.more_documents && ` +${formatCount(entry.more_documents)}`}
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
  const { data: permissions, can } = useCallerPermissions(picked?.projectId);
  const manages = !!picked && !!permissions && can("manage_project");
  const { data: older } = useQuery({
    ...olderPromptQueryOptions(api, ws, picked?.projectId ?? ""),
    enabled: manages,
  });
  const credits = useCreditsRemedy(
    ws,
    role,
    !!stopped?.some((s) => s.reason === "needs_credits" || s.reason === UNREAD),
  );
  return useMemo(() => {
    const paused: PausedWork[] = [];
    for (const entry of stopped ?? []) {
      if (!asksAboutFirstImport(entry)) continue;
      const { project, files = 0, languages = 0 } = entry;
      paused.push({
        id: `${entry.reason}\n${project.id}`,
        title: pauseReason(entry.reason)!,
        detail: (
          <>
            {!picked && (
              <>
                <span translate="no">{project.name}</span>
                {" · "}
              </>
            )}
            {t("{count, plural, one {# file} other {# files}}", { count: files })}
            {" · "}
            {t("{count, plural, one {# language} other {# languages}}", { count: languages })}
          </>
        ),
        action: <TranslateFirstImport ws={ws} projectId={project.id} role={role} files={files} />,
      });
    }
    // One row for each reason that holds for the whole workspace.
    for (const reason of SETTINGS_REASONS) {
      const held = (stopped ?? []).filter((s) => s.reason === reason);
      const action = pauseRemedy(reason, {
        ws,
        role,
        search: inProject(picked?.projectId, picked?.stream),
        credits,
      });
      if (held.length === 0 || !action) continue;
      paused.push({
        id: reason,
        title: t("AI drafting is paused"),
        detail: [pauseReason(reason), !picked && projectNames(held)].filter(Boolean).join(" · "),
        action,
      });
    }
    const unread = (stopped ?? []).filter((s) => s.reason === UNREAD);
    if (unread.length > 0 && credits) {
      paused.push({
        id: UNREAD,
        title: filesWaitForCredits(unread.reduce((sum, s) => sum + (s.files ?? 0), 0)),
        detail: [t("To be read for names and terms"), !picked && projectNames(unread)]
          .filter(Boolean)
          .join(" · "),
        action: pauseRemedy("needs_credits", {
          ws,
          role,
          search: inProject(picked?.projectId, picked?.stream),
          credits,
        }),
      });
    }
    for (const entry of stopped ?? []) {
      const id = `${entry.reason}\n${entry.project.id}\n${entry.stream}`;
      const documents = <StoppedAt ws={ws} entry={entry} named={!picked} />;
      if (entry.reason === "source_not_ready" && entry.may_approve) {
        paused.push({
          id,
          title: t("Drafting waits for the source text"),
          detail: (
            <>
              {documents}
              {" · "}
              {sourceRemedy()}
            </>
          ),
        });
      }
      if (entry.reason === "needs_person" && entry.may_try_again) {
        paused.push({
          id,
          title: pauseReason(entry.reason)!,
          detail: documents,
          action: <TryAgain ws={ws} projectId={entry.project.id} stream={entry.stream} />,
        });
      }
    }
    if (picked && older && older.count > 0 && older.policy === "ask" && !older.retranslating) {
      paused.push({
        id: "older-prompt",
        title: t(
          "{count, plural, one {# AI translation made with an older prompt} other {# AI translations made with an older prompt}}",
          { count: older.count },
        ),
        detail: t("Translating them again costs about {credits, number} credits", {
          credits: Number(older.credits.toPrecision(2)),
        }),
        action: <OlderPromptChoice {...picked} />,
      });
    }
    return paused;
  }, [stopped, older, ws, picked, role, credits]);
}

/** The reason of files that wait for AI credits before they are read for names and terms. */
const UNREAD = "reading_needs_credits";

const filesWaitForCredits = (count: number) =>
  t("{count, plural, one {# file waits for AI credits} other {# files wait for AI credits}}", {
    count,
  });

/** Whether Home asks the reader about the first import of a project. */
const asksAboutFirstImport = (s: StoppedDrafting) =>
  s.reason === "first_import" && !!s.may_translate;

/** Whether Home asks about the first import of the picked project, whose files are then started there. */
export function useFirstImportAsked({ ws, projectId, stream }: ScreensScope): boolean {
  const { data: stopped } = useQuery(stoppedDraftingQueryOptions(useApi(), ws, projectId, stream));
  return !!stopped?.some(asksAboutFirstImport);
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

/** Whether held work continues by itself, so that a run now would draft nothing. */
function waitsByItself(held: string | undefined): boolean {
  return held === "source_not_ready" || held === "read_only";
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
  const asked = useFirstImportAsked(scope);
  const { data: stopped } = useQuery(stoppedDraftingQueryOptions(api, ws, projectId, stream));
  const unread = stopped?.find((s) => s.reason === UNREAD)?.files ?? 0;
  const count = textsToDraft(languages);
  const working = state?.state === "working";
  const run = working ? state?.runs?.find((r) => r.state === "running") : undefined;
  const held = state?.state === "held" ? state.hold_reason : undefined;
  const reason = pauseReason(held);
  const texts =
    count > 0
      ? t("{count, plural, one {# block to draft} other {# blocks to draft}}", { count })
      : t("Everything is drafted");

  return (
    <>
      <span data-slot="drafting" className="min-w-0 text-muted-foreground">
        {run ? (
          <Link
            to="/$workspace/runs/$run"
            params={{ workspace: ws, run: run.id }}
            search={inProject(projectId, stream)}
            className="rounded-sm outline-none hover:text-foreground hover:underline focus-visible:ring-2 focus-visible:ring-ring"
          >
            {t("Drafting now")}
          </Link>
        ) : working ? (
          t("Drafting now")
        ) : (
          texts
        )}
        {reason && <span className="block text-xs">{reason}</span>}
        {unread > 0 && <span className="block text-xs">{filesWaitForCredits(unread)}</span>}
      </span>
      {/* A run drafts nothing before the source text is ready or while the workspace is
          read-only, and starts by itself after that. A first import has a button of its own. */}
      {permissions &&
        can("translate") &&
        !working &&
        count > 0 &&
        !waitsByItself(held) &&
        !asked && (
          <ChangeButton
            data-slot="run-now"
            size="sm"
            variant="outline"
            className="shrink-0"
            disabled={runNow.starting}
            onClick={runNow.ask}
          >
            {t("Run now")}
          </ChangeButton>
        )}
      {runNow.dialog}
    </>
  );
}
