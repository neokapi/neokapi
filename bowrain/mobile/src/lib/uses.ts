// Where a project's source has the words of a suggestion. The server searches
// the source for the words of a term or a term rule and returns the places. A
// voice rule is a pattern, for which it returns up to three excerpts instead.
import type {
  ContextCard,
  ContextRuleExamples,
  ContextUses,
  FormOffer,
  ProjectScope,
} from "@neokapi/bowrain-client";
import { useQuery } from "@tanstack/react-query";

import { useAuth } from "./auth";
import { avoidedWords, useOfferedForms } from "./wordForms";

const FRESH = 5 * 60 * 1000;

/**
 * The words to search the source for: the ones a rule avoids, else the one to
 * use, and the source term of a translation. A voice rule and a note have none.
 */
export function wordsOf(card: Pick<ContextCard, "term" | "translation" | "terms">): string[] {
  const { term, translation, terms } = card;
  let words: (string | undefined)[] = [];
  if (term) words = term.term ? avoidedWords(term) : [term.replacement];
  else if (translation) words = [translation.term];
  else if (terms) words = [terms[0]?.text];
  return words.filter((w): w is string => !!w?.trim());
}

/**
 * The texts whose source has one of the words of a card. They include the forms
 * that a suggested rule is offered with, since a keep adds them to the rule:
 * the ones in `left` when the reviewer can take some out, else all of them.
 */
export function useUses(
  scope: ProjectScope,
  card: ContextCard | undefined,
  { on = true, left }: { on?: boolean; left?: readonly FormOffer[] } = {},
) {
  const { client } = useAuth();
  const { offered, reading } = useOfferedForms(card, scope.workspace, scope.project, on);
  const words = card ? [...wordsOf(card), ...(left ?? offered).map((f) => f.form)] : [];
  return useQuery<ContextUses>({
    queryKey: ["context-uses", scope.workspace, scope.project, ...words],
    enabled: on && !reading && words.length > 0,
    staleTime: FRESH,
    queryFn: ({ signal }) =>
      client.with({ signal }).contextUses(scope.workspace, scope.project, words),
  });
}

/** Excerpts of the source that a voice rule matches. */
export function useRuleExamples(
  scope: ProjectScope,
  card: Pick<ContextCard, "item">,
  enabled = true,
) {
  const { client } = useAuth();
  const { id, profile = "" } = card.item;
  return useQuery<ContextRuleExamples>({
    queryKey: ["ruleExamples", scope.workspace, scope.project, profile, id],
    enabled: enabled && profile !== "",
    staleTime: FRESH,
    queryFn: ({ signal }) =>
      client.with({ signal }).contextRuleExamples(scope.workspace, scope.project, { profile, id }),
  });
}
