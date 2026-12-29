// The first import from a repository is not translated until a person starts it,
// because every file in every language can use many credits at once. The question
// has the same numbers wherever it is asked: on the page that connects the
// repository, on Home and under Connections.

import { useState, type ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  AnalyticsEvents,
  ErrorNotice,
  useAnalytics,
  useApi,
  useCallerPermissionsIn,
  type ConvergenceEstimate,
  type FirstImport,
} from "@neokapi/ui";
import {
  Button,
  ChangeButton,
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  LoadingSpinner,
} from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { firstImportQueryOptions } from "../../queries";
import { CreditsShort, creditsStopAll, ownAI, rounded } from "./credits";
import { sourceRemedy } from "./drafting";
import { CountedBefore, EstimateLine, useRunEstimate } from "./run-now";

export interface FirstImportScope {
  ws: string;
  projectId: string;
  /** The reader's role in the workspace. */
  role?: string;
  /** How many files wait, as the page that asks knows it. */
  files: number;
}

export const filesNotTranslated = (count: number) =>
  t("{count, plural, one {# file not translated} other {# files not translated}}", { count });

/** The state of the question: its numbers, and the request that starts the translation. */
function useFirstImportQuestion(scope: FirstImportScope, asked: boolean, onStarted: () => void) {
  const { ws, projectId } = scope;
  const api = useApi();
  const queryClient = useQueryClient();
  const { capture } = useAnalytics();
  const waits = useQuery({ ...firstImportQueryOptions(api, ws, projectId), enabled: asked });
  const { estimate: counted, error, retry } = useRunEstimate({ ws, projectId }, asked);
  // Numbers that need another count can be from before the import.
  const data = counted?.counted_at && !counted.counting && !error ? counted : undefined;
  const estimate = { data, error, retry };
  const start = useMutation({
    mutationFn: () => api.translateFirstImport(ws, projectId),
    onSuccess: () => {
      capture(AnalyticsEvents.convergenceRunStarted, {
        source_held: (estimate.data?.source.held ?? 0) > 0,
      });
      onStarted();
    },
    // Somebody else may have started it, so a failure changes the numbers too.
    onSettled: () => {
      for (const queryKey of [
        ["stopped-drafting", ws],
        ["connector-status", ws],
        ["convergenceRuns", ws, projectId],
        firstImportQueryOptions(api, ws, projectId).queryKey,
      ]) {
        void queryClient.invalidateQueries({ queryKey });
      }
    },
  });
  return { waits: waits.data, estimate, start };
}

type Question = ReturnType<typeof useFirstImportQuestion>;

function languagesLine({ locales, totals }: ConvergenceEstimate): string {
  const languages = locales?.length ?? 0;
  if (languages === 0) return t("The project has no languages to translate into");
  return totals.via_memory > 0
    ? t(
        "{languages, plural, one {In # language} other {In # languages}}, {memory, number} from content memory",
        { languages, memory: totals.via_memory },
      )
    : t("{languages, plural, one {In # language} other {In # languages}}", { languages });
}

/** What the translation of the first import takes. */
function Numbers({ scope, question }: { scope: FirstImportScope; question: Question }) {
  const waits: FirstImport = question.waits ?? { files: scope.files, files_to_read: 0 };
  const { data: estimate, error, retry } = question.estimate;
  const credits = estimate && estimate.totals.via_ai > 0 ? estimate.credits : undefined;
  return (
    <dl className="divide-y divide-border/60 text-sm" data-slot="first-import-numbers">
      <EstimateLine label={t("Files")} value={waits.files}>
        {waits.files_to_read > 0 && t("Also read for names and terms")}
      </EstimateLine>
      {estimate && (
        <EstimateLine label={t("Blocks to translate")} value={estimate.totals.pending}>
          {languagesLine(estimate)}
          <CountedBefore estimate={estimate} />
        </EstimateLine>
      )}
      {credits && (
        <EstimateLine
          label={t("Credits")}
          value={t("About {credits, number}", { credits: rounded(credits.estimated_credits) })}
        >
          {!credits.unlimited && (
            <>
              {credits.balance > 0 && (
                <>
                  {t("You have {balance, number}", { balance: credits.balance })}
                  {!credits.covers_all_ai && " · "}
                </>
              )}
              <CreditsShort
                credits={credits}
                ws={scope.ws}
                role={scope.role}
                projectId={scope.projectId}
              />
            </>
          )}
        </EstimateLine>
      )}
      {estimate?.own_ai && estimate.totals.via_ai > 0 && (
        <EstimateLine label={t("Credits")} value={0}>
          {ownAI()}
        </EstimateLine>
      )}
      {estimate && estimate.source.held > 0 && (
        <EstimateLine label={t("Source blocks not ready yet")} value={estimate.source.held}>
          {sourceRemedy()}
        </EstimateLine>
      )}
      {!estimate && (
        <EstimateLine
          label={t("Credits")}
          value={
            <span className="flex items-center gap-2 font-normal text-muted-foreground">
              {error ? (
                <>
                  {t("Could not be calculated")}
                  <Button variant="link" size="xs" className="px-0" onClick={retry}>
                    {t("Try again")}
                  </Button>
                </>
              ) : (
                <>
                  <LoadingSpinner size="sm" />
                  {t("Being calculated")}
                </>
              )}
            </span>
          }
        />
      )}
    </dl>
  );
}

function Choices({ question, onLater }: { question: Question; onLater: () => void }) {
  const { start } = question;
  const { data: estimate, error } = question.estimate;
  // Without an estimate that can be read, the translation can still be started. So can one
  // with no text left to draft, because it also releases the waiting files.
  const ready = estimate
    ? (estimate.locales?.length ?? 0) > 0 && !creditsStopAll(estimate)
    : !!error;
  return (
    <>
      <Button variant="ghost" size="sm" onClick={onLater}>
        {t("Later")}
      </Button>
      <ChangeButton size="sm" disabled={!ready || start.isPending} onClick={() => start.mutate()}>
        {t("Translate now")}
      </ChangeButton>
    </>
  );
}

const heading = () => t("Translate the first import?");

/**
 * The question in the page, for the moment the import is complete. Keep it mounted when no
 * files wait any more: it shows that the translation started.
 */
export function FirstImportQuestion(scope: FirstImportScope) {
  const [answer, setAnswer] = useState<"later" | "started">();
  const waits = scope.files > 0;
  const permissions = useCallerPermissionsIn(scope.ws, waits ? scope.projectId : undefined);
  const mayStart = !!permissions.data && permissions.can("translate");
  const question = useFirstImportQuestion(scope, waits && mayStart && !answer, () =>
    setAnswer("started"),
  );
  if (answer === "started") {
    return (
      <p role="status" className="mt-3 border-t pt-3 text-sm" data-testid="first-import-started">
        {t("Bowrain translates the files now")}
      </p>
    );
  }
  if (!waits || permissions.isLoading) return null;
  if (answer === "later" || !mayStart) {
    return (
      <div className="mt-3 border-t pt-3">
        <FilesNotTranslated {...scope} />
      </div>
    );
  }
  return (
    <section
      aria-labelledby={`first-import-${scope.projectId}`}
      className="mt-3 space-y-2 border-t pt-3"
      data-testid="first-import-question"
    >
      <h3 id={`first-import-${scope.projectId}`} className="text-sm font-medium">
        {heading()}
      </h3>
      <Numbers scope={scope} question={question} />
      {question.start.error && <NotStarted error={question.start.error} />}
      <div className="flex justify-end gap-2">
        <Choices question={question} onLater={() => setAnswer("later")} />
      </div>
    </section>
  );
}

const NotStarted = ({ error }: { error: unknown }) => (
  <ErrorNotice error={error} title={t("The translation was not started")} />
);

/** The button that asks the question again, for whoever may start the translation. */
export function TranslateFirstImport({
  size = "sm",
  ...scope
}: FirstImportScope & { size?: "xs" | "sm" }) {
  const [open, setOpen] = useState(false);
  const question = useFirstImportQuestion(scope, open, () => setOpen(false));
  return (
    <>
      <ChangeButton
        size={size}
        variant="outline"
        data-slot="translate-first-import"
        onClick={() => {
          question.start.reset();
          setOpen(true);
        }}
      >
        {t("Translate now")}
      </ChangeButton>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="sm:max-w-[440px]" aria-describedby={undefined}>
          <DialogHeader>
            <DialogTitle>{heading()}</DialogTitle>
          </DialogHeader>
          <Numbers scope={scope} question={question} />
          {question.start.error && <NotStarted error={question.start.error} />}
          <DialogFooter>
            <Choices question={question} onLater={() => setOpen(false)} />
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}

/** How many files of a repository's first import wait, with the button for whoever may start them. */
export function FilesNotTranslated(scope: FirstImportScope): ReactNode {
  const { can } = useCallerPermissionsIn(scope.ws, scope.projectId);
  return (
    <div
      className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted-foreground"
      data-testid="files-not-translated"
    >
      <span>{filesNotTranslated(scope.files)}</span>
      {can("translate") && <TranslateFirstImport {...scope} size="xs" />}
    </div>
  );
}
