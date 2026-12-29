// What is known about one text of a document: the translation approved for it
// before and what the content memory holds, the rules that hold for it, how it
// was made, and every change recorded to it.

import { useQuery } from "@tanstack/react-query";
import type { ChangePort } from "@neokapi/editor";
import type { Run } from "@neokapi/kapi-format";
import {
  ErrorNotice,
  HistoryCard,
  NoteCard,
  PointCard,
  ProvenanceCard,
  LinesShape,
} from "@neokapi/ui-primitives";
import type { PlaceText } from "@neokapi/ui-primitives/passage";
import { t } from "@neokapi/i18n-react/runtime";
import { api } from "../../hooks/useApi";
import { qk } from "../../lib/queryKeys";
import { ChangesCard } from "../edit/ChangesCard";

export interface AboutTextProps {
  tabID: string;
  /** The text the page is at. */
  at: PlaceText;
  changes: ChangePort;
  /** Takes a wording from the content memory as the translation. */
  onUse?: (runs: readonly Run[]) => void;
}

export function AboutText({ tabID, at, changes, onUse }: AboutTextProps) {
  const { ref, text, unit, locale } = at;
  const translation = ref.edition !== undefined && !unit.fixed;
  const known = useQuery({
    queryKey: [...qk.reviewUnit(tabID, locale ?? "", ref.doc, ref.block), text.rev],
    queryFn: () => api.getReviewUnit(tabID, locale ?? "", ref.doc, ref.block),
    enabled: translation && !!locale,
  });
  const recorded = useQuery({
    queryKey: [...qk.reviewUnit(tabID, ref.edition ?? "", ref.doc, ref.block), "changes", text.rev],
    queryFn: () => changes.history({ ref }),
  });
  const context = known.data?.context;
  const match = context?.history?.match;
  const held: Run[] | undefined =
    match && (match.target_runs?.length ? (match.target_runs as Run[]) : [{ text: match.target }]);
  const inUse = JSON.stringify(held) === JSON.stringify(text.runs);
  return (
    <div className="space-y-4" data-slot="about-text">
      {known.error && (
        <ErrorNotice error={known.error} title={t("What is known about this block was not read")} />
      )}
      {known.isLoading && <LinesShape />}
      {context && (
        <>
          <NoteCard note={context.neighbourhood.note} />
          <HistoryCard
            history={context.history}
            sourceLocale={at.document.language}
            locale={locale}
            onUseMatch={held && onUse && !inUse ? () => onUse(held) : undefined}
          />
          <PointCard point={context.point} />
          <ProvenanceCard provenance={context.provenance} />
        </>
      )}
      <ChangesCard history={recorded.data} loading={recorded.isLoading} />
    </div>
  );
}
