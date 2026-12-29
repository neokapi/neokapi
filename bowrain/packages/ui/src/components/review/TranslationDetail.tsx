import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { queryOptions, useQuery, useQueryClient } from "@tanstack/react-query";
import { t } from "@neokapi/i18n-react/runtime";
import {
  Button,
  ChangeButton,
  ErrorNotice as InlineError,
  HistoryCard,
  NoteCard,
  JudgementCard,
  ListDetailPane,
  PointCard,
  ProvenanceCard,
  Skeleton,
  cn,
  directionAttrs,
} from "@neokapi/ui-primitives";
import { PassageAt } from "@neokapi/ui-primitives/passage";
import { DecisionBar, type DecisionAction, type Why } from "@neokapi/project-screens";
import {
  CollapsedTargetCell,
  FormattedSourceDisplay,
  decideTranslation,
  decisionOutcome,
  entityLabel,
  getTargetText,
  isSelfReviewed,
  revisionAfter,
  savedTranslation,
  sourceRuns,
  structuresOf,
  withSavedTranslation,
} from "@neokapi/editor";
import { translationOps } from "../../api/contentChanges";
import { useCallerPermissions } from "../../hooks/useCallerPermissions";
import { useContentChanges } from "../../hooks/useContentChanges";
import { useEditorApi } from "../../hooks/useEditorApi";
import { useLocales } from "../../hooks/useLocales";
import type { ApiAdapter } from "../../api/adapter";
import { useApi } from "../../context/ApiContext";
import { useWorkspace } from "../../context/WorkspaceContext";
import { ErrorNotice } from "../../errors";
import type { BlockInfo, PendingReviewEntry, ProjectInfo } from "../../types/api";
import { blockToContentNode } from "../../preview/toContentTree";
import { blockEdition } from "../blockAdapter";
import { AddTermDialog } from "../AddTermDialog";
import { ChangePrompts } from "../editor/ChangePrompts";
import { useWritten } from "../../hooks/useWritten";
import { AlertTriangle, CircleCheck, FileText, Info, RefreshCw, Tag, Wand2 } from "../icons";
import { TargetEditor, type TargetSaveResult } from "../TargetEditor";
import { chosenText, type ChosenText } from "./chosenText";
import { DocumentName, LanguageName, type EntryDetailProps } from "./entryDetail";
import { ProposeSourceChangeDialog } from "./ProposeSourceChangeDialog";
import {
  AnchoredTarget,
  findingViews,
  latestNote,
  matchSaveResult,
  termHitViews,
} from "./reviewContext";
import { SuggestVoiceRuleDialog } from "./SuggestVoiceRuleDialog";
import { usePlace } from "./usePlace";
import {
  uncheckedReasons,
  verdictDetail,
  verdictLabel,
  verdictOf,
  type Judged,
  type Verdict,
} from "./verdict";

export interface TranslationDetailProps extends EntryDetailProps {
  project: ProjectInfo;
  stream: string;
}

/** The voice profile of the stream, or of the project. */
function voiceProfileOf(project: ProjectInfo, stream: string): string | undefined {
  const s = project.streams?.find((x) => x.name === stream);
  return s?.properties?.voice_profile_id || project.properties?.voice_profile_id || undefined;
}

// The source and the target are read against each other, so they are the same
// cell and only the label above them differs.
const CELL = "rounded-md border border-border bg-card p-3 text-sm leading-relaxed";

const VERDICT: Record<Verdict, { icon: typeof Info; className: string }> = {
  failing: { icon: AlertTriangle, className: "text-destructive" },
  not_checked: { icon: Info, className: "text-muted-foreground" },
  passing: { icon: CircleCheck, className: "text-success" },
};

/** One waiting translation, by its block and language. Null when it no longer waits. */
export const pendingTranslationQueryOptions = (
  api: Pick<ApiAdapter, "getPendingTranslation">,
  ws: string,
  at: { projectId: string; stream: string; blockId: string; locale: string },
) =>
  queryOptions({
    queryKey: ["review-translation", ws, at.projectId, at.stream, at.blockId, at.locale],
    queryFn: () => api.getPendingTranslation(ws, at.projectId, at.blockId, at.locale, at.stream),
    enabled: !!ws && !!at.blockId && !!at.locale,
    staleTime: 30_000,
  });

/**
 * One waiting translation: the source beside the target, the target in its
 * document, what the checks found, and what applies to it. The reviewer
 * approves it, rejects it or edits it; an edit is checked again and still
 * waits.
 *
 * It reads and writes the stream of the StreamProvider around it.
 */
export function TranslationDetail(props: TranslationDetailProps) {
  const { entry, project, stream, gone } = props;
  const api = useApi();
  const { activeWorkspace } = useWorkspace();
  const query = pendingTranslationQueryOptions(api, activeWorkspace?.slug ?? "", {
    projectId: project.id,
    stream,
    blockId: entry.block_id ?? "",
    locale: entry.locale ?? "",
  });
  const { data, error, refetch } = useQuery(query);
  const now = data?.block && { ...data, block: data.block };
  // The translation as it was when the reader opened the editor. The text they
  // write is kept with it, whatever the next read answers.
  const [opened, setOpened] = useState<WaitingTranslation>();
  const shown = opened ?? now;

  if (shown) {
    return (
      <Waiting
        {...props}
        waiting={shown}
        editing={!!opened}
        onEditing={(on) => setOpened(on ? shown : undefined)}
        since={opened && changedSince(opened, data)}
        queryKey={query.queryKey}
        onReadAgain={() => void refetch()}
      />
    );
  }
  if (error) {
    return (
      <ListDetailPane>
        <ErrorNotice
          error={error}
          title={t("The translation could not be read")}
          onRetry={() => void refetch()}
        />
      </ListDetailPane>
    );
  }
  if (data === null) return <>{gone}</>;
  return (
    <ListDetailPane toolbar={<DecisionBar title={<Title entry={entry} />} />}>
      <div role="status" className="grid gap-3 @2xl:grid-cols-2">
        <span className="sr-only">Reading the translation</span>
        <Skeleton className="h-20" />
        <Skeleton className="h-20" />
      </div>
    </ListDetailPane>
  );
}

/** What happened to a translation since `opened` was read, as the last read says. */
function changedSince(
  opened: WaitingTranslation,
  data: PendingReviewEntry | null | undefined,
): "decided" | "changed" | undefined {
  if (data === null) return "decided";
  const { locale } = opened;
  const revision = data?.block?.target_revisions?.[locale];
  return revision && revision !== opened.block.target_revisions?.[locale] ? "changed" : undefined;
}

function Title({ entry }: { entry: TranslationDetailProps["entry"] }) {
  return (
    <span className="flex min-w-0 flex-wrap items-center gap-x-2">
      {entry.place && <DocumentName path={entry.place.doc} />}
      {entry.locale && (
        <span className="font-normal text-muted-foreground">
          <LanguageName locale={entry.locale} />
        </span>
      )}
    </span>
  );
}

type WaitingTranslation = PendingReviewEntry & { block: BlockInfo };

interface WaitingProps extends TranslationDetailProps {
  waiting: WaitingTranslation;
  /** The editor is open, on `waiting`. */
  editing: boolean;
  onEditing: (on: boolean) => void;
  /** What another member did to the translation since the editor opened. */
  since?: "decided" | "changed";
  queryKey: readonly unknown[];
  onReadAgain: () => void;
}

/** The dialogs the source and the target open, one at a time. */
type Open =
  | { dialog: "term"; text: string }
  | { dialog: "rule"; text: string }
  | { dialog: "source" };

function Waiting({
  entry,
  project,
  stream,
  waiting,
  editing,
  onEditing,
  since,
  queryKey,
  read,
  onOpenDocument,
  onAnswered,
  onReadAgain,
}: WaitingProps) {
  const { block, item_name: itemName, locale } = waiting;
  const api = useEditorApi();
  const qc = useQueryClient();
  const { sender } = useContentChanges(project.id);
  const { written, onWritten } = useWritten(sender, editing);
  const { can } = useCallerPermissions(project.id);
  const voiceProfileId = useMemo(() => voiceProfileOf(project, stream), [project, stream]);
  const sourceLocale = project.default_source_language;

  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const [done, setDone] = useState<string>();
  const [open, setOpen] = useState<Open>();
  // The words the reader selected at the place, which the acts under it take.
  const [chosen, setChosen] = useState<ChosenText>();
  const texts = useRef<HTMLDivElement>(null);
  const choose = () => setChosen(chosenText(texts.current));
  // The two texts open above the document, which can be scrolled past them.
  const pair = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (editing) pair.current?.scrollIntoView?.({ block: "nearest" });
  }, [editing]);
  // What the server answers, and what it asks, stand above what is read.
  const answer = useRef<HTMLDivElement>(null);
  const answers = failure != null || !!sender.stale || !!sender.gated;
  useEffect(() => {
    if (answers) answer.current?.scrollIntoView?.({ block: "nearest" });
  }, [answers]);
  const { readPlace, readPlaceAgain, placeRead, shown, onPlaceRead } = usePlace(
    read,
    block.target_revisions?.[locale] ?? "",
  );
  // The document is read apart from the translation and can be older or newer,
  // so a decision there names the texts the document shows, once it shows them.
  const inDocument = !!entry.place && placeRead !== "failed";
  const unread = inDocument && !shown;

  // What is known about a translation is known about one wording of it.
  const ref = [...queryKey.slice(1), block.target_revisions?.[locale] ?? ""];
  const checks = useQuery({
    queryKey: ["review-checks", ...ref],
    queryFn: () => api.runCheck(project.id, block.id, locale),
    staleTime: Infinity,
    retry: false,
  });
  const context = useQuery({
    queryKey: ["review-context", ...ref],
    queryFn: () => api.getReviewContext(project.id, itemName, block.id, locale),
    staleTime: 30_000,
    retry: false,
  });

  const issues = useMemo(() => checks.data ?? [], [checks.data]);
  const judged: Judged = {
    issues,
    termCompliance: waiting.term_compliance ?? "",
    voiceScore: waiting.voice_score,
    voiceBar: waiting.voice_bar,
  };
  const voiceFindings = context.data?.judgement.findings ?? [];
  const targetText = getTargetText(block, locale);
  // A proposal is one text, which cannot stand for the forms of a plural.
  const structured = structuresOf(sourceRuns(block)).length > 0;
  const node = useMemo(
    () =>
      blockToContentNode(block, {
        evidence: {
          issues,
          issueLocale: locale,
          terms: context.data?.terms,
          findings: voiceFindings.map((finding) => ({ ...finding, side: locale })),
        },
        locales: [locale],
        sourceLocale,
      }),
    [block, issues, locale, sourceLocale, context.data?.terms, voiceFindings],
  );

  const decide = useCallback(
    async (approve: boolean, why?: Why) => {
      if (unread) return;
      setBusy(true);
      setFailure(null);
      const outcome = decisionOutcome(approve, approve ? undefined : "draft");
      const refused = (error: unknown) => {
        if (isSelfReviewed(error)) {
          onAnswered({
            outcome: "decided",
            message: t("Recorded as your self-review. Another member approves it next."),
          });
        } else setFailure(error);
      };
      try {
        // The decision names the wording the reviewer read and the original
        // beside it. When either changed since, it is held for the prompt
        // before anything is recorded.
        await sender.send(
          [
            decideTranslation(
              itemName,
              block,
              locale,
              outcome,
              inDocument ? shown : undefined,
              why?.reasons,
            ),
          ],
          {
            note: why?.note,
            context: { action: outcome, locale },
            onApplied: () => onAnswered({ outcome: "decided" }),
            onKept: onReadAgain,
            onReadAgain: () => {
              readPlaceAgain();
              onReadAgain();
            },
            onRefused: refused,
          },
        );
      } catch (error) {
        refused(error);
      } finally {
        setBusy(false);
      }
    },
    [
      sender,
      itemName,
      block,
      locale,
      inDocument,
      unread,
      shown,
      onAnswered,
      onReadAgain,
      readPlaceAgain,
    ],
  );

  const save = useCallback(
    async (result: TargetSaveResult, over = false) => {
      setBusy(true);
      setFailure(null);
      const show = (saved: BlockInfo) => {
        onEditing(false);
        qc.setQueryData(queryKey, { ...waiting, block: saved });
        // Whether it waits is not what it was when the editor opened.
        if (since) onReadAgain();
      };
      try {
        const content = savedTranslation(result);
        // A held change leaves the editor open on the reviewer's wording until
        // they answer the prompt, which saves it over the text that changed.
        await (over ? sender.reapply : sender.send)(
          translationOps(itemName, block, locale, { runs: content.runs, edits: result.edits }),
          {
            context: {
              action: "save",
              locale,
              mine: content.mine,
              mineStructures: content.mineStructures,
              codes: blockEdition(block, locale).content.codes,
            },
            onApplied: async (res) => {
              // What the save left behind is the server's to say, so the block
              // is read again. The save stands when that read does not land.
              const saved = await api
                .getBlock(project.id, block.id)
                .catch(() => withSavedTranslation(block, locale, content, revisionAfter(res)));
              show(saved);
            },
            onKept: () => {
              onEditing(false);
              onReadAgain();
            },
            onRefused: setFailure,
          },
        );
      } catch (error) {
        setFailure(error);
      } finally {
        setBusy(false);
      }
    },
    [
      api,
      sender,
      qc,
      queryKey,
      waiting,
      since,
      project.id,
      itemName,
      block,
      locale,
      onEditing,
      onReadAgain,
    ],
  );

  const mayDecide = can("review", locale);
  const actions: DecisionAction[] = [
    {
      id: "review-approve",
      label: t("Approve"),
      role: "confirm",
      shortcut: "a",
      disabled: !mayDecide || unread,
      title: mayDecide ? undefined : t("Approving needs the review permission for this language"),
      onAct: () => void decide(true),
    },
    ...(mayDecide
      ? [
          {
            id: "review-reject",
            label: t("Reject"),
            role: "refuse" as const,
            shortcut: "r",
            disabled: unread,
            asksWhy: true,
            onAct: (why?: Why) => void decide(false, why),
          },
        ]
      : []),
    {
      id: "review-edit",
      label: t("Edit"),
      role: "other",
      startsChange: true,
      shortcut: "e",
      onAct: () => onEditing(true),
    },
    {
      id: "review-later",
      label: t("Later", "answer a suggestion"),
      role: "other",
      shortcut: "l",
      onAct: () => onAnswered({ outcome: "later" }),
    },
  ];
  const verdict = verdictOf(judged);
  const found =
    issues.length + voiceFindings.length + (context.data?.judgement.ai_findings?.length ?? 0);
  const { getDisplayName } = useLocales();
  const sourceName = getDisplayName(sourceLocale);
  // The green mark is for a translation nothing is said about.
  const look = VERDICT[verdict === "passing" && found > 0 ? "not_checked" : verdict];
  const VerdictIcon = look.icon;
  const checked = !!checks.data && !context.isPending;
  const match = context.data?.history.match;
  const entities = block.entities ?? [];

  return (
    <ListDetailPane
      data-slot="review-translation"
      data-editing={editing || undefined}
      className="@container max-w-5xl"
      toolbar={
        <DecisionBar
          title={<Title entry={entry} />}
          busy={busy}
          keyboard={!editing && !open}
          actions={editing ? [] : actions}
          meta={
            <>
              {!checked && (checks.isFetching || context.isFetching) && (
                <span>{t("Checking…")}</span>
              )}
              {checked && (
                <span
                  data-slot="review-verdict"
                  data-verdict={verdict}
                  title={verdictDetail(judged)}
                  className={cn("inline-flex items-center gap-1", look.className)}
                >
                  <VerdictIcon aria-hidden className="size-3" />
                  {verdictLabel(judged, found)}
                </span>
              )}
              {checked &&
                uncheckedReasons(judged).map((why) => (
                  <span key={why} data-slot="review-unchecked">
                    {why}
                  </span>
                ))}
              <Button
                size="icon-xs"
                variant="ghost"
                data-slot="review-check-again"
                aria-label={t("Check again")}
                title={t("Check again")}
                disabled={checks.isFetching}
                onClick={() => void checks.refetch()}
              >
                <RefreshCw aria-hidden className={cn(checks.isFetching && "animate-spin")} />
              </Button>
              {waiting.pre_review && (
                <span title={waiting.pre_review.reviewer}>
                  {t("AI review: {score}", { score: waiting.pre_review.score })}
                </span>
              )}
              {waiting.self_review && (
                <span>{t("Self-reviewed by {name}", { name: waiting.self_review.by })}</span>
              )}
            </>
          }
        />
      }
    >
      <div ref={answer} className="flex scroll-mt-24 flex-col gap-3 empty:hidden">
        {failure != null && (
          <ErrorNotice
            error={failure}
            title={t("The decision was not recorded")}
            variant="inline"
          />
        )}
        <ChangePrompts
          sender={sender}
          editing={
            written && {
              written: savedTranslation(written),
              onReapply: () => void save(written, true),
            }
          }
          className="space-y-2"
        />
      </div>
      {done && (
        <p role="status" className="text-sm text-success">
          {done}
        </p>
      )}

      <div className="flex flex-col gap-3">
        <div
          ref={texts}
          className="flex flex-col gap-3"
          onMouseUp={choose}
          onKeyUp={choose}
          onTouchEnd={choose}
        >
          {(editing || !entry.place || placeRead === "failed") && (
            <div ref={pair} className="grid scroll-mt-24 gap-4 @2xl:grid-cols-2">
              <Side locale={sourceLocale}>
                <div
                  className={CELL}
                  data-slot="review-source"
                  data-passage-side="source"
                  {...directionAttrs(sourceLocale)}
                >
                  <FormattedSourceDisplay
                    runs={sourceRuns(block)}
                    entities={entities}
                    locale={sourceLocale}
                  />
                </div>
              </Side>
              <Side locale={locale}>
                {editing ? (
                  <div
                    className="rounded-md border border-primary/40 bg-card p-2"
                    data-slot="review-editor"
                  >
                    {since && (
                      <p
                        role="status"
                        data-slot="review-since"
                        className="mb-2 text-xs text-muted-foreground"
                      >
                        {since === "decided"
                          ? t("This was decided after you opened it. Saving changes it again.")
                          : t(
                              "This block changed after you opened it. Save shows you the new text.",
                            )}
                      </p>
                    )}
                    <TargetEditor
                      block={block}
                      locale={locale}
                      onSave={(result) => save(result)}
                      onChange={onWritten}
                      onCancel={() => onEditing(false)}
                      compact
                    />
                  </div>
                ) : (
                  <div
                    className={CELL}
                    data-slot="review-target"
                    data-passage-side="edition"
                    {...directionAttrs(locale)}
                  >
                    <CollapsedTargetCell
                      block={block}
                      locale={locale}
                      testId="review-target-text"
                    />
                  </div>
                )}
              </Side>
            </div>
          )}
          {entry.place && (
            // Without this the browser holds the document still, and what opens
            // above it opens out of sight.
            <section aria-label={t("In the document")} className="[overflow-anchor:none]">
              <PassageAt
                at={entry.place}
                read={readPlace}
                onRead={onPlaceRead}
                // The header names the document.
                titled={false}
                onOpenDocument={onOpenDocument}
              />
            </section>
          )}
        </div>
        {/* Outside what listens for a selection: pressing one of these ends it. */}
        <div data-slot="review-acts" className="flex flex-wrap items-center gap-1">
          <ChangeButton
            size="xs"
            variant="ghost"
            disabled={chosen?.side !== "source"}
            title={
              chosen?.side === "source"
                ? `“${chosen.words}”`
                : t("Select the words in the {language} text first", { language: sourceName })
            }
            onClick={() => chosen && setOpen({ dialog: "term", text: chosen.words })}
          >
            <Tag aria-hidden />
            {t("Add a term")}
          </ChangeButton>
          {voiceProfileId && (
            <ChangeButton
              size="xs"
              variant="ghost"
              title={chosen && `“${chosen.words}”`}
              onClick={() => setOpen({ dialog: "rule", text: chosen?.words ?? targetText })}
            >
              <Wand2 aria-hidden />
              Suggest a rule
            </ChangeButton>
          )}
          {!structured && (
            <Button size="xs" variant="ghost" onClick={() => setOpen({ dialog: "source" })}>
              <FileText aria-hidden />
              Propose a source change
            </Button>
          )}
        </div>
        {entities.length > 0 && (
          <div className="flex flex-wrap items-center gap-1.5">
            {entities.map((entity) => (
              <span
                key={entity.key}
                className="inline-flex items-center gap-1 rounded-full border border-border px-2 py-0.5 text-xs"
              >
                <span className="text-muted-foreground">{entityLabel(entity.type)}</span>
                <span translate="no">{entity.text}</span>
                <Button
                  size="xs"
                  variant="link"
                  className="h-auto p-0"
                  onClick={() =>
                    api
                      .promoteEntityToConcept(project.id, itemName, block.id, entity.key)
                      .then(() => setDone(t("Added to the terms.")), setFailure)
                  }
                >
                  Add to terms
                </Button>
              </span>
            ))}
          </div>
        )}
      </div>

      {checks.error != null && (
        <InlineError error={checks.error} title={t("The checks did not run")} />
      )}
      {checks.data && found > 0 && (
        <JudgementCard
          findings={findingViews(issues, voiceFindings)}
          aiScore={context.data?.judgement.ai_score}
          aiModel={context.data?.judgement.ai_model}
          aiFindings={context.data?.judgement.ai_findings}
          testId="review-checks"
        >
          {/* The document marks what the checks found on the text itself. */}
          {placeRead !== "read" && targetText && issues.length + voiceFindings.length > 0 && (
            <div className={CELL} {...directionAttrs(locale)}>
              <AnchoredTarget node={node} side={locale} text={targetText} />
            </div>
          )}
        </JudgementCard>
      )}

      {context.error != null && (
        <InlineError
          error={context.error}
          title={t("The rules and the history could not be read")}
        />
      )}
      {/* Each card is left out when it has nothing to say. */}
      <div className="grid grid-cols-[repeat(auto-fit,minmax(min(100%,20rem),1fr))] items-start gap-4 empty:hidden">
        <NoteCard note={context.data?.neighbourhood.note} />
        <PointCard
          point={context.data?.point}
          termHits={context.data ? termHitViews(context.data.terms) : undefined}
          voiceScore={context.data?.voice_score}
          voiceBar={context.data?.voice_bar}
        />
        <HistoryCard
          history={context.data?.history}
          sourceLocale={sourceLocale}
          locale={locale}
          onUseMatch={match && !editing ? () => void save(matchSaveResult(match)) : undefined}
        />
        <ProvenanceCard
          provenance={context.data?.provenance}
          note={context.data ? latestNote(context.data.notes) : undefined}
        />
      </div>

      {open?.dialog === "term" && (
        <AddTermDialog
          projectId={project.id}
          words={open.text}
          sourceLocale={sourceLocale}
          locale={locale}
          known={context.data ? termHitViews(context.data.terms) : undefined}
          onClose={() => setOpen(undefined)}
          onAdded={(message) => {
            setDone(message);
            void context.refetch();
          }}
        />
      )}
      {voiceProfileId && (
        <SuggestVoiceRuleDialog
          open={open?.dialog === "rule"}
          onOpenChange={(o) => !o && setOpen(undefined)}
          projectId={project.id}
          stream={stream}
          profileId={voiceProfileId}
          initialOriginal={open?.dialog === "rule" ? open.text : ""}
          blockId={block.id}
          onDone={setDone}
        />
      )}
      {open?.dialog === "source" && (
        <ProposeSourceChangeDialog
          open
          onOpenChange={(o) => !o && setOpen(undefined)}
          projectId={project.id}
          block={block}
          itemName={itemName}
          sourceLocale={sourceLocale}
          foundInLocale={locale}
          localeCount={project.target_languages?.length ?? 0}
          onDone={setDone}
        />
      )}
    </ListDetailPane>
  );
}

/** One side of the pair: its language and its text. */
function Side({ locale, children }: { locale: string; children: ReactNode }) {
  return (
    <section className="flex min-w-0 flex-col gap-1.5">
      <span className="text-xs text-muted-foreground">
        <LanguageName locale={locale} />
      </span>
      {children}
    </section>
  );
}
