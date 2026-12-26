import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  wordingDecision,
  wordingForms,
  type ContextCard,
  type ContextDecision,
  type ContextDecisionResult,
  type ContextItemRef,
  type WordingEdit,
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
  RuleApplies,
  type Answered,
  type ProjectEntryProps,
} from "./entryDetail";
import { SuggestedWrites, writeInWords } from "./SuggestedWrite";
import { TermForms } from "./TermForms";
import { TermSuggestions } from "./TermSuggestions";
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
/** Says that the owner approves their own work, before they do. */
export function approvesAlone(): string {
  return t("You wrote this and nobody else here can approve it, so you approve it yourself.");
}

function keepRefused({ keep_refused: reason, approval }: ContextCard): string | undefined {
  switch (reason) {
    case "own_work":
      return t("You wrote this, so another member keeps it.");
    case "unknown_author":
      return t("Nobody is recorded as writing this, so nobody can keep it.");
    case "no_permission":
      return approval
        ? t("A member who manages all of these terms approves this.")
        : t("You can’t keep this in this project.");
    case "suggested":
      return t("You suggested this. Another member decides it.");
    case "contested":
      return t("Members disagree about this. Settle that first.");
    case "elsewhere":
      return t("This also applies where you don’t manage terms, so another member keeps it.");
    case "other_project":
      return t("This changes a term of another project, so it can’t be kept here.");
    case "no_change":
      return t("The terms already contain this.");
    case "dates":
      return t("The dates of this rule are too far away, so nobody can keep it. Reject it.");
    default:
      return undefined;
  }
}

/** Says that the rule was kept before and why it waits again. */
function keptBefore({ lapsed }: ContextCard): string | undefined {
  switch (lapsed?.why) {
    case "rights":
      return lapsed.by
        ? t("Kept by {name}, who can no longer decide about this term.", { name: lapsed.by })
        : t("Kept by a member who can no longer decide about this term.");
    case "token":
      return lapsed.by
        ? t("Kept by {name} with an API token that has no right to decide about this term.", {
            name: lapsed.by,
          })
        : t("Kept with an API token that has no right to decide about this term.");
    case "terms":
      return lapsed.by
        ? t("Kept by {name}, but this is the preferred word in the terms.", { name: lapsed.by })
        : t("Kept before, but this is the preferred word in the terms.");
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
      return t("Saved as your suggestion. Another member decides it.");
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

/** The entry's words. One opened by its address, outside the queue, has none. */
function queued({ term }: ProjectEntryProps["entry"]) {
  return term && (term.text || term.avoid || term.removes || term.links) ? term : undefined;
}

/** What a suggested write does, in the words of the queue's line. */
function written(card?: ContextCard) {
  if (card?.translation) return undefined;
  return card?.links || card?.writes || card?.removed ? writeInWords(card) : undefined;
}

/**
 * The card with the proposed term as the reader words it, which is the one to
 * use from then on: a term the concept has already is that one, and the one
 * before it may still be used (Go termcandidate.KeepTranslation).
 */
function inWording(card: ContextCard, text: string, forms: readonly string[]): ContextCard {
  const { translation, writes } = card;
  if (!translation || !writes) return card;
  const { proposed, locale } = translation;
  const kept = text.trim() || proposed;
  if (kept === proposed && forms.join("\n") === (translation.forms ?? []).join("\n")) return card;
  return {
    ...card,
    writes: writes.map((write) => {
      const was = write.was?.terms ?? [];
      const held = was.find(
        (term) => term.locale === locale && term.text.toLowerCase() === kept.toLowerCase(),
      );
      const terms = was.map((term) => {
        if (term === held) {
          return { ...term, status: "preferred", forms: forms.length ? [...forms] : term.forms };
        }
        if (term.locale !== locale || term.status !== "preferred") return term;
        return { ...term, status: "admitted" };
      });
      if (!held) terms.push({ text: kept, locale, status: "preferred", forms: [...forms] });
      return { ...write, terms };
    }),
  };
}

/**
 * The proposal in one line, from the queue's entry or the card. The card of a
 * suggested write is read later than the entry, and says what it does now.
 */
function titleOf(entry: ProjectEntryProps["entry"], card?: ContextCard): string {
  const rule = card?.term;
  const words = queued(entry);
  return (
    proposalLine(
      (words?.translation ? words : (written(card) ?? words)) ?? {
        text: card?.translation?.term ?? (rule ? rule.replacement : card?.terms?.[0]?.text),
        avoid: rule?.term,
        translation: card?.translation?.proposed,
      },
    ) ?? shown(entry.line)
  );
}

/** The wordings to look for in the source: the one to avoid, else the term. */
function wordings(entry: ProjectEntryProps["entry"], card: ContextCard): string[] {
  const words = queued(entry) ?? written(card);
  if (words) return [words.avoid || words.text || (words.removes ?? "")];
  if (card.term) {
    const { term, forms = [], replacement = "" } = card.term;
    return term ? [term, ...forms] : [replacement];
  }
  if (card.translation) return [card.translation.term];
  return card.terms?.[0] ? [card.terms[0].text] : [];
}

/**
 * One term proposed for the terms: what it is, who proposed it and where the
 * project writes it. A proposed translation shows the term and the other forms
 * that a keep writes, and can be kept in the reader's own wording.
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
  // What the reader made of the proposed wording, for the revision it was
  // read at.
  const [typed, setTyped] = useState<{ revision: string; edit: WordingEdit }>();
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

  const { translation } = card;
  const wording = {
    proposed: translation?.proposed ?? card.term?.replacement ?? "",
    forms: translation?.forms,
  };
  const editable = card.actions.includes("edit") && wording.proposed !== "";
  const edit = typed?.revision === card.revision ? typed.edit : undefined;
  const setEdit = (next: WordingEdit) => setTyped({ revision: card.revision, edit: next });
  const term = edit?.text ?? wording.proposed;
  const forms = wordingForms(wording, edit);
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
      ...(action === "keep" && wordingDecision(wording, edit)),
    });
  const mayKeep = card.actions.includes("keep") && (!editable || !!term.trim());
  const why = keepRefused(card);
  const before = keptBefore(card);
  const definition = entry.term?.definition ?? (card.term ? undefined : card.text);
  const { author } = card;
  // "Not a term" answers a proposal that does nothing but add one.
  const {
    edit: edits,
    other_project: elsewhere,
    removes,
    links,
  } = queued(entry) ?? written(card) ?? {};
  const adds = !(card.translation || edits || elsewhere || removes || links);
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
              label: card.suggests
                ? t("Suggest", "answer a suggestion")
                : t("Keep", "answer a suggestion"),
              role: "confirm",
              shortcut: "a",
              disabled: !mayKeep,
              title: why,
              onAct: () => send("keep"),
            },
            ...(card.actions.includes("reject")
              ? [
                  {
                    id: "review-reject",
                    label: adds ? t("Not a term") : t("Reject"),
                    role: "refuse",
                    shortcut: "r",
                    onAct: () => send("reject"),
                  } satisfies DecisionAction,
                ]
              : []),
            later,
          ]}
        />
      }
    >
      {before && <p className="text-sm text-muted-foreground">{before}</p>}
      {why && <p className="text-sm text-muted-foreground">{why}</p>}
      {!why && card.approval && card.basis === "solo_owner" && (
        <p className="text-sm text-muted-foreground">{approvesAlone()}</p>
      )}
      {decide.error != null && (
        <ErrorNotice error={decide.error} title={refusalTitle(decide.error)} variant="inline" />
      )}
      {editable && (
        <div className="flex max-w-md flex-col gap-1.5">
          <Input
            aria-label={t("Wording to keep")}
            value={term}
            translate="no"
            onChange={(e) => setEdit({ ...edit, text: e.target.value })}
            onKeyDown={(e) => {
              if (isSubmitKey(e) && !decide.isPending && mayKeep) send("keep");
            }}
            {...directionAttrs(translation?.locale ?? "")}
          />
          <HiddenIn text={term} />
        </div>
      )}
      {editable && translation && (
        <div className="flex flex-col gap-1.5">
          <TermForms
            forms={forms}
            locale={translation.locale}
            onChange={(next) => setEdit({ text: term, forms: next })}
          />
          <HiddenIn text={forms.join(", ")} />
        </div>
      )}
      <SuggestedWrites card={inWording(card, term, forms)} />
      <Facts>
        {translation?.suggested?.length ? (
          <Fact name="Suggested">
            <TermSuggestions
              suggested={translation.suggested}
              locale={translation.locale}
              onUse={editable ? (s) => setEdit({ text: s.text, forms: s.forms ?? [] }) : undefined}
            />
          </Fact>
        ) : null}
        {!editable && !card.writes && forms.length > 0 && (
          <Fact name={t("Forms", "of a term")}>
            <span translate="no">{forms.map(shown).join(", ")}</span>
          </Fact>
        )}
        {!card.writes && definition && <Fact name="Definition">{shown(definition)}</Fact>}
        {translation && !card.writes && (
          <Fact name="Language">
            <LanguageName locale={translation.locale} />
          </Fact>
        )}
        {!card.writes && card.where.in && (
          <Fact name={t("Applies in")}>
            <RuleApplies where={card.where.in} />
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
