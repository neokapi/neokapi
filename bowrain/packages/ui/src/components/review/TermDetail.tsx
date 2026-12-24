import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import type {
  ContextCard,
  ContextDecision,
  ContextDecisionResult,
  ContextItemRef,
  ContextTerm,
  ContextWrite,
} from "@neokapi/bowrain-client";
import type { TermStatus } from "@neokapi/concept-ui";
import { t } from "@neokapi/i18n-react/runtime";
import { ArrowRight } from "lucide-react";
import {
  Badge,
  Input,
  ListDetailPane,
  Skeleton,
  directionAttrs,
  formatList,
} from "@neokapi/ui-primitives";
import {
  DecisionBar,
  RecordedBy,
  isSubmitKey,
  proposalLine,
  shown,
  unnamedMember,
  type DecisionAction,
} from "@neokapi/project-screens";
import { useApi } from "../../context/ApiContext";
import { useWorkspace } from "../../context/WorkspaceContext";
import { ApiError, ErrorNotice } from "../../errors";
import { TermStatusChip } from "../../context-hub/concepts/TermStatusChip";
import {
  Fact,
  Facts,
  HiddenIn,
  LanguageName,
  type Answered,
  type ProjectEntryProps,
} from "./entryDetail";
import { Uses } from "./Uses";

/** The code of a refused decision (server handlers_context_deck.go). */
function refusalCode(error: unknown): string | undefined {
  const body = error instanceof ApiError ? error.body : undefined;
  return (body as { code?: string } | undefined)?.code;
}

/** Why the server refused a decision, where the reader can act on it. */
function refusalTitle(error: unknown): string {
  switch (refusalCode(error)) {
    case "stale":
      return t("This changed. Read it again before you decide.");
    case "held":
      return t("Another member is deciding this now.");
    case "no_context_key":
      return t("Push the project with kapi once before you keep its terms.");
    case "retire_needs_approval":
    case "edit_needs_approval":
      return t("Another member has to approve this.");
    default:
      return t("The decision was not recorded");
  }
}

/** Why the reader may not keep the item. */
function keepRefused(reason: ContextCard["keep_refused"]): string | undefined {
  switch (reason) {
    case "own_work":
      return t("You wrote this, so another member keeps it.");
    case "unknown_author":
      return t("Nobody is recorded as writing this, so nobody can keep it.");
    case "no_permission":
      return t("You can’t keep this in this project.");
    case "contested":
      return t("Members disagree about this. Settle that first.");
    default:
      return undefined;
  }
}

/** What a decision did, where that is not what its button says. */
function outcomeMessage(result: ContextDecisionResult): string | undefined {
  switch (result.outcome) {
    case "proposed":
      return t("Sent for review as a change.");
    case "suggested":
      return t("Your wording is saved as a suggestion. Another member keeps it.");
    case "self_reviewed":
      return t("Recorded as your self-review. Another member keeps it next.");
    case "waiting":
      return result.proposed_by?.length
        ? t("Saved as a suggestion. A reviewer decides the change proposed by {names}.", {
            names: formatList(result.proposed_by),
          })
        : t("Saved as a suggestion. A reviewer decides the change that waits.");
    default:
      return undefined;
  }
}

/** The proposal in one line, from the queue's entry or the card. */
function titleOf(entry: ProjectEntryProps["entry"], card?: ContextCard): string {
  const rule = card?.term;
  return (
    proposalLine(
      entry.term ?? {
        text: card?.translation?.term ?? (rule ? rule.replacement : card?.terms?.[0]?.text),
        avoid: rule?.term,
        translation: card?.translation?.proposed,
      },
    ) ?? shown(entry.line)
  );
}

/** The wordings to look for in the source: the one to avoid, else the term. */
function wordings(entry: ProjectEntryProps["entry"], card: ContextCard): string[] {
  if (entry.term) return [entry.term.avoid ?? entry.term.text];
  if (card.term) return [card.term.term, ...(card.term.forms ?? [])];
  if (card.translation) return [card.translation.term];
  return card.terms?.[0] ? [card.terms[0].text] : [];
}

/** Text that a proposal changes: as it is now, crossed out, and as it would be. */
function Changed({ was, now }: { was?: string; now?: string }) {
  const old = was && was !== now ? shown(was) : "";
  return (
    <span className="min-w-0 break-words" translate="no">
      {old && <del className="text-muted-foreground">{old}</del>}
      {old && now && " "}
      {now && shown(now)}
    </span>
  );
}

/** One term as a suggestion would leave it, beside what it changes of it. */
function TermLine({
  term,
  was,
  mark,
}: {
  term: ContextTerm;
  was?: ContextTerm;
  mark?: "new" | "gone";
}) {
  const status = (term.status || "approved") as TermStatus;
  const before = was && ((was.status || "approved") as TermStatus);
  return (
    <span className="flex flex-wrap items-center gap-x-2 gap-y-1" {...directionAttrs(term.locale)}>
      <Changed
        was={mark === "gone" ? term.text : undefined}
        now={mark === "gone" ? undefined : term.text}
      />
      {before && before !== status && (
        <>
          <TermStatusChip status={before} />
          <ArrowRight
            role="img"
            aria-label={t("becomes", "a term's status changes")}
            className="size-3 text-muted-foreground rtl:rotate-180"
          />
        </>
      )}
      {mark !== "gone" && <TermStatusChip status={status} />}
      {mark === "new" && (
        <Badge variant="secondary" className="h-4 px-1.5 text-[11px]">
          {t("New", "a term that a suggestion adds")}
        </Badge>
      )}
    </span>
  );
}

/**
 * What a suggestion would leave of one concept: its definition and its terms by
 * language, with what it replaces crossed out.
 */
function Written({ write }: { write: ContextWrite }) {
  const { was } = write;
  const same = (a: ContextTerm) => (b: ContextTerm) => a.text === b.text && a.locale === b.locale;
  const gone = (was?.terms ?? []).filter((term) => !write.terms.some(same(term)));
  const locales = [...new Set([...write.terms, ...gone].map((term) => term.locale))];
  return (
    <Facts>
      {(write.definition || was?.definition) && (
        <Fact name={t("Definition")}>
          <Changed was={was?.definition} now={write.definition} />
        </Fact>
      )}
      {locales.map((locale) => (
        <Fact key={locale} name={<LanguageName locale={locale} />}>
          {gone
            .filter((term) => term.locale === locale)
            .map((term) => (
              <TermLine key={term.text} term={term} mark="gone" />
            ))}
          {write.terms
            .filter((term) => term.locale === locale)
            .map((term) => {
              const before = was?.terms.find(same(term));
              const mark = was && !before ? "new" : undefined;
              return <TermLine key={term.text} term={term} was={before} mark={mark} />;
            })}
        </Fact>
      ))}
      {write.do_not_translate && <Fact name={t("Translation")}>{t("Do not translate")}</Fact>}
    </Facts>
  );
}

/**
 * One term proposed for the terms: what it is, who proposed it and where the
 * project writes it. A proposed translation can be kept in the reader's own
 * wording.
 */
export function TermDetail({
  entry,
  item,
  projectId,
  stream,
  read,
  onOpenDocument,
  onAnswered,
  gone,
}: ProjectEntryProps & { item: ContextItemRef }) {
  const api = useApi();
  const qc = useQueryClient();
  const { activeWorkspace } = useWorkspace();
  const ws = activeWorkspace?.slug ?? "";
  const queryKey = ["context-card", ws, projectId, item.kind, item.id];
  const { data: card, error } = useQuery({
    queryKey,
    queryFn: () => api.getContextCard(ws, projectId, item),
    enabled: !!ws,
    retry: false,
  });
  // What the reader typed over the proposed wording, for the revision it was
  // typed on.
  const [typed, setTyped] = useState<{ revision: string; text: string }>();
  const decide = useMutation({
    mutationFn: (d: ContextDecision) => api.decideContextCard(ws, projectId, d),
    onSuccess: (res) =>
      onAnswered({
        // A teammate's change to the rule still waits, and so does the card.
        outcome: res.outcome === "waiting" ? "moved" : "decided",
        message: outcomeMessage(res),
      } satisfies Answered),
    onError: (err) => {
      if (["stale", "not_pending"].includes(refusalCode(err) ?? "")) {
        void qc.invalidateQueries({ queryKey });
      }
    },
  });

  if (error instanceof ApiError && error.status === 404) return <>{gone}</>;
  const title = titleOf(entry, card);
  if (error) {
    return (
      <ListDetailPane toolbar={<DecisionBar title={title} />}>
        <ErrorNotice error={error} title={t("The proposal could not be read")} />
      </ListDetailPane>
    );
  }
  const later: DecisionAction = {
    id: "review-later",
    label: t("Later", "answer a suggestion"),
    role: "other",
    shortcut: "l",
    onAct: () => onAnswered({ outcome: "later" }),
  };
  if (!card) {
    return (
      <ListDetailPane toolbar={<DecisionBar title={title} actions={[later]} />}>
        <Skeleton className="h-24" />
      </ListDetailPane>
    );
  }

  const proposed = card.translation?.proposed ?? card.term?.replacement ?? "";
  const editable = card.actions.includes("edit") && proposed !== "";
  const wording = typed?.revision === card.revision ? typed.text : proposed;
  const send = (action: "keep" | "reject") =>
    decide.mutate({
      item: card.item,
      revision: card.revision,
      base_revision: card.base_revision,
      approval: card.approval && {
        waiting: card.approval.waiting,
        digest: card.approval.digest,
      },
      action,
      text: action === "keep" && wording.trim() !== proposed ? wording.trim() : undefined,
    });
  const mayKeep = card.actions.includes("keep") && (!editable || !!wording.trim());
  const why = keepRefused(card.keep_refused);
  const { author } = card;
  return (
    <ListDetailPane
      data-slot="review-term"
      className="*:not-first:max-w-3xl"
      toolbar={
        <DecisionBar
          title={title}
          busy={decide.isPending}
          actions={[
            {
              id: "review-keep",
              label: t("Keep", "answer a suggestion"),
              role: "confirm",
              shortcut: "a",
              disabled: !mayKeep,
              title: why,
              onAct: () => send("keep"),
            },
            {
              id: "review-reject",
              label: card.translation || entry.term?.edit ? t("Reject") : t("Not a term"),
              role: "refuse",
              shortcut: "r",
              disabled: !card.actions.includes("reject"),
              onAct: () => send("reject"),
            },
            later,
          ]}
        />
      }
    >
      {why && <p className="text-sm text-muted-foreground">{why}</p>}
      {decide.error != null && (
        <ErrorNotice error={decide.error} title={refusalTitle(decide.error)} variant="inline" />
      )}
      {editable && (
        <div className="flex max-w-md flex-col gap-1.5">
          <Input
            aria-label={t("Wording to keep")}
            value={wording}
            translate="no"
            onChange={(e) => setTyped({ revision: card.revision, text: e.target.value })}
            onKeyDown={(e) => {
              if (isSubmitKey(e) && !decide.isPending && mayKeep) send("keep");
            }}
            {...directionAttrs(card.translation?.locale ?? "")}
          />
          <HiddenIn text={wording} />
        </div>
      )}
      {card.writes?.map((write, i) => (
        <Written key={i} write={write} />
      ))}
      {card.writes && (card.write_count ?? 0) > card.writes.length && (
        <p className="text-sm text-muted-foreground">
          {t("{count, plural, one {# more term} other {# more terms}}", {
            count: (card.write_count ?? 0) - card.writes.length,
          })}
        </p>
      )}
      <Facts>
        {!card.writes && entry.term?.definition && (
          <Fact name="Definition">{shown(entry.term.definition)}</Fact>
        )}
        {card.translation && (
          <Fact name="Language">
            <LanguageName locale={card.translation.locale} />
          </Fact>
        )}
        <Fact name="Proposed by">
          <RecordedBy who={author.name ? author : { ...author, name: unnamedMember() }} />
          {author.on_behalf_of && (
            <span className="text-muted-foreground">
              {" "}
              {t("for {name}", { name: author.on_behalf_of })}
            </span>
          )}
        </Fact>
        {card.self_review && (
          <Fact name="Self-reviewed by">
            <span translate="no">{card.self_review.by}</span>
          </Fact>
        )}
      </Facts>
      <Uses
        projectId={projectId}
        stream={stream}
        forms={wordings(entry, card)}
        read={read}
        onOpenDocument={onOpenDocument}
      />
    </ListDetailPane>
  );
}
