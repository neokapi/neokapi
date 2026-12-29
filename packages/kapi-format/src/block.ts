/**
 * @neokapi/kapi-format — canonical extraction/translation-unit schema.
 *
 * Defines the in-memory shape of translatable content shared between
 * @neokapi/i18n-react (TS), neokapi (Go), and CAT-tool adapters. Field
 * names match what the Go port in neokapi's core/model/ will use
 * so codegen / hand-port is mechanical.
 *
 * The hierarchy is:
 *
 *   Block  →  Run[]
 *
 *   - Block is the unit of translation tracking. Extractors produce
 *     Blocks; mergers consume them; content memory, status, targets, and
 *     annotations are all keyed per Block (per locale where
 *     applicable).
 *
 *   - A Run is one element of a Block's flat inline content
 *     sequence. A discriminated union: a text chunk, a placeholder,
 *     an opening or closing paired code, a reference to a subblock,
 *     or a structured plural / select node. The sequence is
 *     otherwise flat — paired codes (pcOpen / pcClose) use matching
 *     `id`s to identify themselves, and validators enforce
 *     well-formed nesting within the same scope.
 *
 *   - Plural and select constructs are represented as `plural` /
 *     `select` runs whose sub-content is itself `Run[]`. This is
 *     the only place the run sequence is recursive, and it only
 *     appears in Blocks that actually contain a plural or select.
 *     Simple blocks have perfectly flat `Run[]` with no recursion.
 *
 * THE RULE: neokapi-i18n extracts Blocks. kapi / neokapi stores,
 * processes, and renders them. Runs are the wire-level content
 * representation; internal processing is free to materialize a
 * coded-string form with PUA markers on demand for hot-path text
 * operations, but that form never leaves the hot path.
 */

// ─── Runs — the inline content primitive ──────────────────────────

/**
 * A Run is one element in a Block's content sequence. Discriminated
 * union keyed by the present field.
 */
export type Run =
  | TextRun
  | PlaceholderRun
  | PcOpenRun
  | PcCloseRun
  | SubRun
  | PluralRunWrapper
  | SelectRunWrapper;

/** A text chunk. Plain string, no markup. */
export interface TextRun {
  text: string;
  /**
   * Marks text that reads as prose but is not: the contents of a code span, a
   * <kbd>, a <samp>. Written only when set, so a run without it serializes as
   * it always did. Anything that rebuilds a text run has to carry it across —
   * dropping it turns a command into something a reader cannot type.
   */
  noTranslate?: boolean;
}

/**
 * A self-closing placeholder: a variable, a conditional JSX
 * expression, a <br/>, a redaction, an icon, etc. The `data` field
 * carries the authoritative source slice for round-trip.
 */
export interface PlaceholderRun {
  ph: {
    /** Stable within the containing runs scope. */
    id: string;
    /** Vocabulary key, e.g. "jsx:var", "jsx:node", "html:br". */
    type: string;
    /** Fine-grained discriminator ("string" | "number" | tag name | …). */
    subType?: string;
    /** Original source slice (`{count}`, `<br/>`, etc.). Preserved verbatim. */
    data: string;
    /**
     * Stable, human-friendly identifier used by tools, LLM prompts,
     * and CAT-tool chips. For variables, the variable name; for
     * elements, the tag name.
     */
    equiv: string;
    /** Display label for chips. 1-3 chars usually. Falls back to `equiv`. */
    disp?: string;
    /**
     * Format-neutral attributes for link/image runs (href/src/alt/title),
     * so a writer for a different format can re-synthesize the construct
     * without parsing the source format's literal `data`.
     */
    attrs?: Record<string, string>;
    /** Constraint flags. Populated from vocabulary; can be overridden. */
    constraints?: RunConstraints;
  };
}

/**
 * The opening half of a paired code (an inline element that wraps
 * some content). The matching `PcCloseRun` uses the same `id`.
 */
export interface PcOpenRun {
  pcOpen: {
    id: string;
    type: string;
    subType?: string;
    /** The raw opening source ("<span className=\"muted\">"). */
    data: string;
    equiv: string;
    disp?: string;
    /**
     * Format-neutral attributes for link/image runs (href/src/alt/title),
     * so a writer for a different format can re-synthesize the construct
     * without parsing the source format's literal `data`.
     */
    attrs?: Record<string, string>;
    constraints?: RunConstraints;
  };
}

/**
 * The closing half of a paired code. Shares `id` with its PcOpen
 * inside the same runs scope, and repeats `type` / `subType` /
 * `equiv` for locality so renderers can render a single PcClose
 * without walking back for its partner.
 */
export interface PcCloseRun {
  pcClose: {
    id: string;
    type: string;
    subType?: string;
    /** The raw closing source ("</span>"). */
    data: string;
    equiv?: string;
  };
}

/**
 * A reference to a subblock. Used for sub-filter output: when an
 * outer format (HTML, YAML, etc.) extracts a field whose value is
 * itself a mini-document in another format (HTML inside a YAML
 * field, for example), the subfilter produces a separate Block and
 * the outer Block contains a SubRun pointing at it by id.
 */
export interface SubRun {
  sub: {
    /** Stable within the containing runs scope. */
    id: string;
    /** The id of the referenced subblock. */
    ref: string;
    /** Human-friendly label for the reference. */
    equiv: string;
  };
}

/**
 * A structured plural construct. The outer wrapper is one Run in
 * the enclosing sequence; its `forms` map contains a Run[] per
 * plural form, each with its own ID scope for paired codes.
 *
 * Inline markup (pcOpen / pcClose) inside plural forms is a
 * first-class typed run, not text. Inline variable references
 * (ph) inside plural forms work the same way. The pivot variable
 * that drives plural selection is named in `pivot` and is declared
 * in the Block's `placeholders` array with kind `'icu-pivot'`.
 */
export interface PluralRunWrapper {
  plural: PluralRun;
}

export interface PluralRun {
  /** Variable name driving plural selection. Must also appear in Block.placeholders with kind 'icu-pivot'. */
  pivot: string;
  /**
   * Map from plural form to that form's runs. Not every form
   * needs to be present; consumers that encounter a form not in
   * the map fall back to 'other' (ICU convention).
   */
  forms: Partial<Record<PluralForm, Run[]>>;
}

/**
 * A structured select construct. Symmetric to `PluralRunWrapper`
 * but keyed by arbitrary string values (typically a discrete
 * categorical variable like gender, status, role) instead of the
 * fixed plural-form enum.
 */
export interface SelectRunWrapper {
  select: SelectRun;
}

export interface SelectRun {
  /** Variable name driving case selection. */
  pivot: string;
  /**
   * Map from select value to that case's runs. Convention: include
   * an 'other' key as the fallback for values not otherwise
   * matched, matching ICU MessageFormat semantics.
   */
  cases: Record<string, Run[]>;
}

export type PluralForm = "zero" | "one" | "two" | "few" | "many" | "other";

export interface RunConstraints {
  /**
   * May a target drop this run? False for required variables —
   * validators reject targets that omit them. True for optional
   * conditional nodes where some languages legitimately don't
   * render the element.
   */
  deletable: boolean;
  /**
   * May a target duplicate this run? True for variables that some
   * languages repeat (formal/informal pronouns referring to the
   * same entity, for instance).
   */
  cloneable: boolean;
  /** May a target reorder this run relative to its siblings? */
  reorderable: boolean;
}

// ─── Block — the translatable unit and tracking primitive ─────────

/**
 * An edition key in its text form: a BCP-47 language, optionally with a tone
 * and a channel (`"fr"`, `"fr;tone=formal"`, `"en;channel=short"`). The empty
 * key, {@link SourceEdition}, names the edition a block was read in.
 *
 * Mirrors the text form of Go `core/model.EditionKey`.
 */
export type EditionKey = string;

/**
 * The key a block files the edition it was read in under: the empty edition
 * key. Its language is the file's `project.sourceLocale`.
 *
 * Mirrors Go `core/kbf.SourceEdition`.
 */
export const SourceEdition = "" as const;

/**
 * One edition of a block: its runs, where it stands on its status ladder, how
 * it was produced, and the edition it was made from.
 *
 * Mirrors Go `core/kbf.Edition`.
 */
export interface Edition {
  /** The edition's content as a flat sequence of Runs. Plurals and select groups live inside the sequence as nested runs. */
  runs: Run[];
  /**
   * Lifecycle state: `written` or `established` for a source, `draft`,
   * `translated` or `established` for a translation. Absent while none is
   * recorded.
   */
  status?: string;
  /** How the content was produced and under what context. Absent while it records nothing. */
  origin?: Origin;
  /** The producer's quality score for a derived edition. Absent while zero; the source carries none. */
  score?: number;
  /** The edition this one was made from, and that edition's revision when it was. Absent for an authored edition. */
  derived?: Derivation;
}

/**
 * Where a derived edition came from: the key of the edition it was made from
 * ({@link SourceEdition} for the source) and that edition's revision at the
 * time.
 *
 * Mirrors Go `core/kbf.Derivation`.
 */
export interface Derivation {
  from: EditionKey;
  rev: string;
}

/**
 * How an edition was produced, and what governed it. Every field is optional
 * and absent while empty; the two last are spelled as Go's JSON tags spell them.
 *
 * Mirrors Go `core/model.Origin`.
 */
export interface Origin {
  /** human | agent | memory | mt | ai | ocr | asr | llm-refined */
  kind?: string;
  engine?: string;
  tool?: string;
  reference?: string;
  /** RFC 3339. */
  timestamp?: string;
  confidence?: number;
  profile?: string;
  profile_version?: string;
  context_fingerprint?: string;
  /** Translate prompt contract an AI target was made under; absent for other kinds. */
  prompt_contract?: number;
  /**
   * Language the voice profile was resolved for when the target was made.
   * Absent for a target made without a profile, or without the profile's
   * adjustments for the language.
   */
  voice_locale?: string;
}

/**
 * A Block is the unit of translation tracking. Typically a JSX
 * element (<h2>, <button>, <p>), an HTML paragraph, a Markdown
 * heading, or one attribute value (alt, placeholder). Extractors
 * produce Blocks; content memory, status, editions, merge, and annotations are
 * all keyed on the Block.
 */
export interface Block {
  id: string;
  /** Content hash over source runs — drives matching across re-extractions. */
  hash: string;
  translatable: boolean;
  /** Coarse classification; drives preview layout decisions. */
  type: BlockType;

  /**
   * The block's content as peer editions, each under its {@link EditionKey}:
   * the edition the block was read in under {@link SourceEdition}, every
   * translation and every tone or channel edition under its own key. Read
   * them through {@link sourceRuns} and {@link editionRuns}.
   */
  editions: Record<EditionKey, Edition>;

  /**
   * A translation a reader filed under no language, such as an xcstrings
   * localization keyed by the empty string. The empty key names the source,
   * so it is carried apart. Absent when there is none.
   */
  unlabelled?: Edition;

  /**
   * Placeholders referenced anywhere in the Block's runs — including
   * inside plural / select forms. Enumerated here so validators and
   * CAT tools can examine them without walking the run tree, and so
   * metadata that doesn't fit on a Run (jsType, sourceExpr,
   * optional, icu-pivot kind) has a place to live.
   */
  placeholders: Placeholder[];

  /** Translator-facing context: file, component, element, etc. */
  properties: BlockProperties;

  /** Optional preview hints for Level-2 / Level-3 renders. */
  preview?: BlockPreviewHints;
}

/**
 * A block as schema 1.0 wrote it: source runs beside targets keyed by
 * locale and a provenance record per target. {@link parseFile} and
 * {@link upgradeBlock} read it as the editions it describes.
 */
export interface BlockV1 extends Omit<Block, "editions" | "unlabelled"> {
  source: Run[];
  targets?: Record<LocaleID, Run[]>;
  targetOrigins?: Record<LocaleID, Origin>;
}

export type BlockType = "jsx:element" | "jsx:attribute" | "js:t";

export type LocaleID = string; // BCP-47 tag, e.g. "de", "ja-JP", "qps"

export interface BlockProperties {
  file: string;
  line: number;
  component: string;
  jsxPath: string;
  element: string;
  locNote?: string;
  /**
   * The slot kind the element states for its text (`data-i18n-kind`), such
   * as `button` or `label`. kapi reads it as the format's kind for the block.
   */
  kind?: string;
  /**
   * The exact character limit the element states for its text
   * (`data-i18n-max-chars`). kapi reads it as the block's hard limit.
   */
  maxChars?: number;
}

export interface BlockPreviewHints {
  /**
   * Storybook story id if one renders this component. Advisory
   * metadata; tools that want to drive a live preview can use it.
   * The framework only stores the hint.
   */
  storyId?: string;
  /** Path to a pre-rendered snapshot, if an offline render exists. */
  snapshotPath?: string;
  /** Sample values for placeholders, used by skeleton previews. */
  sampleValues?: Record<string, unknown>;
  /**
   * The screens the block's text was seen on in the running product, each a
   * `/`-separated path from the outermost container inward, sorted and
   * without repeats. Review context: a reviewer sees where the string
   * appears, and no limit, kind or point depends on it.
   */
  screens?: string[];
}

// ─── Placeholders ─────────────────────────────────────────────────

/**
 * Enumerates the variables and element tokens referenced by the
 * runs of a Block, including inside plural / select forms. One
 * entry per unique placeholder name. Drives validation (target
 * must preserve every required placeholder) and gives tools
 * metadata they don't want to dig out of the runs tree.
 */
export interface Placeholder {
  /** Matches the `equiv` of the corresponding Run(s), or the `pivot` of a plural/select construct. */
  name: string;
  kind: PlaceholderKind;
  /**
   * Type of the expression at the call site, when known. "number"
   * is a hint that this placeholder may drive plural selection.
   */
  jsType?: "string" | "number" | "boolean" | "Date" | "ReactNode" | string;
  /** Raw source expression, e.g. "user.name". */
  sourceExpr: string;
  /**
   * True when the run was derived from a conditional / logical JSX
   * expression (`a && <X/>`, `a ? <X/> : <Y/>`). Targets may
   * legitimately drop the corresponding run in some languages.
   */
  optional?: boolean;
}

export type PlaceholderKind =
  | "variable" // {name}, {user.name}
  | "element" // an inline JSX element captured as a pair of runs
  | "node" // {cond && <X/>} — ReactNode-valued expression
  | "icu-pivot"; // variable driving a plural / select construct

// ─── Document + File envelope ─────────────────────────────────────

/**
 * The .kbf.json file envelope version. Incremented on non-backward-
 * compatible schema changes. Consumers MUST reject unknown major
 * versions and SHOULD accept unknown minor versions of their major.
 */
export const SchemaVersion = "2.0" as const;

/**
 * The first schema, whose blocks carried `source` runs beside `targets` keyed
 * by locale. {@link parseFile} reads a file in it as the editions it describes
 * and stamps it {@link SchemaVersion}.
 *
 * Mirrors Go `core/kbf.SchemaVersionV1`.
 */
export const SchemaVersionV1 = "1.0" as const;

/**
 * The .kbf.json file kind discriminator. Lets a consumer confirm a JSON
 * blob is a KBF document before parsing, rather than a same-shaped
 * structure from a different producer.
 */
export const Kind = "kapi-bundle" as const;

/**
 * The kind stamped by @neokapi/i18n-react 1.2.3, the build on npm that
 * `npm install -D @neokapi/i18n-react` served before the bundle format took
 * its current name. A catalog it extracted is a current bundle in every other
 * byte, so a reader takes it; {@link marshalFile} writes {@link Kind}.
 *
 * Mirrors Go `core/kbf.KindI18nReact`.
 */
export const KindI18nReact = "kapi-localization-format" as const;

/** Root kinds a reader accepts, current spelling first. */
export const ReadableKinds = [Kind, KindI18nReact] as const;

/**
 * Compound suffix of a Kapi Bundle Format document. It is a *compound*
 * suffix: `foo.kbf.json`, not a bare `.json`, so plain
 * `path.extname()` never identifies one — use {@link isKbfPath}.
 */
export const Ext = ".kbf.json" as const;

/**
 * Suffix of a bundle written by @neokapi/i18n-react 1.2.3, alongside
 * {@link KindI18nReact}. It is a plain suffix rather than a compound one, so
 * `path.extname()` does identify it, but {@link isKbfPath} is still the way to
 * ask whether a path names a bundle.
 *
 * Mirrors Go `core/format.KBFExtI18nReact`.
 */
export const ExtI18nReact = ".klf" as const;

/** Bundle suffixes a reader accepts, current spelling first. */
export const ReadableExts = [Ext, ExtI18nReact] as const;

/**
 * Compound suffix of the JSON-Lines stand-off annotation overlay
 * sidecar that accompanies a `.kbf.json` document. It is a *compound*
 * suffix: `foo.overlays.jsonl`, not a bare `.jsonl`, so plain
 * `path.extname()` never identifies one — use {@link isAnnotationPath}.
 */
export const AnnotationExt = ".overlays.jsonl" as const;

/**
 * Compound suffix of the JSON overlay-set sidecar (in-progress
 * targets/annotations/segmentation keyed by kind + block hash). Same
 * compound-suffix caveat as {@link AnnotationExt}.
 */
export const OverlaySetExt = ".overlays.json" as const;

/**
 * Reports whether `path` names a bundle document, under either suffix in
 * {@link ReadableExts}. Matches the whole compound suffix, so an unrelated
 * `data.json` is not mistaken for one (and neither is a `.overlays.json`
 * overlay-set sidecar).
 */
export function isKbfPath(path: string): boolean {
  const lower = path.toLowerCase();
  return ReadableExts.some((ext) => lower.endsWith(ext));
}

/**
 * Returns `path` with its bundle suffix removed, so `i18n/src/page.kbf.json`
 * and `i18n/src/page.klf` both become `i18n/src/page`. A path carrying neither
 * suffix comes back unchanged.
 *
 * It is what lets one document's catalog be recognised across the two
 * spellings. The extractor rewriting a `.klf` as a `.kbf.json` has to know the
 * two name the same document, or the tree keeps both.
 *
 * Mirrors Go `core/format.TrimExt` for the bundle suffixes.
 */
export function trimKbfExt(path: string): string {
  const lower = path.toLowerCase();
  const ext = ReadableExts.find((candidate) => lower.endsWith(candidate));
  return ext ? path.slice(0, path.length - ext.length) : path;
}

/**
 * Reports whether `path` names a `.overlays.jsonl` annotation overlay
 * sidecar. Matches the whole compound suffix, so an unrelated
 * `messages.jsonl` is not mistaken for one.
 */
export function isAnnotationPath(path: string): boolean {
  return path.toLowerCase().endsWith(AnnotationExt);
}

/**
 * Reports whether `path` names a `.overlays.json` overlay-set sidecar.
 * Matches the whole compound suffix, so an unrelated `data.json` is not
 * mistaken for one (and a `.overlays.jsonl` file is not either).
 */
export function isOverlaySetPath(path: string): boolean {
  return path.toLowerCase().endsWith(OverlaySetExt);
}

/**
 * Format of an extracted document's source. Mirrors the `DocumentType`
 * constants in Go `core/kbf/schema.go`; `core/kbf` asserts the two lists
 * agree, so a value added on one side fails the other side's tests.
 */
export type DocumentType = "jsx";

/**
 * Reference to the opaque skeleton payload a merge step consumes to
 * reconstruct the original source file with translated content spliced
 * back in. Mirrors Go `core/kbf.Skeleton` (the canonical
 * implementation): a `ref` to an external payload and/or an `inline`
 * payload. Both are optional; at least one is present in practice.
 * Both serialize with omit-when-empty semantics on the Go side, so the
 * canonical serializer drops empty fields here too.
 */
export interface Skeleton {
  /** Reference to an external skeleton payload. Omitted when empty. */
  ref?: string;
  /** Inline skeleton payload. Omitted when empty. */
  inline?: string;
}

/**
 * One extracted source file, with its blocks. A .kbf.json File wraps
 * one or more Documents.
 */
export interface Document {
  id: string;
  documentType: DocumentType;
  /**
   * The source file, relative to the root the extractor was given
   * (`--source-root`, defaulting to its working directory).
   *
   * Both the document's identity — it spells `id` and every block id under it —
   * and the path a reader is shown, which is why the root is declared rather
   * than incidental: a path relative to wherever a build happened to run names a
   * file only to someone who knows where that was, and a surface holding the
   * catalog does not.
   */
  path: string;
  sourceHash?: string;
  skeleton?: Skeleton;
  blocks: Block[];
}

/** Identifies the extractor that produced a .kbf.json. */
export interface Generator {
  id: string;
  version: string;
  capabilities?: string[];
}

/** Identifies the project a .kbf.json belongs to. */
export interface Project {
  id: string;
  /** The language of the edition every block was read in, the one under {@link SourceEdition}. */
  sourceLocale: LocaleID;
}

/**
 * Vocabulary declarations: the list of vocabulary packs whose span
 * type entries this file's runs expect consumers to have loaded.
 */
export interface Vocabulary {
  extends?: string[];
}

/**
 * Top-level .kbf.json envelope. This is what `marshalFile` emits
 * and what `core/kbf.Unmarshal` parses on the Go side. Field order
 * and shape are normative; deterministic serialization is what
 * makes the manifest SHA-256 stable across languages.
 */
export interface File {
  /**
   * `MAJOR.MINOR`. A file built in this package carries {@link SchemaVersion};
   * one read by {@link parseFile} carries the version it was written in when
   * that is a minor of the current major, and {@link SchemaVersion} when it was
   * written in schema 1.0.
   */
  schemaVersion: string;
  /**
   * One of {@link ReadableKinds}: a file parsed off disk may carry the kind
   * {@link KindI18nReact} names, and the type says so rather than letting a
   * cast paper over it.
   */
  kind: (typeof ReadableKinds)[number];
  created?: string;
  generator: Generator;
  project: Project;
  vocabulary?: Vocabulary;
  documents: Document[];
}
