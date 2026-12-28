// The suggestion whose texts the Review tab shows beside its list, in a wide
// window: the card of the project the person touched last. The list sets it and
// the detail draws it (app/(tabs)/review/).
import type { ContextCard, ProjectScope } from "@neokapi/bowrain-client";
import { createContext, use, useMemo, useState, type ReactNode } from "react";

export interface ChosenSuggestion {
  scope: ProjectScope;
  /** Absent when the project's list has no card to show. */
  card: ContextCard | undefined;
}

interface Choice {
  /** Absent while the cards load. */
  chosen: ChosenSuggestion | undefined;
  choose: (next: ChosenSuggestion | undefined) => void;
}

const ChoiceContext = createContext<Choice>({ chosen: undefined, choose: () => undefined });

export function SuggestionChoice({ children }: { children: ReactNode }) {
  const [chosen, choose] = useState<ChosenSuggestion>();
  const value = useMemo(() => ({ chosen, choose }), [chosen]);
  return <ChoiceContext value={value}>{children}</ChoiceContext>;
}

export const useSuggestionChoice = () => use(ChoiceContext);
