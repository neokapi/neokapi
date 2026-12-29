import { useMemo, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import type { PassageMark } from "@neokapi/contract-types";
import { t } from "@neokapi/i18n-react/runtime";
import { ABSENT_REVISION } from "@neokapi/editor";
import { parseEditionKey, type Run } from "@neokapi/kapi-format";
import { isSubmitKey } from "@neokapi/project-screens";
import {
  Button,
  ErrorNotice,
  HistoryCard,
  NoteCard,
  Input,
  PointCard,
  ProvenanceCard,
  SectionHeading,
  Skeleton,
  When,
} from "@neokapi/ui-primitives";
import type { PlaceText } from "@neokapi/ui-primitives/passage";
import { Trash2 } from "lucide-react";
import { useApi } from "../../context/ApiContext";
import { useWorkspace } from "../../context/WorkspaceContext";
import { ConfirmDialog } from "../ConfirmDialog";
import { matchSaveResult, termHitViews } from "../review/reviewContext";
import { EarlierVersions, earlierVersions } from "./EarlierVersions";
import { OtherLanguages } from "./OtherLanguages";
import { useTextKnowledge } from "./useTextKnowledge";

/** How many entries of a text's history are read: its versions and the decisions on them. */
const HISTORY = 100;

export interface TextContextProps {
  projectId: string;
  stream: string;
  /** The text the page is at. */
  at: PlaceText;
  /**
   * Saves a wording the translation can take: a recycled one, or one it had.
   * Absent for a reader who may not write it.
   */
  onUse?: (runs: readonly Run[]) => void;
  /** Writes the translation of a term where the reader is typing. Absent while they are not. */
  onInsert?: (words: string) => void;
  /** Opens the text in another language. */
  onOpen: (edition: string) => void;
  /** Writes a note on the text. */
  onNote?: (text: string) => Promise<void>;
  /** Removes a note. */
  onRemoveNote?: (id: string) => Promise<void>;
}

/**
 * What is known about one text of a document: the rules and terms that hold for
 * its translation, what it was before and what matches it, how it was made, how
 * other languages say it, and the notes on it.
 */
export function TextContext({
  projectId,
  stream,
  at,
  onUse,
  onInsert,
  onOpen,
  onNote,
  onRemoveNote,
}: TextContextProps) {
  const api = useApi();
  const { activeWorkspace } = useWorkspace();
  const ws = activeWorkspace?.slug ?? "";
  const block = at.unit.id ?? at.ref.block;
  const { locale } = at;
  const translation = at.ref.edition !== undefined;
  const context = useTextKnowledge(projectId, stream, at);
  const { edition = "" } = at.ref;
  const history = useQuery({
    queryKey: ["text-history", ws, projectId, stream, block, edition, at.text.rev],
    queryFn: () => api.getBlockHistory(ws, projectId, block, edition, HISTORY, stream),
    enabled: translation && !at.unit.fixed && at.text.rev !== ABSENT_REVISION,
    staleTime: 30_000,
    retry: false,
  });
  const versions = useMemo(
    () => earlierVersions(history.data ?? [], at.text.runs as Run[]),
    [history.data, at.text.runs],
  );
  const { data, error } = context;
  // What the server says of the rules and the match holds for the language. The
  // rest is about the plain translation, and not the one for a tone or channel.
  const { tone, channel } = parseEditionKey(edition);
  const plain = !tone && !channel;
  const match = data?.history.match;
  const recycled = match && matchSaveResult(match).runs;
  const inUse = JSON.stringify(recycled) === JSON.stringify(at.text.runs);
  return (
    <div className="space-y-4" data-slot="text-context">
      {error && (
        <ErrorNotice error={error} title={t("The rules and the history could not be read")} />
      )}
      {history.error && (
        <ErrorNotice error={history.error} title={t("The earlier versions could not be read")} />
      )}
      {(context.isLoading || history.isLoading) && <Skeleton className="h-20" />}
      {!context.isLoading && !history.isLoading && (
        <>
          <NoteCard note={data?.neighbourhood.note} />
          <HistoryCard
            history={plain ? data?.history : { match }}
            sourceLocale={at.document.language}
            locale={locale}
            onUseMatch={recycled && onUse && !inUse ? () => onUse(recycled) : undefined}
          />
          <EarlierVersions key={at.ref.block} at={at} versions={versions} onRestore={onUse} />
          {data && (
            <PointCard
              point={data.point}
              termHits={termHitViews(data.terms)}
              onInsertTerm={onInsert}
              voiceScore={data.voice_score}
              voiceBar={data.voice_bar}
            />
          )}
          <ProvenanceCard provenance={plain ? data?.provenance : undefined} />
        </>
      )}
      {!at.unit.fixed && (
        <OtherLanguages
          key={at.ref.block}
          projectId={projectId}
          stream={stream}
          at={at}
          onOpen={onOpen}
        />
      )}
      <Notes
        key={`${at.ref.doc}#${at.ref.block}`}
        projectId={projectId}
        stream={stream}
        block={block}
        marks={at.marks.filter((m) => m.kind === "note")}
        onNote={onNote}
        onRemove={onRemoveNote}
      />
    </div>
  );
}

/**
 * The notes on a text. The marks of the page say that there are some and give
 * the first line of each; the notes themselves are read when there are.
 */
function Notes({
  projectId,
  stream,
  block,
  marks,
  onNote,
  onRemove,
}: {
  projectId: string;
  stream: string;
  block: string;
  marks: readonly PassageMark[];
  onNote?: (text: string) => Promise<void>;
  onRemove?: (id: string) => Promise<void>;
}) {
  const api = useApi();
  const { activeWorkspace } = useWorkspace();
  const ws = activeWorkspace?.slug ?? "";
  const { data } = useQuery({
    queryKey: ["text-notes", ws, projectId, stream, block, marks.map((m) => [m.id, m.at])],
    queryFn: () => api.listBlockNotes(ws, projectId, block, stream),
    enabled: marks.length > 0,
    retry: false,
  });
  const notes = marks.map((mark) => {
    const note = data?.find((n) => n.id === mark.id);
    return { ...mark, text: note?.text ?? mark.title, removable: note?.removable };
  });
  const [removing, setRemoving] = useState<string>();
  const field = useRef<HTMLInputElement>(null);
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<{ error: unknown; title: string }>();
  if (notes.length === 0 && !onNote) return null;
  const remove = async (id: string) => {
    setRemoving(undefined);
    setFailure(undefined);
    try {
      await onRemove?.(id);
      // The note took its button with it, and the keyboard goes on from the field.
      field.current?.focus();
    } catch (error) {
      setFailure({ error, title: t("The note was not deleted") });
    }
  };
  const add = async () => {
    const note = text.trim();
    if (!note || !onNote || busy) return;
    setBusy(true);
    setFailure(undefined);
    try {
      await onNote(note);
      setText("");
    } catch (error) {
      setFailure({ error, title: t("The note was not saved") });
    } finally {
      setBusy(false);
    }
  };
  return (
    <section className="space-y-2" data-slot="text-notes">
      <SectionHeading>{t("Notes")}</SectionHeading>
      {notes.map((note) => (
        <div key={note.id} className="flex items-start gap-1 text-sm">
          <div className="min-w-0 flex-1">
            <p className="whitespace-pre-wrap break-words" translate="no">
              {note.text}
            </p>
            <p className="text-[11px] text-muted-foreground">
              {note.by && <span translate="no">{note.by} · </span>}
              {note.at && <When iso={note.at} timeStyle="none" />}
            </p>
          </div>
          {onRemove && note.removable && (
            <Button
              size="icon-xs"
              variant="ghost"
              className="text-muted-foreground"
              aria-label={t("Delete note")}
              onClick={() => setRemoving(note.id)}
            >
              <Trash2 aria-hidden />
            </Button>
          )}
        </div>
      ))}
      {onNote && (
        <div className="flex gap-1.5">
          <Input
            ref={field}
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
      {failure && <ErrorNotice {...failure} />}
      <ConfirmDialog
        open={removing !== undefined}
        onOpenChange={(open) => !open && setRemoving(undefined)}
        onConfirm={() => removing && void remove(removing)}
        title={t("Delete this note?")}
        description={notes.find((n) => n.id === removing)?.text ?? ""}
        confirmLabel={t("Delete")}
        cancelLabel={t("Cancel")}
        variant="destructive"
      />
    </section>
  );
}
