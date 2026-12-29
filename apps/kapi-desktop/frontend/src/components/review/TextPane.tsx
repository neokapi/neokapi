// One text that waits, in its document, with what decides it: a translation to
// approve, or the original its translations wait for. Every edit and decision
// is a change set that names the revision of the words on screen, so a text
// that changed meanwhile is shown as it stands and asked about, never
// overwritten or approved unread.

import { useCallback, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { CheckCircle2, CircleAlert } from "lucide-react";
import type {
  ChangeResult,
  CodeRead,
  PassageAddress,
  ReviewContext,
} from "@neokapi/contract-types";
import {
  EditionEditPanel,
  EditionText,
  GatePrompt,
  StalePrompt,
  decideOp,
  invalidatedEditions,
  setContentOps,
  shownText,
  toChangeRuns,
  useChangeSender,
  type ChangePort,
  type ChangeSender,
  type EditionContent,
  type ShownText,
} from "@neokapi/editor";
import type { Run } from "@neokapi/kapi-format";
import { DecisionBar, type DecisionAction, type Why } from "@neokapi/project-screens";
import {
  ErrorNotice,
  HistoryCard,
  JudgementCard,
  ListDetailPane,
  LocaleLabel,
  NeighbourhoodCard,
  NoteCard,
  ProvenanceCard,
  RunText,
  checkFindingViews,
  cn,
  directionAttrs,
  labelCodesFromRuns,
  localeLabel,
} from "@neokapi/ui-primitives";
import { PassageAt, type PassageRead } from "@neokapi/ui-primitives/passage";
import { t } from "@neokapi/i18n-react/runtime";
import { useHeldText } from "../../context/TypedTextContext";
import { api } from "../../hooks/useApi";
import { useInvalidateOnEvent } from "../../hooks/useInvalidateOnEvent";
import { CONTENT_EVENTS, type TabPassages } from "../../lib/passages";
import { qk } from "../../lib/queryKeys";
import { readRow, rowRef } from "../../lib/reviewQueue";
import type { ReviewItem, ReviewUnitDetail } from "../../types/api";
import { ChangesCard } from "../edit/ChangesCard";
import { AIHelp, type RunAIAction } from "./AIHelp";
import { ReviewPointSummary } from "./ReviewPointSummary";

export interface TextPaneProps {
  tabID: string;
  item: ReviewItem;
  changes: ChangePort;
  passages: TabPassages;
  /** Reads what is known about a translation. Stands in for the backend in tests. */
  loadUnit?: (item: ReviewItem) => Promise<ReviewUnitDetail | null>;
  /** The same for an original. */
  loadSourceContext?: (item: ReviewItem) => Promise<ReviewContext | null>;
  onAIAction?: RunAIAction;
  onOpenDocument?: (at: PassageAddress) => void;
  onDecided: () => void;
  onLater: () => void;
  /** An edit landed. A translation comes with how its row reads now. */
  onEdited: (to?: Partial<ReviewItem>) => void;
}

/** A path's last part. The whole path is the tooltip. */
const baseName = (path: string) => path.split(/[\\/]/).pop() || path;

/** A passage read that says when the place could not be shown. */
function usePlaceRead(read: PassageRead) {
  const [failed, setFailed] = useState(false);
  const shown = useRef(false);
  const readPlace = useCallback<PassageRead>(
    async (request) => {
      try {
        const passage = await read(request);
        shown.current = true;
        setFailed(false);
        return passage;
      } catch (error) {
        // More of the document can fail with the place still on screen.
        if (!shown.current) setFailed(true);
        throw error;
      }
    },
    [read],
  );
  return { readPlace, failed };
}

export function TextPane({
  tabID,
  item,
  changes,
  passages,
  loadUnit,
  loadSourceContext,
  onAIAction,
  onOpenDocument,
  onDecided,
  onLater,
  onEdited,
}: TextPaneProps) {
  const isSource = !!item.is_source;
  const queryKey = qk.reviewUnit(tabID, item.locale, item.file, item.key);
  const [editing, setEditing] = useState(false);
  // The text with its address, as the editor opens on it. The editor keeps the
  // text it opened on, so nothing reads it again meanwhile.
  const readQuery = useQuery({
    queryKey: [...queryKey, "read"],
    queryFn: () => readRow(changes, item),
    staleTime: 0,
    enabled: !editing,
  });
  useInvalidateOnEvent(CONTENT_EVENTS, [queryKey]);
  const read = readQuery.data ?? undefined;
  const unitQuery = useQuery({
    queryKey: [...queryKey, "unit"],
    queryFn: async () =>
      (loadUnit
        ? await loadUnit(item)
        : await api.getReviewUnit(tabID, item.locale, item.file, item.key)) ?? null,
    staleTime: 0,
    enabled: !isSource,
  });
  const unit = unitQuery.data ?? undefined;
  const sourceQuery = useQuery({
    queryKey: [...queryKey, "source"],
    queryFn: async () =>
      (loadSourceContext
        ? await loadSourceContext(item)
        : await api.getSourceUnitContext(tabID, item.file, item.key)) ?? null,
    staleTime: 0,
    enabled: isSource,
  });
  const model = isSource ? (sourceQuery.data ?? undefined) : unit?.context;
  const modelLoading = isSource ? sourceQuery.isLoading : unitQuery.isLoading;
  const history = useQuery({
    queryKey: [...queryKey, "changes", read?.rev],
    queryFn: () => changes.history({ ref: read!.ref }),
    enabled: !!read,
  });

  const [asking, setAsking] = useState(false);
  const [typed, setTyped] = useState(false);
  useHeldText(tabID, typed);
  const [saved, setSaved] = useState<ChangeResult>();
  // The document keeps its place on the screen when the editor opens above it,
  // which would open the editor out of sight.
  const pair = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    if (editing) pair.current?.scrollIntoView?.({ block: "nearest" });
  }, [editing]);
  const closeEditor = () => {
    setEditing(false);
    setTyped(false);
  };

  const { refetch: readText } = readQuery;
  const { refetch: readUnit } = unitQuery;
  const readAgain = useCallback(async () => {
    passages.readAgain();
    await Promise.all([readText(), isSource ? undefined : readUnit()]);
  }, [passages, readText, readUnit, isSource]);
  const edits = useChangeSender(changes, {
    onApplied: async (result) => {
      closeEditor();
      setSaved(result);
      passages.readAgain();
      await readText();
      if (isSource) return onEdited();
      const { data } = await readUnit();
      onEdited(
        data
          ? {
              source: data.source,
              target: data.target,
              rev: data.rev,
              basis: data.basis,
              has_findings: data.findings.length > 0,
              stale: false,
            }
          : undefined,
      );
    },
    onReload: readAgain,
  });
  const decisions = useChangeSender(changes, { onReload: readAgain });
  const { stale } = decisions;
  // What a decision is answered with stands there too.
  const answer = useRef<HTMLDivElement>(null);
  const answered = !!stale || !!decisions.error;
  useLayoutEffect(() => {
    if (answered) answer.current?.scrollIntoView?.({ block: "nearest" });
  }, [answered]);

  // A placeholder with no label of its own, such as a code finder's `{{name}}`,
  // is named by its words in the text.
  const codes = useMemo(
    () =>
      isSource
        ? labelCodesFromRuns(read?.codes, model?.neighbourhood?.unit?.source)
        : labelCodesFromRuns(read?.codes, unit?.target_runs, unit?.source_runs),
    [isSource, read?.codes, unit, model],
  );
  const content = useMemo(() => (read ? { ...read, codes } : null), [read, codes]);
  const sourceLocale = item.source_locale ?? unit?.source_locale ?? "";
  const original = read?.original;
  // Its words and codes, for the editor of the translation.
  const reference = useMemo(() => original && { text: original.text, codes }, [original, codes]);
  const canWrite = !!read?.ops.includes("set_content");

  const { readPlace, failed } = usePlaceRead(passages.read);
  const at = read?.ref ?? (item.relative ? rowRef(item) : undefined);
  const place: PassageAddress | undefined = at && {
    doc: at.doc,
    block: at.block,
    ...(!isSource && { edition: read?.ref.edition ?? item.locale }),
  };
  const inDocument = !!place && !failed;
  // The document is read apart from the text and can be older or newer than
  // `read`, so what a person does here names the revision they are looking at.
  const [shown, setShown] = useState<ShownText>();
  // Outside its document a translation stands beside the original of `read`.
  const { rev, basis } =
    (inDocument ? shown : read && { rev: read.rev, basis: original?.rev }) ?? {};
  const onScreen = useMemo(
    () => (read && rev ? { ...read, rev, basis } : undefined),
    [read, rev, basis],
  );

  const decide = async (outcome: "establish" | "reject", why?: Why) => {
    if (!onScreen) return;
    const res = await decisions.send([decideOp(onScreen.ref, onScreen, outcome, why?.reasons)], {
      note: why?.note,
      context: { action: outcome, locale: item.locale, codes },
    });
    if (res?.status === "applied") onDecided();
  };
  const decideAgain = async () => {
    const res = await decisions.reapply();
    if (res?.status === "applied") onDecided();
  };

  const actions: DecisionAction[] = [
    {
      id: "review-approve",
      label: isSource ? t("Approve source") : t("Approve"),
      role: "confirm",
      shortcut: "a",
      disabled: !onScreen,
      title: isSource ? t("Approves this wording. A later edit waits here again.") : undefined,
      onAct: () => void decide("establish"),
    },
    ...(isSource
      ? []
      : [
          {
            id: "review-reject",
            label: t("Reject"),
            role: "refuse" as const,
            shortcut: "r",
            disabled: !onScreen,
            asksWhy: true,
            onAct: (why?: Why) => void decide("reject", why),
          },
        ]),
    {
      id: "review-edit",
      label: t("Edit"),
      role: "other",
      shortcut: "e",
      disabled: !canWrite,
      title:
        read && !canWrite ? t("This format does not write a change to this block.") : undefined,
      onAct: () => setEditing(true),
    },
    {
      id: "review-later",
      label: t("Later", "answer a suggestion"),
      role: "other",
      shortcut: "l",
      onAct: onLater,
    },
  ];

  const findings = unit?.findings ?? [];
  const aiScore = model?.judgement.ai_score ?? unit?.ai_review_score;
  const judged = findings.length > 0 || aiScore !== undefined;
  // The wording the content memory holds, to take as the translation.
  const match = model?.history?.match;
  const held: Run[] | undefined =
    match && (match.target_runs?.length ? (match.target_runs as Run[]) : [{ text: match.target }]);
  const inUse = JSON.stringify(held) === JSON.stringify(unit?.target_runs);

  return (
    <ListDetailPane
      data-slot="review-text"
      data-editing={editing || undefined}
      className="@container max-w-5xl"
      toolbar={
        <DecisionBar
          busy={decisions.busy}
          keyboard={!editing && !asking}
          actions={editing ? [] : actions}
          title={
            <span className="flex min-w-0 flex-wrap items-center gap-x-2">
              <span className="truncate" translate="no" title={item.relative ?? item.file}>
                {baseName(item.relative ?? item.file)}
              </span>
              <span className="font-normal text-muted-foreground">
                <LocaleLabel
                  locale={isSource ? sourceLocale || item.locale : item.locale}
                  source={isSource}
                  data-slot="review-language-name"
                />
              </span>
            </span>
          }
          meta={
            <>
              {!isSource && <Verdict unit={unit} loading={unitQuery.isFetching} />}
              {aiScore !== undefined && (
                <span title={model?.judgement.ai_model ?? unit?.ai_review_model}>
                  {t("AI review: {score}", { score: aiScore })}
                </span>
              )}
              {/* The document marks it at the text. */}
              {item.stale && !inDocument && (
                <span className="text-warning-ink" data-slot="review-outdated">
                  {t("The original has changed since")}
                </span>
              )}
              {item.held && (
                <span className="text-warning-ink" data-slot="review-held">
                  {t("Every translation waits for this")}
                </span>
              )}
              <span className="truncate" translate="no" data-slot="review-unit-key">
                {item.key}
              </span>
            </>
          }
        />
      }
    >
      <div ref={answer} className="flex scroll-mt-20 flex-col gap-3 empty:hidden">
        {stale && (
          <StalePrompt
            current={stale.current}
            original={stale.original}
            codes={codes}
            locale={isSource ? sourceLocale : item.locale}
            busy={decisions.busy}
            {...(!isSource && {
              translation: {
                action: stale.context?.action ?? "establish",
                language: localeLabel(item.locale),
              },
            })}
            {...(isSource && { reapplyLabel: t("Approve the block as it is") })}
            onReapply={() => void decideAgain()}
            onDiscard={() => void decisions.discard()}
          />
        )}
        {decisions.error && !stale && (
          <ErrorNotice
            error={new Error(decisions.error)}
            title={t("The decision was not recorded")}
            variant="inline"
          />
        )}
      </div>
      {readQuery.error && (
        <ErrorNotice
          error={readQuery.error}
          title={t("The block could not be read, so you cannot decide on it here")}
          variant="inline"
        />
      )}
      {saved && isSource && <Outdated result={saved} />}

      {(editing || !inDocument) && (
        <div
          ref={pair}
          // The bar covers the top of the pane.
          className={cn("grid scroll-mt-20 gap-4", !isSource && "@2xl:grid-cols-2")}
          data-slot="review-pair"
        >
          {!isSource && (
            <Side locale={sourceLocale} source>
              <div
                className="whitespace-pre-wrap text-sm"
                data-slot="review-source"
                translate="no"
                {...directionAttrs(sourceLocale)}
              >
                {unit?.source_runs?.length ? (
                  <RunText runs={unit.source_runs} />
                ) : (
                  (unit?.source ?? item.source)
                )}
              </div>
            </Side>
          )}
          <Side locale={isSource ? sourceLocale || item.locale : item.locale} source={isSource}>
            {editing ? (
              <WriteHere>
                <EditionEditPanel
                  sender={edits}
                  content={content}
                  locale={isSource ? sourceLocale : item.locale}
                  reference={reference}
                  saveLabel={isSource ? t("Save and re-draft") : undefined}
                  note={isSource ? t("Source edited in review") : undefined}
                  compact
                  autoFocus
                  onEditsChange={(now) => setTyped(now.length > 0)}
                  onCancel={closeEditor}
                  data-slot="review-target"
                />
              </WriteHere>
            ) : (
              <div
                className="whitespace-pre-wrap text-sm"
                data-slot="review-target"
                translate="no"
                {...directionAttrs(isSource ? sourceLocale : item.locale)}
              >
                <TextNow
                  item={item}
                  unit={unit}
                  content={content}
                  locale={isSource ? sourceLocale : item.locale}
                />
              </div>
            )}
          </Side>
        </div>
      )}
      {place && (
        <section aria-label={t("In the document")}>
          <PassageAt
            at={place}
            read={readPlace}
            textFirst
            titled={false}
            onRead={(passage) => setShown(shownText(passage))}
            onOpenDocument={onOpenDocument}
          />
        </section>
      )}

      {!isSource && !editing && (
        <AIHelp
          tabID={tabID}
          item={item}
          read={onScreen}
          unit={unit}
          codes={codes}
          sender={edits}
          onAsking={setAsking}
          run={onAIAction}
        />
      )}
      {!editing && <Answers sender={edits} codes={codes} locale={item.locale} />}

      <NoteCard note={model?.neighbourhood?.note} />
      <ReviewPointSummary point={model?.point} />
      {judged && (
        <JudgementCard
          findings={unit && checkFindingViews(findings)}
          aiScore={aiScore}
          aiModel={model?.judgement.ai_model ?? unit?.ai_review_model}
          aiFindings={model?.judgement.ai_findings}
        />
      )}
      {!inDocument && (
        <NeighbourhoodCard
          neighbourhood={model?.neighbourhood}
          unitKey={item.key}
          unit={
            unit?.source_runs?.length
              ? { key: unit.key, source: unit.source_runs, target: unit.target_runs }
              : undefined
          }
          unitSource={unit?.source ?? item.source}
          unitTarget={isSource ? undefined : (unit?.target ?? item.target)}
          sourceLocale={sourceLocale}
          locale={isSource ? undefined : item.locale}
          loading={modelLoading}
        />
      )}
      {!isSource && (
        <>
          <HistoryCard
            history={model?.history}
            sourceLocale={sourceLocale}
            locale={item.locale}
            onUseMatch={
              held && content && onScreen && canWrite && !editing && !inUse
                ? () =>
                    void edits.send(
                      setContentOps({ ...content, rev: onScreen.rev }, [
                        { runs: toChangeRuns(held) },
                      ]),
                    )
                : undefined
            }
          />
          {/* The model is read after the row, whose own fields stand in for it. */}
          <ProvenanceCard
            provenance={
              model?.provenance ?? {
                origin: unit?.origin,
                review_state: unit?.review_state,
                note: unit?.note,
              }
            }
          />
        </>
      )}
      <ChangesCard history={history.data ?? null} loading={history.isLoading} />
    </ListDetailPane>
  );
}

/**
 * What was said to an edit made outside the editor: an accepted proposal, or a
 * wording taken from the content memory.
 */
function Answers({
  sender,
  codes,
  locale,
}: {
  sender: ChangeSender;
  codes?: Readonly<Record<string, CodeRead>>;
  locale: string;
}) {
  if (sender.stale) {
    return (
      <StalePrompt
        current={sender.stale.current}
        codes={codes}
        locale={locale}
        busy={sender.busy}
        onReapply={() => void sender.reapply()}
        onDiscard={() => void sender.discard()}
      />
    );
  }
  if (sender.gated) {
    return (
      <GatePrompt
        findings={sender.gated.findings}
        locale={locale}
        busy={sender.busy}
        onOverride={() => void sender.override()}
        onDismiss={sender.clear}
      />
    );
  }
  if (!sender.error) return null;
  return (
    <ErrorNotice
      error={new Error(sender.error)}
      title={t("The change was not saved")}
      variant="inline"
    />
  );
}

/**
 * The text a decision is about, and what the row and the checks hold of it until
 * it is read. It cannot be decided before that.
 */
function TextNow({
  item,
  unit,
  content,
  locale,
}: {
  item: ReviewItem;
  unit?: ReviewUnitDetail;
  content: EditionContent | null;
  locale: string;
}) {
  if (content) {
    return (
      <EditionText
        text={content.text}
        structures={content.structures}
        codes={content.codes}
        locale={locale}
      />
    );
  }
  if (item.is_source) return <>{item.source}</>;
  if (unit?.target_runs?.length) return <RunText runs={unit.target_runs} />;
  return <>{unit?.target ?? item.target ?? ""}</>;
}

/** What the checks say of a translation, in a word. */
function Verdict({ unit, loading }: { unit?: ReviewUnitDetail; loading: boolean }) {
  if (!unit) return loading ? <span>{t("Checking…")}</span> : null;
  const count = unit.findings.length;
  return count > 0 ? (
    <span className="inline-flex items-center gap-1 text-warning-ink" data-slot="review-verdict">
      <CircleAlert aria-hidden className="size-3" />
      {t("{count, plural, one {# finding} other {# findings}}", { count })}
    </span>
  ) : (
    <span className="inline-flex items-center gap-1 text-success" data-slot="review-verdict">
      <CheckCircle2 aria-hidden className="size-3" />
      {t("No findings")}
    </span>
  );
}

/** The translations an edit of the original left behind. */
function Outdated({ result }: { result: ChangeResult }) {
  const languages = invalidatedEditions(result);
  return (
    <p role="status" className="text-sm text-muted-foreground" data-slot="review-outdated">
      {languages.length === 0
        ? t("Source saved. No language has a translation of this block yet.")
        : t("Source saved. {langs} will be re-drafted on the next run.", {
            langs: languages.map((l) => localeLabel(l)).join(", "),
          })}
    </p>
  );
}

function Side({
  locale,
  source,
  children,
}: {
  locale: string;
  source?: boolean;
  children: ReactNode;
}) {
  return (
    <section className="min-w-0">
      <div className="mb-1 text-[11px] font-medium text-muted-foreground">
        <LocaleLabel locale={locale} source={source} />
      </div>
      {children}
    </section>
  );
}

/**
 * Keeps the press that opened the editor out of it. The focus moves in while
 * the key is still down, and its repeats would be typed.
 */
function WriteHere({ children }: { children: ReactNode }) {
  const pressed = useRef(false);
  return (
    <div
      className="rounded-md border border-primary/40 bg-card p-2"
      onKeyDownCapture={(e) => {
        if (!e.repeat) pressed.current = true;
        else if (!pressed.current) e.preventDefault();
      }}
    >
      {children}
    </div>
  );
}
