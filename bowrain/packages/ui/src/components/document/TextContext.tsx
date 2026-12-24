import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import type { PassageMark } from "@neokapi/contract-types";
import { t } from "@neokapi/i18n-react/runtime";
import type { Run } from "@neokapi/kapi-format";
import { isSubmitKey } from "@neokapi/project-screens";
import {
  Button,
  ErrorNotice,
  HistoryCard,
  Input,
  PointCard,
  ProvenanceCard,
  SectionHeading,
  Skeleton,
  When,
} from "@neokapi/ui-primitives";
import type { PlaceText } from "@neokapi/ui-primitives/passage";
import { useApi } from "../../context/ApiContext";
import { useWorkspace } from "../../context/WorkspaceContext";
import { matchSaveResult, termHitViews } from "../review/reviewContext";

export interface TextContextProps {
  projectId: string;
  stream: string;
  /** The text the page is at. */
  at: PlaceText;
  /** Saves a recycled translation. Absent for a reader who may not write it. */
  onUse?: (runs: readonly Run[]) => void;
  /** Writes a note on the text. */
  onNote?: (text: string) => Promise<void>;
}

/**
 * What is known about one text of a document: the rules and terms that hold for
 * its translation, what it was before and what matches it, how it was made, and
 * the notes on it.
 */
export function TextContext({ projectId, stream, at, onUse, onNote }: TextContextProps) {
  const api = useApi();
  const { activeWorkspace } = useWorkspace();
  const ws = activeWorkspace?.slug ?? "";
  const block = at.unit.id ?? at.ref.block;
  const { locale } = at;
  const translation = at.ref.edition !== undefined;
  const context = useQuery({
    queryKey: ["review-context", ws, projectId, stream, block, locale, at.text.rev],
    queryFn: () => api.getReviewContext(ws, projectId, at.ref.doc, block, locale ?? "", stream),
    enabled: translation && !!locale && !at.unit.fixed,
    staleTime: 30_000,
    retry: false,
  });
  const { data, error } = context;
  const match = data?.history.match;
  const recycled = match && matchSaveResult(match).runs;
  const inUse = JSON.stringify(recycled) === JSON.stringify(at.text.runs);
  return (
    <div className="space-y-4" data-slot="text-context">
      {error && (
        <ErrorNotice error={error} title={t("The rules and the history could not be read")} />
      )}
      {context.isLoading && <Skeleton className="h-20" />}
      {data && (
        <>
          <HistoryCard
            history={data.history}
            sourceLocale={at.document.language}
            locale={locale}
            onUseMatch={recycled && onUse && !inUse ? () => onUse(recycled) : undefined}
          />
          <PointCard
            point={data.point}
            termHits={termHitViews(data.terms)}
            voiceScore={data.voice_score}
            voiceBar={data.voice_bar}
          />
          <ProvenanceCard provenance={data.provenance} />
        </>
      )}
      <Notes notes={at.marks.filter((m) => m.kind === "note")} onNote={onNote} />
    </div>
  );
}

function Notes({
  notes,
  onNote,
}: {
  notes: readonly PassageMark[];
  onNote?: (text: string) => Promise<void>;
}) {
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>();
  if (notes.length === 0 && !onNote) return null;
  const add = async () => {
    const note = text.trim();
    if (!note || !onNote || busy) return;
    setBusy(true);
    setFailure(undefined);
    try {
      await onNote(note);
      setText("");
    } catch (error) {
      setFailure(error);
    } finally {
      setBusy(false);
    }
  };
  return (
    <section className="space-y-2" data-slot="text-notes">
      <SectionHeading>{t("Notes")}</SectionHeading>
      {notes.map((note) => (
        <div key={note.id} className="text-sm">
          <p translate="no">{note.title}</p>
          <p className="text-[11px] text-muted-foreground">
            {note.by && <span translate="no">{note.by} · </span>}
            {note.at && <When iso={note.at} timeStyle="none" />}
          </p>
        </div>
      ))}
      {onNote && (
        <div className="flex gap-1.5">
          <Input
            value={text}
            onChange={(e) => setText(e.target.value)}
            onKeyDown={(e) => isSubmitKey(e) && void add()}
            aria-label={t("New note")}
            placeholder={t("New note")}
            className="h-7 text-xs"
          />
          <Button
            size="xs"
            variant="outline"
            disabled={!text.trim() || busy}
            onClick={() => void add()}
          >
            {t("Add")}
          </Button>
        </div>
      )}
      {failure !== undefined && <ErrorNotice error={failure} title={t("The note was not saved")} />}
    </section>
  );
}
