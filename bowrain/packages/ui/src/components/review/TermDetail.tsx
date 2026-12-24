import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import type {
  ContextCard,
  ContextDecision,
  ContextDecisionResult,
  ContextItemRef,
} from "@neokapi/bowrain-client";
import { t } from "@neokapi/i18n-react/runtime";
import {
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
import {
  Fact,
  Facts,
  HiddenIn,
  LanguageName,
  type Answered,
  type ProjectEntryProps,
} from "./entryDetail";
import { SuggestedWrites, writeInWords } from "./SuggestedWrite";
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
    case "other_project":
      return t("This changes a term of another project, so it can’t be kept here.");
    case "no_change":
      return t("The terms say this already.");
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

/**
 * The proposal in one line, from the queue's entry or the card. The card of a
 * suggested write is read later than the entry, and says what it does now.
 */
function titleOf(entry: ProjectEntryProps["entry"], card?: ContextCard): string {
  const rule = card?.term;
  const written = card?.links || card?.writes || card?.removed ? writeInWords(card) : undefined;
  return (
    proposalLine(
      (entry.term?.translation ? entry.term : (written ?? entry.term)) ?? {
        text: card?.translation?.term ?? (rule ? rule.replacement : card?.terms?.[0]?.text),
        avoid: rule?.term,
        translation: card?.translation?.proposed,
      },
    ) ?? shown(entry.line)
  );
}

/** The wordings to look for in the source: the one to avoid, else the term. */
function wordings(entry: ProjectEntryProps["entry"], card: ContextCard): string[] {
  if (entry.term) return [entry.term.avoid || entry.term.text || (entry.term.removes ?? "")];
  if (card.term) return [card.term.term, ...(card.term.forms ?? [])];
  if (card.translation) return [card.translation.term];
  return card.terms?.[0] ? [card.terms[0].text] : [];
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
  // "Not a term" answers a proposal that does nothing but add one.
  const { edit, other_project: elsewhere, removes, links } = entry.term ?? {};
  const adds = !(card.translation || edit || elsewhere || removes || links);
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
              label: adds ? t("Not a term") : t("Reject"),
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
      <SuggestedWrites card={card} />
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
