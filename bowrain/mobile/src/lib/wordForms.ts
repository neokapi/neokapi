// The other forms of the words a suggested term rule avoids, as a card asks
// about them: "clients → guests" for a rule that writes "guest" and not
// "client". The server offers them. A keep sends back the ones the card shows,
// so a rule never gets a form that the reviewer did not see. A keep made before
// they are read keeps the words alone, and the server offers them again.
import type { ContextCard, ContextDecision, FormOffer } from "@neokapi/bowrain-client";
import { shown } from "@neokapi/kapi-format";
import { useQuery } from "@tanstack/react-query";
import { useState } from "react";

import { useAuth } from "./auth";
import { contextCardId } from "./contextDeck";

/** What a keep says about the forms that were shown. */
export type FormAnswer = Pick<ContextDecision, "word_forms" | "exact">;

/** The forms a card shows, and what the reviewer does with them. */
export interface WordForms {
  /** No form can be taken out, as in a read-only workspace. */
  fixed?: boolean;
  /** The forms the reviewer left in. */
  left: readonly FormOffer[];
  /** One was taken out, which undo puts back. */
  changed: boolean;
  leaveOut: (form: string) => void;
  undo: () => void;
  answer: FormAnswer;
}

/** The words a term rule avoids, with the forms of them that a person accepted. */
export function avoidedWords(term: NonNullable<ContextCard["term"]>): string[] {
  const accepted = (term.word_forms ?? []).map((f) => f.form);
  return [term.term, ...(term.forms ?? []), ...accepted].filter(Boolean);
}

/** One form as a card shows it: "clients → guests", or the form alone. */
export function formText(f: FormOffer): string {
  return shown(f.replacement ? `${f.form} → ${f.replacement}` : f.form);
}

/** Whether the server can offer forms with a card: a suggested term rule that can be kept. */
export function offersForms(card: ContextCard | undefined): card is ContextCard {
  return (
    card?.kind === "term_rule" &&
    card.status === "suggested" &&
    !!card.term?.term &&
    card.actions.includes("keep")
  );
}

/** What a keep answers: the forms left in, and with one taken out that none is offered again. */
export function formAnswer(offered: readonly FormOffer[], left: readonly FormOffer[]): FormAnswer {
  return { word_forms: [...left], ...(left.length < offered.length && { exact: true }) };
}

/**
 * The forms the server offers with a card. `on` is false for a card that is not
 * on the screen or beside it: an offer is counted over the project's text.
 */
export function useOfferedForms(
  card: ContextCard | undefined,
  ws: string,
  project: string,
  on = true,
): { offered: readonly FormOffer[]; reading: boolean } {
  const { client } = useAuth();
  const asks = on && offersForms(card);
  const { data, isLoading } = useQuery({
    queryKey: ["word-forms", ws, project, card ? contextCardId(card) : ""],
    queryFn: ({ signal }) =>
      client.with({ signal }).ruleConsequence(ws, project, card?.item.id ?? ""),
    enabled: asks,
    staleTime: 5 * 60_000,
    retry: false,
  });
  return { offered: (asks && data?.also?.forms) || [], reading: isLoading };
}

/** The forms offered with a card, or undefined where there are none or they are not read. */
export function useWordForms(
  card: ContextCard | undefined,
  ws: string,
  project: string,
  on = true,
): WordForms | undefined {
  const id = card ? contextCardId(card) : "";
  const { offered } = useOfferedForms(card, ws, project, on);
  // The forms taken out, for the card they were taken out on.
  const [out, setOut] = useState<{ id: string; forms: readonly string[] }>({ id: "", forms: [] });
  if (!offered.length) return undefined;
  const without = out.id === id ? out.forms : [];
  const left = offered.filter((f) => !without.includes(f.form));
  return {
    left,
    changed: left.length < offered.length,
    leaveOut: (form) => setOut({ id, forms: [...without, form] }),
    undo: () => setOut({ id, forms: [] }),
    answer: formAnswer(offered, left),
  };
}
