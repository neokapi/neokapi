// What a reader does with the text at the place of a document, on the page that
// shows the document: write it, suggest another wording of the original, and
// decide a translation. The page asks `renderPlace` what to draw there.

import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode,
  type Ref,
} from "react";
import type {
  ChangeResult,
  ChangeSet,
  CodeRead,
  PassageAccess,
  PassageOwner,
  PassageText,
} from "@neokapi/contract-types";
import {
  ABSENT_REVISION,
  EditionEditor,
  GatePrompt,
  PlaceholderText,
  StalePrompt,
  contentChangeSet,
  decideOp,
  isSelfReviewed,
  runsEdition,
  sameEdits,
  setContentOps,
  structuresOf,
  toChangeRuns,
  useChangeSender,
  type ChangeSender,
  type EditionEdit,
  type EditionEditorHandle,
} from "@neokapi/editor";
import type { Run } from "@neokapi/kapi-format";
import { Button, ErrorNotice, formatLocale } from "@neokapi/ui-primitives";
import {
  FixSaid,
  type CanGoOn,
  type FitsText,
  type FixOutcome,
  type PlaceParts,
  type PlaceText,
} from "@neokapi/ui-primitives/passage";
import { t } from "@neokapi/i18n-react/runtime";
import { Languages, Lock } from "lucide-react";
import type { Why } from "./AskWhy";
import { DecisionActs, isSubmitKey, type DecisionAction } from "./DecisionBar";

/** What the reader may do with a text. */
export interface TextRights {
  /** `write` saves the text. `suggest` sends it to somebody who may write it. */
  edit?: "write" | "suggest";
  /** Approves the translation, and rejects it. */
  decide?: boolean;
  /** Asks for a draft of the translation. */
  draft?: boolean;
}

/** What a host answers for the texts of its documents. */
export interface DocumentTextPort {
  /** What the reader may do with a text, by its permissions and its access. */
  rights: (at: PlaceText) => TextRights;
  /** Writes a change set, and has the page read the text again. */
  apply: (set: ChangeSet) => Promise<ChangeResult | null>;
  /** Sends the changes of the original to somebody who may write them. */
  suggest?: (set: ChangeSet) => Promise<FixOutcome>;
  /**
   * Asks for a new draft of a translation, or for its first one. Resolves once
   * it is written, with the translation as it stands then, or with nothing
   * where the host cannot tell. Rejects with why there is none.
   */
  draft?: (at: PlaceText) => Promise<PassageText | undefined>;
  /** How many languages the document is translated into. */
  languages?: number;
}

/** A text the reader writes. */
interface Writing {
  /** The text as it was when they opened it. */
  at: PlaceText;
  how: "write" | "suggest";
  /** The wording that was saved, until the page has read it. */
  saved?: { text: string; codes?: Readonly<Record<string, CodeRead>> };
}

/** What was turned down, and why. */
interface Failure {
  title: string;
  error: unknown;
}

/** A draft that was asked for. */
interface Request {
  /** The text as it was. */
  at: PlaceText;
  /** What came of it, where the text stands as it did. */
  end?: "same" | Failure;
}

export interface DocumentText {
  /** What stands at the place: the editor, or what the reader can do. */
  renderPlace: (at: PlaceText, canGoOn: CanGoOn) => PlaceParts;
  /** The reader has written something that is not saved. */
  unsaved: boolean;
  /** Says beside the editor that its text is not saved, for a page that stays there. */
  hold: () => void;
  /**
   * Saves a wording from elsewhere, such as a recycled translation. Words the
   * reader has written stay, and the page says that they are not saved.
   */
  save: (at: PlaceText, runs: readonly Run[]) => Promise<void>;
  /** Writes words where the reader is typing. Absent while they are not. */
  insert?: (words: string) => void;
}

const translated = ({ ref }: PlaceText) => ref.edition !== undefined;
const wordsOf = (edits: readonly EditionEdit[]) =>
  edits.find((e) => e.text !== undefined && !e.path)?.text;
const sameText = (a: PlaceText, b: PlaceText) =>
  a.ref.doc === b.ref.doc && a.ref.block === b.ref.block && a.ref.edition === b.ref.edition;
/** The text stands as it did: the same wording, and nothing came of it since. */
const unmoved = ({ text: a }: PlaceText, { text: b }: PlaceText) =>
  a.rev === b.rev && a.waiting === b.waiting && a.rejected === b.rejected && a.stale === b.stale;

/**
 * Editing and deciding on the page of a document. `place` names the text the
 * page is at: at another one the editor closes.
 */
export function useDocumentText(port: DocumentTextPort, place: string): DocumentText {
  const sender = useChangeSender(port);
  const [writing, setWriting] = useState<Writing>();
  const [unsaved, setUnsaved] = useState(false);
  // How often the page was told to stay, since the words were last saved.
  const [held, setHeld] = useState(0);
  const hold = () => setHeld((n) => n + 1);
  // What to go on to once the words are saved, and what to go on to now.
  const afterSave = useRef<FitsText>(undefined);
  const [goOn, setGoOn] = useState<FitsText>();
  const editor = useRef<EditionEditorHandle>(null);
  const [said, setSaid] = useState<ReactNode>();
  const [failure, setFailure] = useState<Failure>();
  // The reader can be at another text by the time a draft is there, so what came
  // of each one stays with its text.
  const [asked, setAsked] = useState<Request[]>([]);

  const close = useCallback(() => {
    setWriting(undefined);
    setUnsaved(false);
    setHeld(0);
  }, []);
  const { clear } = sender;
  // Before the page presses Enter at the place it went on to.
  useLayoutEffect(
    () => () => {
      close();
      clear();
      setGoOn(undefined);
      setSaid(undefined);
      setFailure(undefined);
    },
    [place, close, clear],
  );

  // Saves the words. `over` saves them as they stand now over the text somebody
  // else has changed, with what was typed after that was refused.
  const send = async (at: PlaceText, edits: EditionEdit[], over = false) => {
    const content = editionOf(at);
    const mine = wordsOf(edits);
    setFailure(undefined);
    await (over ? sender.reapply : sender.send)(setContentOps(content, edits), {
      ...(at.ref.edition && {
        context: {
          action: "save",
          locale: at.locale ?? "",
          codes: content.codes,
          ...(mine !== undefined && { mine }),
        },
      }),
      onApplied: (res) => {
        setUnsaved(false);
        setHeld(0);
        const outdated = new Set(
          res.ops.flatMap((op) => (op.invalidates ?? []).map((i) => i.edition)),
        ).size;
        if (outdated > 0) setSaid(<Outdated count={outdated} />);
        const after = res.ops[0]?.after;
        setWriting(
          after === at.text.rev || mine === undefined
            ? undefined
            : { at, how: "write", saved: { text: mine, codes: content.codes } },
        );
        setGoOn(() => afterSave.current);
      },
      onKept: close,
      onRefused: (error) => setFailure({ title: t("The change was not saved"), error }),
    });
  };

  const suggest = async (at: PlaceText, edits: EditionEdit[]) => {
    const refused = (error: unknown) =>
      setFailure({ title: t("The suggestion was not sent"), error });
    setFailure(undefined);
    try {
      const outcome = await port.suggest?.(contentChangeSet(setContentOps(editionOf(at), edits)));
      if (outcome?.status === "refused") refused(new Error(outcome.reason));
      else if (outcome) {
        close();
        setSaid(<FixSaid outcome={outcome} />);
      }
    } catch (error) {
      refused(error);
    }
  };

  const draft = async (at: PlaceText) => {
    setFailure(undefined);
    const say = (end?: Request["end"]) =>
      setAsked((before) => [...before.filter((a) => !sameText(a.at, at)), { at, end }]);
    say();
    try {
      const text = await port.draft?.(at);
      if (text && unmoved({ ...at, text }, at)) say("same");
    } catch (error) {
      say({ title: t("No draft was written"), error });
    }
  };

  const decide = async (at: PlaceText, outcome: "establish" | "reject", why?: Why) => {
    setFailure(undefined);
    await sender.send(
      [decideOp(at.ref, { rev: at.text.rev, basis: at.unit.source.rev }, outcome, why?.reasons)],
      {
        note: why?.note,
        context: { action: outcome, locale: at.locale ?? "", codes: editionOf(at).codes },
        onRefused: (error) => {
          if (isSelfReviewed(error)) {
            setSaid(t("Recorded as your self-review. Another member approves it next."));
          } else setFailure({ title: t("The decision was not recorded"), error });
        },
      },
    );
  };

  return {
    unsaved,
    hold,
    save: async (at, runs) => {
      if (unsaved) return hold();
      afterSave.current = undefined;
      await send(at, [{ runs: toChangeRuns(runs) }]);
    },
    // Nothing is written into words that are on their way to be saved.
    ...(writing &&
      !writing.saved &&
      !sender.busy && { insert: (words: string) => editor.current?.insertText(words) }),
    renderPlace: (at, canGoOn) => {
      if (at.unit.fixed) return {};
      const open = writing && sameText(writing.at, at) ? writing : undefined;
      // The page has read the text again, with the saved wording in it.
      if (open?.saved && open.at.text.rev === at.text.rev) {
        return {
          editor: <PlaceholderText {...open.saved} locale={at.locale} />,
          ...(goOn && { goOn }),
        };
      }
      const rights = port.rights(at);
      const edit =
        rights.edit &&
        (() => {
          setSaid(undefined);
          setFailure(undefined);
          setGoOn(undefined);
          clear();
          setWriting({ at, how: rights.edit! });
        });
      const request = asked.find((a) => sameText(a.at, at) && unmoved(a.at, at));
      const drafting = request !== undefined && !request.end;
      const answers = (mine?: string, onReapply?: () => void) => (
        <Answers
          sender={sender}
          failure={failure ?? (typeof request?.end === "object" ? request.end : undefined)}
          locale={at.locale}
          mine={mine}
          onReapply={onReapply}
        />
      );
      if (open && !open.saved) {
        const next: FitsText = (to) => !to.unit.fixed && port.rights(to).edit === "write";
        return {
          ...(goOn && { goOn }),
          editor: (
            <TextEditor
              key={open.at.text.rev}
              handleRef={editor}
              writing={open}
              changedSince={open.at.text.rev !== at.text.rev}
              languages={port.languages}
              held={held}
              busy={sender.busy}
              onChanged={(edits) => {
                setUnsaved(edits.length > 0);
                // What a rule said was about the words as they were.
                if (sender.gated) clear();
              }}
              onSave={async (edits) => {
                afterSave.current = undefined;
                await (open.how === "suggest" ? suggest(open.at, edits) : send(open.at, edits));
              }}
              onNext={
                open.how === "write" && canGoOn(next)
                  ? async (edits) => {
                      afterSave.current = next;
                      if (edits.length > 0) await send(open.at, edits);
                      else setGoOn(() => next);
                    }
                  : undefined
              }
              onCancel={() => {
                setGoOn(undefined);
                clear();
                close();
                setFailure(undefined);
              }}
              answers={(edits) =>
                answers(
                  wordsOf(edits),
                  // An editor taken back to what was read has nothing to save.
                  () => void (edits.length > 0 ? send(open.at, edits, true) : sender.discard()),
                )
              }
            />
          ),
        };
      }
      const says =
        said ??
        (drafting
          ? t("Draft requested")
          : request?.end === "same" && t("The new draft is the same"));
      return {
        ...(edit && { onEnter: edit }),
        ...(goOn && { goOn }),
        actions: (
          <>
            <TextActs
              at={at}
              rights={rights}
              busy={sender.busy}
              onEdit={edit}
              onDraft={port.draft && !drafting ? () => void draft(at) : undefined}
              onDecide={(outcome, why) => void decide(at, outcome, why)}
            />
            {says && (
              <span
                role="status"
                className="inline-flex items-center gap-1 text-xs text-muted-foreground [&_svg]:size-3"
              >
                {says}
              </span>
            )}
            {answers()}
          </>
        ),
      };
    },
  };
}

/** The edition at the place as the shared editor edits it. */
function editionOf({ ref, text, unit }: PlaceText) {
  const source = ref.edition
    ? runsEdition(unit.ref, unit.source.rev, unit.source.runs as Run[])
    : undefined;
  return runsEdition(ref, text.rev, text.runs as Run[], source?.codes);
}

function Outdated({ count }: { count: number }) {
  return (
    <>
      <Languages aria-hidden />
      {t(
        "{count, plural, one {# translation needs an update} other {# translations need an update}}",
        { count },
      )}
    </>
  );
}

/** Where the original is edited, for a text that is not edited here. */
export function ownerLine(owner: PassageOwner): string {
  if (owner.name) return t("Edited in {name}", { name: owner.name });
  switch (owner.kind) {
    case "repository":
      return t("Edited in the project's repository");
    case "connector":
      return t("Edited where a connector reads it");
    case "unread":
      return t("Can't tell right now where this block is edited. Reload the page to try again.");
  }
}

/** Who may change a text that is not open to everybody who may write it. */
function accessLine({ state, yours }: PassageAccess): string {
  switch (state) {
    case "restricted":
      return yours ? t("Restricted") : t("Restricted: a reviewer can change it");
    case "published":
      return yours ? t("Published") : t("Published: a project manager can change it");
  }
}

/** What the reader can do with the text at the place. */
function TextActs({
  at,
  rights,
  busy,
  onEdit,
  onDraft,
  onDecide,
}: {
  at: PlaceText;
  rights: TextRights;
  busy: boolean;
  onEdit?: () => void;
  onDraft?: () => void;
  onDecide: (outcome: "establish" | "reject", why?: Why) => void;
}) {
  const { waiting, rejected, stale } = at.text;
  const written = translated(at) && at.text.rev !== ABSENT_REVISION;
  const owner = translated(at) ? undefined : at.document.owner;
  const { access } = at.text;
  const kept = owner && !onEdit ? ownerLine(owner) : access && accessLine(access);
  const acts: DecisionAction[] = [];
  if (onEdit) {
    acts.push({
      id: "text-edit",
      label: !translated(at)
        ? rights.edit === "suggest"
          ? t("Suggest a change")
          : t("Edit")
        : written
          ? t("Edit")
          : t("Translate"),
      role: "other",
      startsChange: true,
      shortcut: "e",
      onAct: onEdit,
    });
  }
  if (onDraft && translated(at) && rights.draft && (!written || rejected || stale)) {
    acts.push({
      id: "text-draft",
      label: written ? t("Draft again") : t("Draft with AI"),
      role: "other",
      startsChange: true,
      shortcut: "d",
      onAct: onDraft,
    });
  }
  // One that waits for a new draft has been rejected.
  if (written && rights.decide && (waiting || !rejected)) {
    acts.push({
      id: "text-reject",
      label: t("Reject"),
      role: "refuse",
      shortcut: "r",
      asksWhy: true,
      onAct: (why) => onDecide("reject", why),
    });
  }
  // Approving an outdated translation says that it holds for the original as it is now.
  if (written && rights.decide && (waiting || rejected || stale)) {
    acts.push({
      id: "text-approve",
      label: t("Approve"),
      role: "confirm",
      shortcut: "a",
      onAct: () => onDecide("establish"),
    });
  }
  return (
    <>
      <DecisionActs actions={acts} busy={busy} size="xs" data-slot="text-acts" />
      {kept && (
        <span
          data-slot="text-kept"
          // The row starts where the padding of its buttons does.
          className="inline-flex items-center gap-1 pl-2 text-xs text-muted-foreground"
        >
          <Lock aria-hidden className="size-3" />
          {kept}
        </span>
      )}
    </>
  );
}

/** What the host said to a change, and what it asks. */
function Answers({
  sender,
  failure,
  locale = "",
  mine,
  onReapply = () => void sender.reapply(),
}: {
  sender: ChangeSender;
  failure?: Failure;
  locale?: string;
  /** The words as they are in the editor, which can have changed since they were sent. */
  mine?: string;
  onReapply?: () => void;
}) {
  const { stale, gated, busy } = sender;
  const root = useRef<HTMLDivElement>(null);
  const asks = !!stale || !!gated || !!failure;
  useEffect(() => {
    if (asks) root.current?.scrollIntoView?.({ block: "nearest" });
  }, [asks]);
  if (!asks) return null;
  const { context } = stale ?? gated ?? {};
  const language = formatLocale(locale).name;
  return (
    <div ref={root} className="basis-full space-y-2">
      {failure && <ErrorNotice {...failure} />}
      {stale && (
        <StalePrompt
          current={stale.current}
          original={stale.original}
          codes={context?.codes}
          locale={locale}
          {...(context && {
            translation: {
              action: context.action,
              language,
              mine: mine ?? context.mine,
              mineStructures: context.mineStructures,
            },
          })}
          busy={busy}
          onReapply={onReapply}
          onDiscard={() => void sender.discard()}
        />
      )}
      {gated && (
        <GatePrompt
          findings={gated.findings}
          locale={locale}
          {...(context && { translation: { language, mine: mine ?? context.mine } })}
          busy={busy}
          onOverride={() => void sender.override()}
          onDismiss={sender.clear}
        />
      )}
    </div>
  );
}

/** The text at the place while the reader writes it. */
function TextEditor({
  handleRef,
  writing: { at, how },
  changedSince,
  languages,
  held,
  busy,
  onChanged,
  onSave,
  onNext,
  onCancel,
  answers,
}: {
  handleRef: Ref<EditionEditorHandle>;
  writing: Writing;
  /** Somebody has changed the text since the reader opened it. */
  changedSince: boolean;
  languages?: number;
  held: number;
  busy: boolean;
  onChanged: (edits: EditionEdit[]) => void;
  onSave: (edits: EditionEdit[]) => Promise<void>;
  /** Saves what is written, and goes on to write the text after this one. */
  onNext?: (edits: EditionEdit[]) => Promise<void>;
  onCancel: () => void;
  /** What was said to the words, for the ones that stand in the editor. */
  answers: (edits: EditionEdit[]) => ReactNode;
}) {
  const [content] = useState(() => editionOf(at));
  const [reference] = useState(() =>
    translated(at)
      ? runsEdition(at.unit.ref, at.unit.source.rev, at.unit.source.runs as Run[])
      : undefined,
  );
  const [edits, setEdits] = useState<EditionEdit[]>([]);
  const [sending, setSending] = useState(false);
  const changed = edits.length > 0;
  const change = (next: EditionEdit[]) => {
    if (sameEdits(next, edits)) return;
    setEdits(next);
    onChanged(next);
  };
  const send = async (how: (edits: EditionEdit[]) => Promise<void>) => {
    if (sending) return;
    setSending(true);
    try {
      await how(edits);
    } finally {
      setSending(false);
    }
  };
  const save = () => (changed ? send(onSave) : undefined);
  const goOn = () => (onNext ? send(onNext) : save());
  // The reader can have scrolled on, to what asked the page to go elsewhere.
  const says = useRef<HTMLSpanElement>(null);
  useEffect(() => {
    if (held > 0) says.current?.scrollIntoView?.({ block: "center" });
  }, [held]);
  const waits = busy || sending;
  // The words that were sent are the ones that are saved, so nothing is typed
  // while they are on their way.
  const typing = useRef<HTMLElement | null>(null);
  useEffect(() => {
    if (!waits && document.activeElement === document.body) {
      typing.current?.focus({ preventScroll: true });
    }
  }, [waits]);
  return (
    <div data-slot="text-editor" className="flex flex-col gap-2">
      <div
        inert={waits}
        onFocus={(e) => (typing.current = e.target)}
        // The field takes any other Enter.
        onKeyDownCapture={(e) => {
          if (e.key !== "Enter" || !(e.metaKey || e.ctrlKey)) return;
          e.preventDefault();
          e.stopPropagation();
          if (isSubmitKey(e)) void goOn();
        }}
      >
        <EditionEditor
          handleRef={handleRef}
          content={content}
          locale={at.locale}
          reference={reference}
          onChange={change}
          onSubmit={() => void save()}
          onCancel={onCancel}
          autoFocus
          compact
        />
      </div>
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
        <Button
          size="xs"
          data-slot="text-save"
          disabled={!changed || waits}
          onClick={() => void save()}
        >
          {how === "suggest" ? t("Send suggestion") : t("Save")}
        </Button>
        {onNext && (
          <Button
            size="xs"
            variant="outline"
            data-slot="text-next"
            aria-keyshortcuts="Meta+Enter Control+Enter"
            disabled={waits}
            onClick={() => void goOn()}
          >
            {t("Save and next")}
          </Button>
        )}
        <Button
          size="xs"
          variant="ghost"
          data-slot="text-cancel"
          disabled={waits}
          onClick={onCancel}
        >
          {t("Cancel")}
        </Button>
        <span ref={says} role="status" className="text-xs text-muted-foreground">
          {held > 0 && changed
            ? t("Save or cancel first")
            : changedSince
              ? t("This block changed after you opened it. Save shows you the new text.")
              : how === "write" && !translated(at) && languages && changed
                ? t(
                    "{count, plural, one {# language is translated from this block} other {# languages are translated from this block}}",
                    { count: languages },
                  )
                : null}
        </span>
      </div>
      {answers(edits)}
    </div>
  );
}

/** Whether a proposal, which is one text, can hold another wording of a text. */
export function canSuggest({ unit }: PlaceText): boolean {
  return structuresOf(unit.source.runs as Run[]).length === 0;
}
