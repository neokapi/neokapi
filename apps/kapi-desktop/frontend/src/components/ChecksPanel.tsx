import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import {
  ArrowRight,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  CircleDashed,
  CircleX,
  Loader2,
  Play,
  Settings2,
  ShieldAlert,
  ShieldCheck,
  ShieldQuestion,
  TriangleAlert,
} from "lucide-react";
import {
  Badge,
  Button,
  cn,
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
  EmptyState,
  ListDetail,
  ListDetailEmpty,
  ListDetailGroup,
  ListDetailItem,
  ListDetailList,
  ListDetailPane,
  ListDetailToolbar,
  LocalePill,
  PageContainer,
  PageHeader,
  Skeleton,
  useListNavigation,
} from "@neokapi/ui-primitives";
import { runsText } from "@neokapi/ui-primitives/preview";
import type { PassageRead } from "@neokapi/ui-primitives/passage";
import type { ContentTree } from "@neokapi/ui-primitives/preview";
import { t } from "@neokapi/i18n-react/runtime";
import { api } from "../hooks/useApi";
import { useError } from "./ErrorBanner";
import { FilePreview } from "./FilePreview";
import { FindingDetail, outcomeWord } from "./FindingDetail";
import { useActiveFilter } from "../context/ActiveFilterContext";
import { findingHighlights, findingSide } from "../lib/findingHighlights";
import { type ChangePort, wordsInPlainText, StalePrompt, useChangeSender } from "@neokapi/editor";
import { tabChanges } from "../lib/changes";
import { filterLanguages } from "../lib/filter";
import { resolvedTargetLanguages } from "../lib/languages";
import { useTabPassages } from "../lib/passages";
import { qk } from "../lib/queryKeys";
import type { ChangeOp, CurrentEdition } from "@neokapi/contract-types";
import type {
  CheckFileResult,
  CheckNoContentFile,
  CheckNotRunCause,
  CheckRunResult,
  CheckWarning,
  DesktopFinding,
} from "../types/api";

/**
 * The sentence for why a run did not run. A broken checker, an empty scope and
 * a file whose text kapi does not read share the verdict, so the sentence is
 * what keeps a reader from taking one for the other.
 */
function notRunSentence(
  cause: CheckNotRunCause | undefined,
  noContent: readonly CheckNoContentFile[],
): string {
  switch (cause) {
    case "checker_invalid":
      return t("A checker failed its canary, so this run's result cannot be trusted.");
    case "nothing_to_check":
      return noContent.some((f) => !f.empty)
        ? t("kapi found no text it can read.")
        : t("There was nothing in scope to check.");
    case "content_not_checked":
      return t("Content in scope was not checked.");
    default:
      return t("The checks did not run.");
  }
}

export interface ChecksPanelProps {
  /** Project tab ID — the project whose content is checked. */
  tabID: string;
  /** Pre-loaded result for Storybook/tests — skips api.runChecks(). */
  result?: CheckRunResult;
  /** Force the loading/skeleton state (for Storybook). */
  forceLoading?: boolean;
  /**
   * The change service a finding's fix is sent to, as the change set it
   * carries (Storybook/tests pass an in-memory one); defaults to the tab's.
   */
  changes?: ChangePort;
  /**
   * Open the Context explorer standing at a finding's point, with the rule that
   * fired named. Absent renders the findings without the click-through.
   */
  onOpenContext?: (pin: {
    coordinate?: string;
    collection?: string;
    path?: string;
    rule?: string;
  }) => void;
  /**
   * Pre-loaded document for Storybook/tests: handed to the preview in place of
   * inspecting the file, so a finding can be opened without a backend.
   */
  previewTree?: ContentTree;
  /**
   * Open a file in the Reader, at one block when a finding names it. Absent,
   * a file opens in the document preview.
   */
  onOpenReader?: (path: string, blockID?: string) => void;
  /** Reads passages (Storybook/tests pass their own); defaults to the tab's. */
  passages?: PassageRead;
}

function shortPath(p: string): string {
  const parts = p.split(/[\\/]/);
  return parts.slice(-2).join("/") || p;
}

/** One finding of the run, as a row of the list. */
interface FindingRow {
  id: string;
  file: CheckFileResult;
  finding: DesktopFinding;
}

/**
 * The run's findings by file, in the order it lists them. A row's id is what
 * the finding says and where, so a run after a fix keeps the reader on the one
 * they were reading. Two findings that say the same of one place are told apart
 * by a count.
 */
function rowsOf(files: readonly CheckFileResult[]): FindingRow[][] {
  const seen = new Map<string, number>();
  return files.map((file) =>
    file.findings.map((finding) => {
      const same = JSON.stringify([
        file.path,
        finding.place ?? finding.block_id ?? "",
        finding.locale ?? "",
        finding.category,
        finding.message,
      ]);
      const n = seen.get(same) ?? 0;
      seen.set(same, n + 1);
      return { id: `${same}#${n}`, file, finding };
    }),
  );
}

/** The run's verdict, how many findings it has, and its score. */
function Verdict({
  result,
  findings,
  files,
}: {
  result: CheckRunResult;
  findings: number;
  files: number;
}) {
  const verdict = verdictOf(result);
  const Icon =
    verdict === "passed" ? ShieldCheck : verdict === "failed" ? ShieldAlert : ShieldQuestion;
  const tone =
    verdict === "passed"
      ? "text-success"
      : verdict === "failed" || result.did_not_run_cause === "checker_invalid"
        ? "text-destructive"
        : "text-warning-ink";
  return (
    <span className="flex flex-wrap items-center gap-x-2 gap-y-1" data-testid="check-verdict">
      <span className="inline-flex items-center gap-1.5 font-medium text-foreground">
        <Icon aria-hidden className={cn("size-4", tone)} />
        {verdict === "passed"
          ? t("Passing")
          : verdict === "failed"
            ? t("Failing")
            : t("Did not run")}
      </span>
      {findings > 0 && (
        <>
          <span aria-hidden>·</span>
          <span className="tabular-nums">
            {t(
              "{count, plural, one {# finding} other {# findings}} in {files, plural, one {# file} other {# files}}",
              { count: findings, files },
            )}
          </span>
        </>
      )}
      {verdict !== "did_not_run" && (
        <>
          <span aria-hidden>·</span>
          <span className="tabular-nums" data-testid="check-score">
            {t("score {score}", "the result of a checks run, out of 100", { score: result.score })}
          </span>
        </>
      )}
    </span>
  );
}

/** A result from a backend that predates the verdict carries only pass. */
function verdictOf(result: CheckRunResult): NonNullable<CheckRunResult["verdict"]> {
  return result.verdict ?? (result.pass ? "passed" : "failed");
}

/** Why a run did not run: nothing here is a pass, and the reasons say why. */
function DidNotRun({ result }: { result: CheckRunResult }) {
  const reasons = result.did_not_run ?? [];
  return (
    <div
      className={cn(
        "rounded-md border p-3 text-sm",
        result.did_not_run_cause === "checker_invalid" ? "border-destructive" : "border-dashed",
      )}
      data-testid="check-did-not-run"
    >
      <p>{notRunSentence(result.did_not_run_cause, result.no_content ?? [])}</p>
      {reasons.length > 0 && (
        <ul className="mt-1.5 list-disc space-y-1 pl-5 text-xs text-muted-foreground">
          {reasons.map((reason) => (
            <li key={reason}>{reason}</li>
          ))}
        </ul>
      )}
    </div>
  );
}

/** The files the run found no text in, behind a line that counts them. */
function NoContent({ files }: { files: readonly CheckNoContentFile[] }) {
  return (
    <Collapsible className="text-xs text-muted-foreground" data-testid="check-no-content">
      <CollapsibleTrigger className="flex items-center gap-1.5 [&[data-state=open]>svg]:rotate-90">
        <ChevronRight aria-hidden className="size-3.5 shrink-0 transition-transform" />
        {t(
          "{count, plural, one {# file has no text kapi can read} other {# files have no text kapi can read}}",
          { count: files.length },
        )}
      </CollapsibleTrigger>
      <CollapsibleContent>
        <ul className="mt-1.5 max-h-40 space-y-1 overflow-auto pl-5">
          {files.map((f) => (
            <li key={f.path} className="flex flex-wrap items-baseline gap-x-2">
              <span translate="no" className="break-all font-mono text-foreground">
                {f.path}
              </span>
              {(f.empty || f.properties) && (
                <span>
                  {f.empty
                    ? t("empty file")
                    : t("only its title and other properties", "all that kapi read in a file")}
                </span>
              )}
            </li>
          ))}
        </ul>
      </CollapsibleContent>
    </Collapsible>
  );
}

const WARNING_ID = "warning:";
const MORE_ID = "more:";

/**
 * How many of a file's findings are listed before the reader asks for more, and
 * how many each request adds. A project whose translations have not been
 * written yet has thousands, and the next file has to be in reach.
 */
const LISTED = 12;
const LISTED_MORE = 50;

/**
 * Where the reader was in each tab's findings. Opening a document in the Reader
 * leaves this page, and going back returns to the same finding.
 */
const lastRead = new Map<
  string,
  { chosen: string | null; listed: Readonly<Record<string, number>> }
>();

/**
 * What a finding is about, on one line: the words and what to write instead, or
 * the text and what is wrong with it. Words that are only punctuation say
 * nothing on their own, so the whole text stands for them.
 */
function RowText({ finding }: { finding: DesktopFinding }) {
  const words = finding.original_text?.trim() ?? "";
  if (words && finding.replacement) {
    return (
      <>
        <span translate="no">{words}</span>
        <ArrowRight
          role="img"
          aria-label={t("change to", "between the words found and the ones to write")}
          className="mx-1 inline size-3 text-muted-foreground"
        />
        <span translate="no">{finding.replacement}</span>
      </>
    );
  }
  const runs = finding.target_runs?.length ? finding.target_runs : finding.source_runs;
  const text = /[\p{L}\p{N}]/u.test(words) || !runs ? words : runsText(runs).trim();
  if (!text) return finding.message;
  // Both are cut short, so two findings on one long text can be told apart.
  return (
    <span className="flex gap-2">
      <span translate="no" className="max-w-[60%] shrink-0 truncate">
        {text}
      </span>
      <span className="min-w-0 truncate text-muted-foreground">{finding.message}</span>
    </span>
  );
}

/** Whether a finding fails the check, reports, or comes from a rule nobody has kept. */
function RowOutcome({ finding }: { finding: DesktopFinding }) {
  const [Icon, tone] = finding.suggested
    ? [CircleDashed, "text-muted-foreground"]
    : finding.fails
      ? [CircleX, "text-destructive"]
      : [TriangleAlert, "text-warning-ink"];
  return <Icon role="img" aria-label={outcomeWord(finding)} className={cn("size-3.5", tone)} />;
}

/**
 * One configuration warning. It names what to fix: a profile and the key in it,
 * or a declared file no installed reader opens and the plugin to install.
 */
function WarningDetail({ warning }: { warning: CheckWarning }) {
  return (
    <ListDetailPane
      data-testid="check-warning"
      toolbar={<ListDetailToolbar title={warning.message} />}
    >
      <div className="flex flex-wrap items-center gap-2">
        <Badge variant="secondary" className="font-mono text-[10px] font-normal" translate="no">
          {warning.code}
        </Badge>
        <span className="font-mono text-xs text-muted-foreground" translate="no">
          {warning.source}
          {warning.key ? `: ${warning.key}` : ""}
        </span>
      </div>
      <p className="text-xs text-muted-foreground">
        {t("A warning is about the configuration. It changes neither the verdict nor the score.")}
      </p>
    </ListDetailPane>
  );
}

/**
 * A fix sent again over text that changed since the check read it: its words
 * are found again by the text the finding quotes, rather than by a run range
 * the change may have moved.
 */
function refindWords(op: ChangeOp, finding: DesktopFinding | null): ChangeOp {
  if (op.op !== "replace_text" || !finding?.original_text) return op;
  const find = finding.original_text;
  return {
    ...op,
    edits: op.edits.map((e) => ({ ...(e.path ? { path: e.path } : {}), find, text: e.text })),
  };
}

/**
 * Whether a fix can be sent again over the text as it now stands: the words
 * the finding quotes are still there, in plain text. Found again across an
 * inline code, the replacement would delete the code with them.
 */
function refindable(finding: DesktopFinding | null, current: CurrentEdition): boolean {
  return !!finding?.original_text && wordsInPlainText(current.text ?? "", finding.original_text);
}

export function ChecksPanel({
  tabID,
  result: propResult,
  forceLoading = false,
  changes,
  onOpenContext,
  previewTree,
  onOpenReader,
  passages,
}: ChecksPanelProps) {
  const { showError } = useError();
  const { active: activeFilter } = useActiveFilter();
  const [result, setResult] = useState<CheckRunResult | null>(propResult ?? null);
  const [loading, setLoading] = useState(forceLoading);
  const tabPassages = useTabPassages(tabID);
  const read = passages ?? tabPassages;

  // When a caller supplies a result (Storybook/tests), treat it as the source
  // of truth so an interactive parent can drive the panel (e.g. swap the result
  // after a simulated fix).
  useEffect(() => {
    if (propResult) setResult(propResult);
  }, [propResult]);

  // The panel opens on the last run over every file and target language, the
  // run the Overview's findings count is read from, so the count and the panel
  // agree. Running the checks here replaces it.
  useEffect(() => {
    if (propResult) return;
    let cancelled = false;
    api
      .lastProjectChecks(tabID)
      .then((last) => {
        if (!cancelled && last) setResult((current) => current ?? last);
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [tabID, propResult]);

  // Checks are scoped by the project's Active Filter: its files and its target
  // languages. A filter that names no language means all of them, here as on
  // every other page, so a run with no filter covers what the Overview's does.
  const qc = useQueryClient();
  const runChecks = useCallback(async () => {
    if (propResult) return; // Storybook/tests supply a fixed result.
    setLoading(true);
    try {
      const project = await qc.fetchQuery({
        queryKey: qk.project(tabID),
        queryFn: () => api.getProject(tabID),
      });
      const res = await api.runChecks(tabID, {
        ...(activeFilter ?? { id: "", name: "" }),
        languages: filterLanguages(resolvedTargetLanguages(project), activeFilter),
      });
      setResult(
        res ?? {
          pass: false,
          verdict: "did_not_run",
          did_not_run_cause: "content_not_checked",
          did_not_run: [t("The checks returned no result.")],
          score: 0,
          files: [],
        },
      );
    } catch (err) {
      showError("Failed to run checks", err);
    } finally {
      setLoading(false);
    }
  }, [qc, tabID, activeFilter, propResult, showError]);

  const files = useMemo(() => (result?.files ?? []).filter((f) => f.findings.length > 0), [result]);
  const all = useMemo(() => rowsOf(files), [files]);
  const total = useMemo(() => all.reduce((n, f) => n + f.length, 0), [all]);
  const [listed, setListed] = useState<Readonly<Record<string, number>>>(
    () => (propResult ? undefined : lastRead.get(tabID)?.listed) ?? {},
  );
  const byFile = useMemo(
    () => all.map((f, i) => f.slice(0, listed[files[i].path] ?? LISTED)),
    [all, files, listed],
  );
  const rows = useMemo(() => byFile.flat(), [byFile]);
  const warnings = result?.warnings ?? [];
  const noContent = result?.no_content ?? [];

  // The row being read. A run after a fix no longer lists the finding that was
  // fixed, and the next one has taken its place in the list.
  const [chosen, setChosen] = useState<string | null>(
    () => (propResult ? undefined : lastRead.get(tabID)?.chosen) ?? null,
  );
  useEffect(() => {
    if (!propResult) lastRead.set(tabID, { chosen, listed });
  }, [tabID, propResult, chosen, listed]);
  // A list opens at its top; coming back, the finding can be a long way down.
  const panel = useRef<HTMLDivElement>(null);
  const cameBack = useRef(chosen !== null);
  useEffect(() => {
    if (!cameBack.current || !result) return;
    cameBack.current = false;
    panel.current
      ?.querySelector('[role="option"][aria-selected="true"]')
      ?.scrollIntoView?.({ block: "center" });
  }, [result]);
  const place = useRef(0);
  const warning = chosen?.startsWith(WARNING_ID)
    ? warnings[Number(chosen.slice(WARNING_ID.length))]
    : undefined;
  const found = rows.findIndex((r) => r.id === chosen);
  const at = found >= 0 ? found : Math.min(place.current, rows.length - 1);
  const row = warning ? undefined : rows[at];
  if (row) place.current = at;
  const selectedId = warning ? chosen : (row?.id ?? null);
  const select = (id: string) => {
    // Moving on to the last row of a file lists more of its findings, and goes
    // on to the first of them.
    if (id.startsWith(MORE_ID)) {
      const i = Number(id.slice(MORE_ID.length));
      const now = byFile[i].length;
      setListed((l) => ({ ...l, [files[i].path]: now + LISTED_MORE }));
      setChosen(all[i][now].id);
    } else {
      setChosen(id);
    }
    fixer.clear();
  };

  // A finding's fix is the change operation it carries, sent as it is: it names
  // the revision the check read, so a block that changed since is refused with
  // the text it now holds, and the pane asks before applying the fix to it.
  const client = useMemo(() => changes ?? tabChanges(tabID), [changes, tabID]);
  const fixFinding = useRef<DesktopFinding | null>(null);
  const fixer = useChangeSender(client, {
    // Re-run so the resolved finding disappears and the score updates.
    onApplied: () => runChecks(),
    rebase: (op) => refindWords(op, fixFinding.current),
  });

  const applyFix = (finding: DesktopFinding) => {
    if (!finding.fix) return;
    let op: ChangeOp;
    try {
      op = JSON.parse(finding.fix) as ChangeOp;
    } catch (err) {
      showError("The fix could not be read", err);
      return;
    }
    fixFinding.current = finding;
    setChosen(selectedId);
    void fixer.send([op]);
  };

  // Where a prompt asks about text that has changed, its own button applies the fix.
  const fixable = (r: FindingRow | undefined) =>
    !!r?.finding.fix && !(fixer.stale && fixFinding.current === r.finding);

  // The document a finding is on opens in the Reader when the host gives one.
  // A finding on a comment carries the lines it sits on and opens in the sheet,
  // which shows a comment by line; the Reader draws blocks and no comment.
  const [documentAt, setDocumentAt] = useState<FindingRow | null>(null);
  const [documentOpen, setDocumentOpen] = useState(false);
  const openDocument = (r: FindingRow) => {
    if (onOpenReader && !r.finding.lines) {
      onOpenReader(r.file.path, r.finding.block_id || undefined);
      return;
    }
    setDocumentAt(r);
    setDocumentOpen(true);
  };
  const documentHighlights = useMemo(
    () =>
      documentAt ? findingHighlights(documentAt.file.findings, documentAt.finding) : undefined,
    [documentAt],
  );

  // The page's keys, read through a ref so the listener is bound once and acts
  // on the finding selected now. The list moves the selection itself when it
  // has the focus.
  const ids = [
    ...warnings.map((_, i) => `${WARNING_ID}${i}`),
    ...byFile.flatMap((f, i) => [
      ...f.map((r) => r.id),
      ...(f.length < all[i].length ? [`${MORE_ID}${i}`] : []),
    ]),
  ];
  const nav = useListNavigation({ ids, selectedId, onSelect: select });
  const onKey = useRef<(e: KeyboardEvent) => void>(() => {});
  onKey.current = (e) => {
    if (e.defaultPrevented || e.metaKey || e.ctrlKey || e.altKey || e.isComposing) return;
    const el = e.target instanceof Element ? e.target : null;
    if (el?.closest('input, textarea, select, [contenteditable="true"], [role="dialog"]')) return;
    if (e.key === "f" && row && fixable(row) && !fixer.busy && !loading) applyFix(row.finding);
    else if (e.key === "o" && row) openDocument(row);
    else if (e.key !== "j" && e.key !== "k") return;
    else if (!nav.handleKey(e)) return;
    e.preventDefault();
  };
  useEffect(() => {
    const listener = (e: KeyboardEvent) => onKey.current(e);
    window.addEventListener("keydown", listener);
    return () => window.removeEventListener("keydown", listener);
  }, []);

  const fixOutcome =
    row && fixFinding.current === row.finding ? (
      <>
        {fixer.stale && (
          <StalePrompt
            current={fixer.stale.current}
            locale={row.finding.locale}
            busy={fixer.busy}
            reapplyLabel={t("Apply the fix to this text")}
            onReapply={
              refindable(row.finding, fixer.stale.current) ? () => void fixer.reapply() : undefined
            }
            note={
              refindable(row.finding, fixer.stale.current)
                ? undefined
                : t(
                    "The fix no longer fits this block: its words are gone, or formatting now sits among them. Edit it by hand.",
                  )
            }
            onDiscard={() => {
              fixer.clear();
              void runChecks();
            }}
          />
        )}
        {fixer.error && (
          <p className="text-xs text-destructive" role="alert" data-testid="finding-fix-refused">
            {fixer.error}
          </p>
        )}
      </>
    ) : undefined;

  const runButton = (
    <Button size="sm" onClick={() => void runChecks()} disabled={loading}>
      {loading ? <Loader2 aria-hidden className="animate-spin" /> : <Play aria-hidden />}
      {loading ? "Running..." : "Run checks"}
    </Button>
  );
  const didNotRun = result !== null && verdictOf(result) === "did_not_run";

  return (
    <div ref={panel} className="flex h-full min-h-0 flex-col" aria-busy={loading || undefined}>
      <PageHeader
        help="checks"
        title="Checks"
        className="mb-0 shrink-0 px-6 pt-5 pb-3"
        subtitle={
          result ? <Verdict result={result} findings={total} files={files.length} /> : undefined
        }
        actions={runButton}
      />
      <div className="min-h-0 flex-1 border-t border-border">
        {!result && loading && (
          <div className="flex flex-col gap-2 p-4" data-testid="checks-loading">
            {[0, 1, 2, 3].map((i) => (
              <Skeleton key={i} className="h-9 w-72" />
            ))}
          </div>
        )}
        {!result && !loading && (
          <PageContainer width="narrow">
            <EmptyState
              icon={<ShieldCheck aria-hidden className="mx-auto size-6" />}
              title={t("The checks have not run yet.")}
              description={t(
                "They read your content against its terms, its voice and its placeholders.",
              )}
              action={runButton}
            />
          </PageContainer>
        )}
        {result && rows.length === 0 && warnings.length === 0 && (
          <PageContainer width="narrow">
            {didNotRun ? (
              <DidNotRun result={result} />
            ) : (
              <EmptyState
                icon={<CheckCircle2 aria-hidden className="mx-auto size-6 text-success" />}
                title={t("No findings. Your content passes all checks.")}
                action={
                  noContent.length > 0 ? (
                    <div className="mx-auto w-fit max-w-full text-left">
                      <NoContent files={noContent} />
                    </div>
                  ) : undefined
                }
              />
            )}
          </PageContainer>
        )}
        {result && (rows.length > 0 || warnings.length > 0) && (
          <div className="flex h-full min-h-0 flex-col">
            {didNotRun && (
              <div className="shrink-0 border-b border-border px-6 py-3">
                <DidNotRun result={result} />
              </div>
            )}
            {!didNotRun && noContent.length > 0 && (
              <div className="shrink-0 border-b border-border px-6 py-2">
                <NoContent files={noContent} />
              </div>
            )}
            <ListDetail
              className="min-h-0 flex-1"
              listWidth={360}
              list={
                <ListDetailList
                  selectedId={selectedId}
                  onSelect={select}
                  aria-label={t("Findings", "the list of what the checks found")}
                >
                  {warnings.length > 0 && (
                    <ListDetailGroup
                      label={t("Configuration warnings")}
                      count={warnings.length}
                      data-testid="check-warnings"
                    >
                      {warnings.map((w, i) => (
                        <ListDetailItem
                          key={`${w.source}#${w.key ?? ""}#${w.code}#${w.message}`}
                          id={`${WARNING_ID}${i}`}
                          leading={<Settings2 aria-hidden className="size-3.5" />}
                          data-testid="check-warning-row"
                        >
                          {w.message}
                        </ListDetailItem>
                      ))}
                    </ListDetailGroup>
                  )}
                  {files.map((file, i) => (
                    <ListDetailGroup
                      key={file.path}
                      label={
                        <span translate="no" title={file.path}>
                          {shortPath(file.path)}
                        </span>
                      }
                      count={file.findings.length}
                    >
                      {byFile[i].map((r) => (
                        <ListDetailItem
                          key={r.id}
                          id={r.id}
                          leading={<RowOutcome finding={r.finding} />}
                          trailing={
                            r.finding.field === "target" && r.finding.locale ? (
                              <LocalePill locale={r.finding.locale} />
                            ) : undefined
                          }
                          title={r.finding.message}
                          data-testid="finding-row"
                        >
                          <RowText finding={r.finding} />
                        </ListDetailItem>
                      ))}
                      {byFile[i].length < all[i].length && (
                        <ListDetailItem
                          id={`${MORE_ID}${i}`}
                          leading={<ChevronDown aria-hidden className="size-3.5" />}
                          trailing={
                            <span className="text-xs text-muted-foreground tabular-nums">
                              {all[i].length - byFile[i].length}
                            </span>
                          }
                          data-testid="finding-more"
                        >
                          <span className="text-muted-foreground">{t("Show more")}</span>
                        </ListDetailItem>
                      )}
                    </ListDetailGroup>
                  ))}
                </ListDetailList>
              }
              detail={
                warning ? (
                  <WarningDetail warning={warning} />
                ) : row ? (
                  <FindingDetail
                    finding={row.finding}
                    read={read}
                    onOpenDocument={() => openDocument(row)}
                    {...(onOpenContext
                      ? {
                          onOpenContext: () =>
                            onOpenContext({
                              coordinate: row.finding.point || undefined,
                              collection: row.finding.collection || undefined,
                              path: row.file.path,
                              rule: row.finding.rule,
                            }),
                        }
                      : {})}
                    {...(fixable(row) ? { onApplyFix: () => applyFix(row.finding) } : {})}
                    fixing={fixer.busy || loading}
                    outcome={fixOutcome}
                  />
                ) : (
                  <ListDetailEmpty
                    title={
                      didNotRun
                        ? t("Choose a warning to read it here")
                        : t("No findings. Your content passes all checks.")
                    }
                    {...(didNotRun
                      ? {}
                      : {
                          icon: (
                            <CheckCircle2 aria-hidden className="mx-auto size-6 text-success" />
                          ),
                          description: t("Choose a warning to read it here"),
                        })}
                  />
                )
              }
            />
          </div>
        )}
      </div>

      {/* A finding on a comment, at its lines in the file. */}
      <FilePreview
        tabID={tabID}
        filePath={documentOpen && documentAt ? documentAt.file.path : null}
        filename={documentAt ? shortPath(documentAt.file.path) : ""}
        tree={previewTree}
        focusBlockID={documentAt?.finding.block_id ?? null}
        side={documentAt ? findingSide(documentAt.finding) : "source"}
        highlights={documentHighlights}
        focusNote={
          documentAt && (
            <span
              className="min-w-0 truncate text-muted-foreground"
              title={documentAt.finding.message}
            >
              {documentAt.finding.message}
            </span>
          )
        }
        backLabel={t("Back to checks")}
        onClose={() => setDocumentOpen(false)}
      />
    </div>
  );
}
