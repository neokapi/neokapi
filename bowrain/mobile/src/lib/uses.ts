// Where a project's source has the words of a suggestion. The server searches
// the source for the words of a term or a term rule and returns the places. A
// voice rule is a pattern, for which it returns up to three excerpts instead.
import type {
  ContextCard,
  ContextRuleExamples,
  ContextUses,
  ProjectScope,
} from "@neokapi/bowrain-client";
import { useQuery } from "@tanstack/react-query";

import { useAuth } from "./auth";

const FRESH = 5 * 60 * 1000;

/**
 * The words to search the source for: the ones a rule avoids, else the one to
 * use, and the source term of a translation. A voice rule and a note have none.
 */
export function wordsOf(card: Pick<ContextCard, "term" | "translation" | "terms">): string[] {
  const { term, translation, terms } = card;
  let words: (string | undefined)[] = [];
  if (term) words = term.term ? [term.term, ...(term.forms ?? [])] : [term.replacement];
  else if (translation) words = [translation.term];
  else if (terms) words = [terms[0]?.text];
  return words.filter((w): w is string => !!w?.trim());
}

/** The texts whose source has one of the words. */
export function useUses(scope: ProjectScope, words: readonly string[], enabled = true) {
  const { client } = useAuth();
  return useQuery<ContextUses>({
    queryKey: ["context-uses", scope.workspace, scope.project, ...words],
    enabled: enabled && words.length > 0,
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
