import { useEffect, useImperativeHandle, useMemo, useRef, useState, type Ref } from "react";
import {
  Button,
  InlineCodeEditor,
  PluralTargetEditor,
  codedToEditText,
  codedToRuns,
  editTextToCoded,
  runsToCoded,
  type InlineCodeEditorHandle,
  type SpanInfo,
} from "@neokapi/ui-primitives";
import type { CodeRead, PathStep, RunPath, StructureRead } from "@neokapi/contract-types";
import {
  isPlural,
  pluralCategoriesOf,
  pluralPivotsOfCodes,
  sourceEditions,
  type PluralForm,
  type PluralRunWrapper,
  type Run,
} from "@neokapi/kapi-format";
import { t } from "@neokapi/i18n-react/runtime";

import {
  placeholderTextRuns,
  pluralEdit,
  selectEdit,
  type EditionContent,
  type EditionEdit,
} from "../changes";
import { PlaceholderText } from "../views/PlaceholderText";

/** The order a person reads plural forms in. */
const FORM_ORDER: readonly PluralForm[] = ["zero", "one", "two", "few", "many", "other"];

type Codes = Readonly<Record<string, CodeRead>>;

export interface EditionEditorProps {
  /**
   * The edition as the change service read it. A source text offers every code
   * its `codes` list, those of another version of it included.
   */
  content: EditionContent;
  /** The language the edition is written in, for the editor's direction and its plural forms. */
  locale?: string;
  /**
   * The content a translation answers to (its source), whose codes the tag
   * palette offers and the validation bar holds the edit to, and whose
   * plurals decide how a translation is written. Absent for the source
   * itself, whose structure is not changed here.
   */
  reference?: { text: string; codes?: Codes; structures?: StructureRead[] };
  /**
   * Called with the edits against the content read: none when the editor
   * holds what it was given, the whole edition for flat content, one edit per
   * changed branch of a plural or select, and the whole edition as runs when
   * the person changed its structure.
   */
  onChange: (edits: EditionEdit[]) => void;
  /** Enter in a flat editor; the host saves. */
  onSubmit?: () => void;
  /** Escape in a flat editor; the host reverts. */
  onCancel?: () => void;
  /** Take focus on mount. A surface beside keyboard navigation passes false. */
  autoFocus?: boolean;
  /** Hide the tag palette and the inline preview. */
  compact?: boolean;
  /** Receives the editor's handle while it is mounted. */
  handleRef?: Ref<EditionEditorHandle>;
  "data-slot"?: string;
}

/** What a host may do to an open editor. */
export interface EditionEditorHandle {
  /**
   * Insert plain text at the person's cursor, in the field they last worked
   * in. Nothing is saved: the text becomes part of the edit.
   */
  insertText: (text: string) => void;
}

/** The plural or select that is a whole edition: the first structure, at the top. */
function wholeStructure(structures: StructureRead[] | undefined): StructureRead | undefined {
  const first = structures?.[0];
  return first && first.path.length === 1 ? first : undefined;
}

/** The plural that is a whole edition. */
function wholePlural(structures: StructureRead[] | undefined): StructureRead | undefined {
  const whole = wholeStructure(structures);
  return whole?.kind === "plural" ? whole : undefined;
}

/**
 * How the editor holds the edition. `as-read` edits what the read lists: flat
 * text, or each branch of its plurals and selects. `flat` is flat text the
 * person returned to. `draft` writes the whole edition as one plural or
 * select on `pivot`. A plural takes the language's own categories, a select
 * the source's cases, and `other` is seeded with `seed`.
 */
type Shape =
  | { kind: "as-read" }
  | { kind: "flat"; text: string }
  | {
      kind: "draft";
      structure: "plural" | "select";
      pivot: string;
      seed: string;
      cases?: string[];
    };

/** The shape an edition opens in. */
function openingShape(content: EditionContent, source: StructureRead | undefined): Shape {
  if ((content.structures ?? []).length > 0 || !source) return { kind: "as-read" };
  // The source is a plural or select and the translation is flat so far:
  // the editor writes it in branches.
  return source.kind === "select"
    ? {
        kind: "draft",
        structure: "select",
        pivot: source.pivot ?? "",
        seed: content.text,
        cases: Object.keys(source.branches),
      }
    : { kind: "draft", structure: "plural", pivot: source.pivot ?? "", seed: content.text };
}

/** Every code a read lists, as the spans a tag palette offers. */
function paletteSpans(codes: Codes): SpanInfo[] {
  let text = "";
  for (const [key, read] of Object.entries(codes)) {
    text += `<x id="${key}"/>`;
    if (read.kind === "paired") text += `<x id="/${key}"/>`;
  }
  return editTextToCoded(text, codes).spans;
}

/** The fields of an editor, and the one the person last worked in. */
function useFields(handleRef: Ref<EditionEditorHandle> | undefined) {
  const fields = useRef(new Map<string, InlineCodeEditorHandle>());
  const active = useRef<string | null>(null);
  useImperativeHandle(
    handleRef,
    () => ({
      insertText: (text: string) => {
        const key = active.current ?? fields.current.keys().next().value;
        if (key !== undefined) fields.current.get(key)?.insertText(text);
      },
    }),
    [],
  );
  return (key: string) => ({
    handleRef: (h: InlineCodeEditorHandle | null) => {
      if (h) fields.current.set(key, h);
      else fields.current.delete(key);
    },
    onFocusCapture: () => {
      active.current = key;
    },
  });
}

type Bind = ReturnType<typeof useFields>;

/**
 * The editor of one edition, over the change contract's read.
 *
 * Flat content is edited in the inline-code editor, each code a chip that
 * keeps its place, type and constraints. The text goes back in the read's own
 * placeholder form, so a kept code is the code the edition holds. A plural or
 * select is edited a branch at a time, each changed branch an edit addressed
 * by the path the read lists.
 *
 * A translation's structure follows its source. Under a plural source, a first
 * translation is written in its own language's plural categories, on the
 * source's pivot. Under a flat source, Make plural writes the translation as a
 * plural on a source placeholder, and Flatten back undoes that. A change of
 * structure is one edit: the whole edition as runs.
 *
 * The editor is uncontrolled: to start it over (a revert, a new revision), a
 * host gives it a new key.
 */
export function EditionEditor({
  content,
  locale,
  reference,
  onChange,
  onSubmit,
  onCancel,
  autoFocus = false,
  compact,
  handleRef,
  "data-slot": dataSlot,
}: EditionEditorProps) {
  const [shape, setShape] = useState<Shape>(() =>
    openingShape(content, wholeStructure(reference?.structures)),
  );
  const bind = useFields(handleRef);
  const currentFlat = useRef<string | null>(null);
  const codes = useMemo(
    () => ({ ...reference?.codes, ...content.codes }),
    [reference?.codes, content.codes],
  );
  // A translation of a flat source may be made plural on one of the source's
  // placeholders.
  const flatSource = !!reference && (reference.structures ?? []).length === 0;
  const pivots = useMemo(
    () => (flatSource ? pluralPivotsOfCodes(reference?.codes ?? {}) : []),
    [flatSource, reference?.codes],
  );
  const readPlural = wholePlural(content.structures);
  // A field reports its content after it mounts, and may do so after the
  // person changed the shape it was part of; only the shape on screen speaks.
  const shown = useRef(shape);
  shown.current = shape;
  const current =
    (of: Shape) =>
    (edits: EditionEdit[]): void => {
      if (shown.current === of) onChange(edits);
    };

  // Flat text over a plural the edition holds replaces the whole structure,
  // which only runs may do.
  const flatEdit = (text: string): EditionEdit =>
    readPlural ? { runs: placeholderTextRuns(text, codes) } : { text };
  const flatten = (text: string) => {
    currentFlat.current = text;
    setShape({ kind: "flat", text });
    // Back to what was read is no change; anything else is the whole edition.
    onChange(!readPlural && text === content.text ? [] : [flatEdit(text)]);
  };

  if (shape.kind === "draft") {
    return (
      <StructureDraft
        structure={shape.structure}
        cases={shape.cases}
        answers={
          wholeStructure(reference?.structures)?.branches ??
          (reference ? { other: reference.text } : undefined)
        }
        pivot={shape.pivot}
        seed={shape.seed}
        locale={locale}
        codes={codes}
        bind={bind}
        onChange={current(shape)}
        // Only a plural made over a flat source is undone.
        onFlatten={flatSource ? flatten : undefined}
        dataSlot={dataSlot}
      />
    );
  }

  const structures = content.structures ?? [];
  if (shape.kind === "as-read" && structures.length > 0) {
    return (
      <div className="space-y-3" data-slot={dataSlot} data-edition-editor="branches">
        {readPlural && flatSource && (
          <StructureHeader
            pivot={readPlural.pivot ?? ""}
            onFlatten={() => flatten(readPlural.branches.other ?? "")}
          />
        )}
        <BranchEditors
          content={content}
          structures={structures}
          bind={bind}
          onChange={current(shape)}
        />
      </div>
    );
  }

  const text = shape.kind === "flat" ? shape.text : content.text;
  return (
    <div className="space-y-2">
      {pivots.length > 0 && (
        <MakePlural
          pivots={pivots}
          onMake={(pivot) =>
            setShape({
              kind: "draft",
              structure: "plural",
              pivot,
              seed: currentFlat.current ?? text,
            })
          }
        />
      )}
      <FlatEditor
        key={shape.kind === "flat" ? `flat:${shape.text}` : "read"}
        text={text}
        codes={codes}
        locale={locale}
        reference={reference}
        bind={bind}
        onText={(next) => {
          currentFlat.current = next;
          current(shape)(!readPlural && next === content.text ? [] : [flatEdit(next)]);
        }}
        onSubmit={onSubmit}
        onCancel={onCancel}
        autoFocus={autoFocus}
        compact={compact}
        dataSlot={dataSlot}
      />
    </div>
  );
}

/** Make plural: the argument to write the translation's plural on, and the action. */
function MakePlural({ pivots, onMake }: { pivots: string[]; onMake: (pivot: string) => void }) {
  const [pivot, setPivot] = useState(pivots[0]);
  return (
    <div className="flex items-center gap-2 text-xs" data-testid="mode-header-flat">
      <span className="text-muted-foreground">{t("Pivot:")}</span>
      <select
        className="h-7 rounded-md border bg-background px-2 font-mono text-xs"
        value={pivot}
        onChange={(e) => setPivot(e.target.value)}
        aria-label={t("Plural pivot variable")}
      >
        {pivots.map((p) => (
          <option key={p} value={p}>
            {p}
          </option>
        ))}
      </select>
      <Button
        type="button"
        variant="outline"
        size="xs"
        onClick={() => onMake(pivot)}
        data-testid="upgrade-to-plural"
      >
        {t("Make plural…")}
      </Button>
    </div>
  );
}

/** The pivot of a plural, and Flatten back where the plural may be undone. */
function StructureHeader({
  structure = "plural",
  pivot,
  onFlatten,
}: {
  structure?: "plural" | "select";
  pivot: string;
  onFlatten?: () => void;
}) {
  return (
    <div className="flex items-center gap-3 text-xs" data-testid="mode-header-plural">
      <span className="text-muted-foreground">
        {structure === "select" ? t("Cases of") : t("Plural pivot:")}{" "}
        <span className="font-mono">{pivot}</span>
      </span>
      <div className="flex-1" />
      {onFlatten && (
        <Button
          type="button"
          variant="ghost"
          size="xs"
          onClick={onFlatten}
          aria-label={t("Collapse plural target to flat text")}
          data-testid="flatten-plural"
        >
          {t("Flatten back")}
        </Button>
      )}
    </div>
  );
}

/**
 * The whole edition written as one plural in the language's own categories,
 * `other` seeded with what the translation said. Each change is the whole
 * edition as runs.
 */
function StructureDraft({
  structure,
  cases,
  answers,
  pivot,
  seed,
  locale,
  codes,
  bind,
  onChange,
  onFlatten,
  dataSlot,
}: {
  structure: "plural" | "select";
  cases?: string[];
  /** What the source says in each branch, which that branch is held to. */
  answers?: Record<string, string>;
  pivot: string;
  seed: string;
  locale?: string;
  codes: Codes;
  bind: Bind;
  onChange: (edits: EditionEdit[]) => void;
  onFlatten?: (text: string) => void;
  dataSlot?: string;
}) {
  const forms = useMemo<string[]>(
    () =>
      structure === "select"
        ? [...(cases ?? [])].sort((a, b) => Number(a === "other") - Number(b === "other"))
        : pluralCategoriesOf(locale),
    [structure, cases, locale],
  );
  const texts = useRef<Record<string, string>>(seed ? { other: seed } : {});
  // A branch is held to the codes the source's branch of the same name holds,
  // or its `other`: a form the source does not write answers to that.
  const palettes = useMemo(() => {
    const out: Record<string, SpanInfo[]> = {};
    for (const form of forms) {
      const answer = answers?.[form] ?? answers?.other;
      out[form] = answer !== undefined ? editTextToCoded(answer, codes).spans : paletteSpans(codes);
    }
    return out;
  }, [forms, answers, codes]);
  // A plural made over a flat translation is a change from the moment it is
  // made; a first translation is one once something is written in it.
  const made = !!onFlatten;
  const emit = () => {
    const written = Object.values(texts.current).some((v) => v);
    const edit =
      structure === "select"
        ? selectEdit(pivot, texts.current, codes)
        : pluralEdit(pivot, texts.current, codes);
    onChange(written || made ? [edit] : []);
  };
  useEffect(() => {
    if (made) emit();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  return (
    <div className="space-y-2" data-slot={dataSlot} data-edition-editor={structure}>
      <StructureHeader
        structure={structure}
        pivot={pivot}
        onFlatten={onFlatten ? () => onFlatten(texts.current.other ?? "") : undefined}
      />
      {forms.map((form) => (
        <BranchField
          key={form}
          name={form}
          text={texts.current[form] ?? ""}
          codes={codes}
          palette={palettes[form]}
          locale={locale}
          bind={bind}
          slot={
            structure === "select" ? "edition-editor-select-case" : "edition-editor-plural-form"
          }
          onText={(next) => {
            texts.current = { ...texts.current, [form]: next };
            emit();
          }}
        />
      ))}
    </div>
  );
}

/** One branch in the inline-code editor, labelled with its form or case. */
function BranchField({
  name,
  text,
  codes,
  palette,
  locale,
  bind,
  slot,
  onText,
}: {
  name: string;
  text: string;
  codes: Codes;
  palette: SpanInfo[];
  locale?: string;
  bind: Bind;
  slot: string;
  onText: (text: string) => void;
}) {
  const [initial] = useState(() => editTextToCoded(text, codes));
  const { handleRef, onFocusCapture } = bind(`${slot}:${name}`);
  return (
    <div className="flex gap-3" data-slot={slot} data-form={name} onFocusCapture={onFocusCapture}>
      <span className="mt-2 w-16 shrink-0 text-right text-xs text-muted-foreground" translate="no">
        {name}
      </span>
      <div
        className="min-w-0 flex-1 rounded-md text-sm"
        style={{ ["--bg-tertiary" as string]: "var(--background)" }}
      >
        <InlineCodeEditor
          initialCodedText={initial.codedText}
          initialSpans={initial.spans}
          sourceSpans={palette}
          onChange={(codedText, spans) => onText(codedToEditText(codedText, spans))}
          onSave={() => {}}
          onCancel={() => {}}
          compact
          locale={locale}
          handleRef={handleRef}
          autoFocus={false}
        />
      </div>
    </div>
  );
}

function FlatEditor({
  text,
  codes,
  locale,
  reference,
  bind,
  onText,
  onSubmit,
  onCancel,
  autoFocus,
  compact,
  dataSlot,
}: {
  text: string;
  codes: Codes;
  locale?: string;
  reference?: EditionEditorProps["reference"];
  bind: Bind;
  onText: (text: string) => void;
  onSubmit?: () => void;
  onCancel?: () => void;
  autoFocus?: boolean;
  compact?: boolean;
  dataSlot?: string;
}) {
  const initial = useMemo(() => editTextToCoded(text, codes), [text, codes]);
  const referenceSpans = useMemo(
    () =>
      reference ? editTextToCoded(reference.text, reference.codes ?? {}).spans : initial.spans,
    [reference, initial.spans],
  );
  const offeredSpans = useMemo(() => {
    if (reference) return undefined;
    const held = new Set(initial.spans.map((s) => `${s.span_type}:${s.id}`));
    const others = paletteSpans(codes).filter((s) => !held.has(`${s.span_type}:${s.id}`));
    return [...initial.spans, ...others];
  }, [reference, initial.spans, codes]);
  const { handleRef, onFocusCapture } = bind("flat");
  return (
    // The editor draws its field from the theme the platform defines; here it
    // takes the host's own surface.
    <div
      data-slot={dataSlot}
      data-edition-editor="flat"
      style={{ ["--bg-tertiary" as string]: "var(--background)" }}
      className="rounded-md text-sm"
      onFocusCapture={onFocusCapture}
    >
      <InlineCodeEditor
        initialCodedText={initial.codedText}
        initialSpans={initial.spans}
        sourceSpans={referenceSpans}
        offeredSpans={offeredSpans}
        onChange={(codedText, spans) => onText(codedToEditText(codedText, spans))}
        onSave={() => onSubmit?.()}
        onCancel={() => onCancel?.()}
        compact={compact}
        locale={locale}
        handleRef={handleRef}
        autoFocus={autoFocus}
      />
    </div>
  );
}

/** A branch of a plural or select: the path to it, and its text as read. */
interface Branch {
  path: RunPath;
  text: string;
}

function pathTo(structure: StructureRead, branch: string): RunPath {
  const step: PathStep =
    structure.kind === "select" ? { select: branch } : { plural: branch as PluralForm };
  return [...structure.path, step];
}

/** Runs for one branch, through the coded-text bridge, so the plural editor reads its codes. */
function branchRuns(text: string, codes: Codes): Run[] {
  const { codedText, spans } = editTextToCoded(text, codes);
  return codedToRuns(codedText, spans);
}

/**
 * One plural form in the inline-code editor: each code a chip that keeps its
 * id, as the flat editor keeps it, and the form's new runs back through the
 * coded-text bridge. The editor holds what it was first given.
 */
function PluralFormEditor({
  form,
  field,
  runs,
  bind,
  onEdit,
}: {
  form: PluralForm;
  /** The form's field among the editor's fields, unique across nested structures. */
  field: string;
  runs: readonly Run[];
  bind: Bind;
  onEdit: (runs: Run[]) => void;
}) {
  const [initial] = useState(() => runsToCoded(runs));
  const { handleRef, onFocusCapture } = bind(field);
  return (
    <div
      data-slot="edition-editor-plural-form"
      data-form={form}
      style={{ ["--bg-tertiary" as string]: "var(--background)" }}
      className="rounded-md text-sm"
      onFocusCapture={onFocusCapture}
    >
      <InlineCodeEditor
        initialCodedText={initial.codedText}
        initialSpans={initial.spans}
        sourceSpans={initial.spans}
        onChange={(codedText, spans) => onEdit(codedToRuns(codedText, spans))}
        onSave={() => {}}
        onCancel={() => {}}
        compact
        handleRef={handleRef}
        autoFocus={false}
      />
    </div>
  );
}

function BranchEditors({
  content,
  structures,
  bind,
  onChange,
}: {
  content: EditionContent;
  structures: StructureRead[];
  bind: Bind;
  onChange: (edits: EditionEdit[]) => void;
}) {
  // What each branch says now, by path, against what the read said.
  const original = useMemo(() => {
    const out = new Map<string, Branch>();
    for (const s of structures) {
      for (const [name, text] of Object.entries(s.branches)) {
        const path = pathTo(s, name);
        out.set(JSON.stringify(path), { path, text });
      }
    }
    return out;
  }, [structures]);
  // A branch that holds a plural or select of its own is edited through that
  // structure's branches, listed after it: the change service refuses text
  // that would flatten it.
  const holders = useMemo(
    () =>
      new Set(
        structures.filter((s) => s.path.length > 1).map((s) => JSON.stringify(s.path.slice(0, -1))),
      ),
    [structures],
  );
  const held = (s: StructureRead) => (name: string) => holders.has(JSON.stringify(pathTo(s, name)));
  const current = useRef(new Map<string, string>());

  const emit = () => {
    const edits: EditionEdit[] = [];
    for (const [key, text] of current.current) {
      const was = original.get(key);
      if (was && was.text !== text) edits.push({ path: was.path, text });
    }
    onChange(edits);
  };
  const set = (path: RunPath, text: string) => {
    current.current.set(JSON.stringify(path), text);
    emit();
  };

  return (
    <>
      {structures.map((s, i) =>
        s.kind === "plural" ? (
          <PluralBranches
            key={i}
            structure={s}
            codes={content.codes ?? {}}
            bind={bind}
            held={held(s)}
            onBranch={(form, text) => set(pathTo(s, form), text)}
          />
        ) : (
          <SelectBranches
            key={i}
            structure={s}
            codes={content.codes ?? {}}
            bind={bind}
            held={held(s)}
            onBranch={(name, text) => set(pathTo(s, name), text)}
          />
        ),
      )}
    </>
  );
}

function PluralBranches({
  structure,
  codes,
  bind,
  held,
  onBranch,
}: {
  structure: StructureRead;
  codes: Codes;
  bind: Bind;
  held: (form: string) => boolean;
  onBranch: (form: PluralForm, text: string) => void;
}) {
  const forms = useMemo(
    () => FORM_ORDER.filter((f) => f in structure.branches),
    [structure.branches],
  );
  const [target, setTarget] = useState<Run[]>(() => {
    const byForm: Partial<Record<PluralForm, Run[]>> = {};
    for (const f of forms) byForm[f] = branchRuns(structure.branches[f], codes);
    return [{ plural: { pivot: structure.pivot ?? "", forms: byForm } }];
  });
  // Every code a branch holds, so a token typed in any form resolves to it.
  const block = useMemo(
    () => ({
      editions: sourceEditions(forms.flatMap((f) => branchRuns(structure.branches[f], codes))),
      placeholders: [],
    }),
    [forms, structure.branches, codes],
  );

  return (
    <div className="space-y-1" data-slot="edition-editor-plural">
      <p className="text-[11px] text-muted-foreground">
        {structure.pivot
          ? t("Plural forms of {pivot}", { pivot: structure.pivot })
          : t("Plural forms")}
      </p>
      <PluralTargetEditor
        block={block}
        target={target}
        forms={forms}
        fixedStructure
        renderForm={(form, runs, onEdit) =>
          held(form) ? (
            <HeldBranch
              text={structure.branches[form]}
              codes={codes}
              slot="edition-editor-plural-form"
              name={form}
            />
          ) : (
            <PluralFormEditor
              form={form}
              field={`${JSON.stringify(structure.path)}:${form}`}
              runs={runs}
              bind={bind}
              onEdit={onEdit}
            />
          )
        }
        onChange={(next) => {
          setTarget(next);
          // The structure is fixed, so the editor hands back the plural it was
          // given with its forms edited.
          if (!isPlural(next)) return;
          const plural = (next[0] as PluralRunWrapper).plural;
          for (const f of forms) {
            if (held(f)) continue;
            const runs = plural.forms[f] ?? [];
            const coded = runsToCoded(runs);
            onBranch(f, codedToEditText(coded.codedText, coded.spans));
          }
        }}
      />
    </div>
  );
}

/**
 * A branch that holds a plural or select of its own, shown as it reads: its
 * words are edited in that structure's branches, which follow.
 */
function HeldBranch({
  text,
  codes,
  slot,
  name,
}: {
  text: string;
  codes: Codes;
  slot: string;
  name: string;
}) {
  return (
    <div className="min-w-0 flex-1 space-y-0.5" data-slot={slot} data-form={name} data-held="">
      <PlaceholderText text={text} codes={codes} className="text-sm text-muted-foreground" />
      <p className="text-[11px] text-muted-foreground">{t("Edit its forms below.")}</p>
    </div>
  );
}

function SelectBranches({
  structure,
  codes,
  bind,
  held,
  onBranch,
}: {
  structure: StructureRead;
  codes: Codes;
  bind: Bind;
  held: (name: string) => boolean;
  onBranch: (name: string, text: string) => void;
}) {
  const names = useMemo(() => Object.keys(structure.branches).sort(), [structure.branches]);
  return (
    <div className="space-y-2" data-slot="edition-editor-select">
      <p className="text-[11px] text-muted-foreground">
        {structure.pivot ? t("Cases of {pivot}", { pivot: structure.pivot }) : t("Cases")}
      </p>
      {names.map((name) => {
        if (held(name)) {
          return (
            <div key={name} className="flex gap-3">
              <span
                className="mt-0.5 w-20 shrink-0 text-right text-xs text-muted-foreground"
                translate="no"
              >
                {name}
              </span>
              <HeldBranch
                text={structure.branches[name]}
                codes={codes}
                slot="edition-editor-select-case"
                name={name}
              />
            </div>
          );
        }
        const { codedText, spans } = editTextToCoded(structure.branches[name], codes);
        const { handleRef, onFocusCapture } = bind(`${JSON.stringify(structure.path)}:${name}`);
        return (
          <label key={name} className="flex gap-3" onFocusCapture={onFocusCapture}>
            <span
              className="mt-2 w-20 shrink-0 text-right text-xs text-muted-foreground"
              translate="no"
            >
              {name}
            </span>
            <div className="min-w-0 flex-1">
              <InlineCodeEditor
                initialCodedText={codedText}
                initialSpans={spans}
                sourceSpans={spans}
                onChange={(next, nextSpans) => onBranch(name, codedToEditText(next, nextSpans))}
                onSave={() => {}}
                onCancel={() => {}}
                compact
                handleRef={handleRef}
                autoFocus={false}
              />
            </div>
          </label>
        );
      })}
    </div>
  );
}
