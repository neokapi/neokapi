/**
 * File-level walker: parses one source file with SWC, walks its JSX
 * tree, and emits a `Document` ready to be serialised as a `.kbf.json`.
 *
 * One Block per translatable JSX element plus one Block per
 * translatable attribute. Hashes match the plugin transform's output
 * exactly so `neokapi-i18n compile`'s runtime dict keys line up with
 * what `__t()` / `__tx()` look up at render time.
 */

import {
  parseSync,
  type Expression,
  type JSXElement,
  type JSXElementChild,
  type JSXFragment,
  type Module,
} from "@swc/core";

import type { Block, Document } from "@neokapi/kapi-format";
import { sourceEditions } from "@neokapi/kapi-format";

import {
  ancestorTranslate,
  getTagName,
  labelLikeMemberExpr,
  lineFromOffset,
  nearestTranslate,
  resolveHTMLElement,
} from "./ast.ts";
import { branchContext, conditionalLiteralBranches } from "./branches.ts";
import { buildJSXPath, FRAGMENT_DESCRIPTOR } from "./jsx-path.ts";
import { collectTIdentifiers, walkTCalls } from "./messages.ts";
import { parseSyntaxFor } from "../parse-syntax.ts";
import { collectHeadIdentifiers, walkHeadCalls } from "./head.ts";
import { buildRuns, tCallRuns } from "./runs.ts";
import { getTranslatability } from "../plugin/defaults.ts";
import {
  hasTranslatableText,
  isAllInlineContent,
  resolvePolicy,
  slotFacts,
} from "./translatable.ts";
import type { Warning, WarningCollector } from "./warnings.ts";

import { isTranslatableAttribute } from "../plugin/defaults.ts";
import { hashKey } from "../plugin/hash.ts";
import { resolveLibraryComponentMap } from "../plugin/manifests.ts";
import { CONTEXT_SEPARATOR, HEAD_DESCRIPTOR, type PluginOptions } from "../types.ts";

export type ExtractOptions = Pick<PluginOptions, "componentMap" | "rules" | "communityManifestDir">;

export interface WalkerOptions extends ExtractOptions {
  /**
   * Source-relative file path stored in `Document.path` and as the
   * prefix of every block id. Use a forward-slash path.
   */
  filename: string;
  /**
   * Project root directory for resolving library i18n manifests +
   * falling back to `.d.ts` parsing for component → HTML element
   * detection. Defaults to `process.cwd()` when omitted.
   */
  projectRoot?: string;
  /**
   * Optional collector the walker pushes warnings into when it
   * auto-promotes a container or extracts from an unmapped
   * React component.
   */
  warnings?: WarningCollector;
  /**
   * Diagnostic channel for `neokapi-i18n explain`: called once per JSX
   * element with the gate decisions that led to extraction or not.
   */
  onDecision?: (decision: ExplainDecision) => void;
}

/** One element's translatability decision trail. */
export interface ExplainDecision {
  line: number;
  tag: string;
  /** Resolved HTML element (componentMap / manifests), or the raw tag. */
  htmlElement: string;
  /** W3C table classification of the resolved element. */
  classification: "yes" | "no" | "container";
  /** Final outcome for the element's children. */
  outcome:
    | "extracted"
    | "extracted-promoted"
    | "consumed-by-parent-block"
    | "skipped-translate-no"
    | "skipped-not-translatable"
    | "skipped-no-text"
    | "skipped-block-children"
    | "skipped-empty";
  /** Rule-supplied or data-i18n-note translator context, if any. */
  locNote?: string;
  /** Hash of the emitted block (extraction outcomes only). */
  hash?: string;
  /** Attribute blocks emitted on this element: attr name → hash. */
  attributes: Record<string, string>;
}

/**
 * Parse `code` and return the Document carrying its translatable
 * blocks. Returns null when the source isn't a parseable JSX/TSX file
 * or has no translatable content.
 */
export function extractDocument(code: string, opts: WalkerOptions): Document | null {
  const ast = tryParse(code, opts.filename);
  if (!ast) return null;

  // Auto-resolve library manifests (+ .d.ts fallback) for every
  // non-relative import. User-supplied componentMap wins on key
  // collisions so explicit overrides still take precedence.
  const libraryMap = resolveLibraryComponentMap(
    ast,
    opts.projectRoot ?? process.cwd(),
    opts.communityManifestDir,
    opts.filename,
  );
  const effectiveMap: Record<string, string> = {
    ...libraryMap,
    ...opts.componentMap,
  };

  const fallbackComponent = basename(opts.filename);
  const collector = new BlockCollector(code, { ...opts, componentMap: effectiveMap });
  collector.setSpanBase(findBaseOffset(ast));
  walkJsx(
    ast,
    (el, ancestors, component, consumed) =>
      collector.visit(el, ancestors, component || fallbackComponent, consumed),
    (frag, ancestors, component) =>
      collector.visitFragment(frag, ancestors, component || fallbackComponent),
  );

  const tNames = collectTIdentifiers(ast);
  for (const call of walkTCalls(ast, tNames, (start, end) =>
    code.slice(start - findBaseOffset(ast), end - findBaseOffset(ast)),
  )) {
    collector.visitTCall(call.text, call.context, call.node, fallbackComponent);
  }

  // Document-head strings set through the `@neokapi/i18n-react/head` hooks
  // (title / meta / og / twitter). They carry no DOM text node, so the hook
  // self-hashes at runtime with the `head` descriptor; emit the matching block
  // so its translation lands in the catalog under the same hash.
  const headNames = collectHeadIdentifiers(ast);
  for (const call of walkHeadCalls(ast, headNames)) {
    collector.visitHeadCall(call.text, call.node, fallbackComponent);
  }

  const blocks = collector.blocks();
  if (blocks.length === 0) return null;

  return {
    id: opts.filename,
    documentType: "jsx",
    path: opts.filename,
    blocks,
  };
}

function basename(filename: string): string {
  const slash = Math.max(filename.lastIndexOf("/"), filename.lastIndexOf("\\"));
  const stem = slash >= 0 ? filename.slice(slash + 1) : filename;
  const dot = stem.lastIndexOf(".");
  return dot >= 0 ? stem.slice(0, dot) : stem;
}

// ─── Collector ────────────────────────────────────────────────────

class BlockCollector {
  private readonly code: string;
  private readonly componentMap: Record<string, string>;
  private readonly rules: NonNullable<ExtractOptions["rules"]>;
  private readonly filename: string;
  private readonly warnings: WarningCollector | undefined;
  private readonly onDecision: WalkerOptions["onDecision"];
  private readonly out: Block[] = [];
  private readonly seenHashes = new Set<string>();
  /**
   * SWC reports spans as byte offsets anchored to a global parser
   * base (nonzero across processes). We subtract `spanBase` before
   * slicing so offsets address `code` directly.
   */
  private spanBase = 0;

  constructor(code: string, opts: WalkerOptions) {
    this.code = code;
    this.componentMap = opts.componentMap ?? {};
    this.rules = opts.rules ?? [];
    this.filename = opts.filename;
    this.warnings = opts.warnings;
    this.onDecision = opts.onDecision;
  }

  setSpanBase(base: number): void {
    this.spanBase = base;
  }

  blocks(): Block[] {
    return this.out;
  }

  /**
   * Visits one JSX element. Returns true when an element-level block
   * was emitted — the walker uses that signal to walk the element's
   * inline JSX children as consumed, since the parent's flat-text
   * template already carries their words.
   *
   * `consumed` says an enclosing block already holds this element's
   * text. Its attributes are still its own: they are spliced into the
   * call verbatim rather than folded into the template, so `<p>Use
   * <abbr title="Content memory">CM</abbr> for that.</p>` puts the
   * sentence in one block and the title in another (#2523).
   */
  visit(
    el: JSXElement,
    ancestors: readonly JSXElement[],
    component: string,
    consumed = false,
  ): boolean {
    const tag = getTagName(el);
    if (!tag) return false;
    const attrDecisions: Record<string, string> = {};
    const explain = this.onDecision
      ? (outcome: ExplainDecision["outcome"], extra?: Partial<ExplainDecision>) => {
          const mappedTag = resolveHTMLElement(tag, this.componentMap) ?? tag;
          this.onDecision?.({
            line: lineFromOffset(this.code, el.span.start),
            tag,
            htmlElement: mappedTag,
            classification: getTranslatability(mappedTag),
            outcome,
            attributes: attrDecisions,
            ...extra,
          });
        }
      : null;
    // W3C translate inheritance: nearest explicit setting on self
    // or an ancestor wins. `translate="yes"` re-enables translation
    // inside a `translate="no"` subtree. Mirrored in plugin/transform.ts.
    if (nearestTranslate(el, ancestors) === "no") {
      explain?.("skipped-translate-no");
      return false;
    }

    // For unmapped React components we still want to consider
    // their direct text — the user's source is the ground truth,
    // not an arbitrary componentMap-coverage requirement. We pass
    // the raw tag through as if it were an HTML element; it
    // classifies as `container`, which lets resolvePolicy's
    // promotion rule kick in if the component has direct text.
    const mapped = resolveHTMLElement(tag, this.componentMap);
    const htmlElement = mapped ?? tag;
    const unmappedComponent = mapped === null;

    const policy = resolvePolicy(htmlElement, el, this.rules, this.componentMap);

    // Attribute blocks come out regardless of whether the element's
    // children are translatable — an <input placeholder="…" /> still
    // earns an attribute block. Unmapped components also get their
    // translatable-by-convention props extracted (title, subtitle,
    // description, label, …) so <PageHeader title="Termbases" />
    // works without needing a componentMap entry. jsxPath uses the
    // raw tag for unmapped components, so hash parity holds across
    // extract + transform.
    this.emitAttributeBlocks(el, ancestors, policy.locNote, component, attrDecisions);

    // A conditional in the children renders one of its branches as text, and a
    // block splices the expression verbatim, so a string literal in one is its
    // own message wherever the element itself lands. The content channel has
    // to be open for it: a `<script>` or a `<code>` holds no prose, while a
    // container that merely has no direct text of its own does.
    if (policy.translate || getTranslatability(htmlElement) === "container") {
      this.emitConditionalBranchBlocks(
        el.children ?? [],
        buildJSXPath(ancestors, el, this.componentMap),
        policy.locNote,
        component,
        tag,
      );
    }

    // The enclosing block holds this element's words already. Its
    // attributes came out above; nothing else here is its own.
    if (consumed) {
      explain?.("consumed-by-parent-block", { locNote: policy.locNote });
      return false;
    }

    const willEmit =
      policy.translate && hasTranslatableText(el) && isAllInlineContent(el, this.componentMap);

    if (explain && !willEmit) {
      // Most-specific reason first: structural blockers (block-level
      // children, no editable text) explain a skip better than the
      // classification, which for containers is merely the default.
      if (!isAllInlineContent(el, this.componentMap)) {
        explain("skipped-block-children", { locNote: policy.locNote });
      } else if (!hasTranslatableText(el)) {
        explain("skipped-no-text", { locNote: policy.locNote });
      } else {
        explain("skipped-not-translatable", { locNote: policy.locNote });
      }
    }

    // Only flag `{obj.label}`-style splice risks when the parent
    // ISN'T going to emit a block. When it does, the expression
    // becomes a `jsx:var` placeholder inside the block — the
    // label's value flows through runtime substitution and is
    // translated as part of the enclosing block. Firing the splice
    // warning there would be a false positive.
    if (!willEmit) this.scanForLabelSplice(el);

    if (!willEmit) return false;

    // Unknown components get a warning pointing the dev at
    // componentMap for hash stability. Container-element promotion
    // (e.g. `<div>Label</div>`) doesn't warn — it's the expected
    // default for the dominant React idiom, and warnings added
    // noise without any actionable follow-up.
    if (unmappedComponent) {
      this.warn("unknown-component", tag, el);
    }

    const emittedHash = this.emitElementBlock(el, ancestors, policy.locNote, component);
    explain?.(policy.promoted ? "extracted-promoted" : "extracted", {
      locNote: policy.locNote,
      hash: emittedHash ?? undefined,
    });
    return true;
  }

  /**
   * Visits a JSX fragment (`<>…</>`). Fragments carry no attributes,
   * so only ancestor `translate` state and the promotion rule (direct
   * text + all-inline children) apply. Emitted blocks use the fixed
   * `fragment` descriptor.
   */
  visitFragment(frag: JSXFragment, ancestors: readonly JSXElement[], component: string): boolean {
    if (ancestorTranslate(ancestors) === "no") return false;
    this.emitConditionalBranchBlocks(
      frag.children ?? [],
      FRAGMENT_DESCRIPTOR,
      undefined,
      component,
      "fragment",
    );
    if (!hasTranslatableText(frag) || !isAllInlineContent(frag, this.componentMap)) return false;

    const { runs, flatText, placeholders } = buildRuns(frag, {
      componentMap: this.componentMap,
      sourceSlice: (start, end) => this.sliceSource(start, end),
    });
    if (flatText === "") return false;

    const hash = hashKey(flatText, FRAGMENT_DESCRIPTOR);
    if (this.seenHashes.has(hash)) return true;
    this.seenHashes.add(hash);

    const line = lineFromOffset(this.code, frag.span.start);
    this.out.push({
      id: `${this.filename}:${line}:${this.out.length}`,
      hash,
      translatable: true,
      type: "jsx:element",
      editions: sourceEditions(runs),
      placeholders,
      properties: {
        file: this.filename,
        line,
        component,
        jsxPath: FRAGMENT_DESCRIPTOR,
        element: "fragment",
      },
    });
    return true;
  }

  private warn(kind: Warning["kind"], tag: string, el: JSXElement): void {
    if (!this.warnings) return;
    const line = lineFromOffset(this.code, el.span.start);
    this.warnings.add({
      kind,
      filename: this.filename,
      line,
      tag,
      snippet: this.snippet(line),
    });
  }

  /**
   * Walks `el`'s direct JSX children and flags any expression
   * container that dereferences a label-like property
   * (`{meta.label}`, `{item.title}`, …). Fires before the walker
   * recurses, so the warning surfaces whether or not the enclosing
   * element ends up as a translatable block.
   *
   * visit() runs before the walker descends into `el`, so child
   * expression spans are still in raw SWC-base coordinates;
   * subtract spanBase to align with `code`.
   */
  private scanForLabelSplice(el: JSXElement): void {
    if (!this.warnings) return;
    for (const child of el.children ?? []) {
      if (child.type !== "JSXExpressionContainer") continue;
      if (child.expression.type === "JSXEmptyExpression") continue;
      const expr = child.expression;
      const labelExpr = labelLikeMemberExpr(expr as never);
      if (!labelExpr) continue;

      const rawStart = (expr as { span?: { start: number } }).span?.start ?? 0;
      const offset = Math.max(0, rawStart - this.spanBase);
      const line = lineFromOffset(this.code, offset);
      this.warnings.add({
        kind: "dyn-label-splice",
        filename: this.filename,
        line,
        tag: labelExpr,
        snippet: this.snippet(line),
      });
    }
  }

  private snippet(line: number): string {
    const lines = this.code.split("\n");
    const raw = (lines[line - 1] ?? "").trim();
    return raw.length > 80 ? `${raw.slice(0, 80)}…` : raw;
  }

  // ─── t() calls ───────────────────────────────────────────────

  /**
   * Emit a Block for a user-facing `t("text", context?, params?)`
   * call. The "t" desc channel prefix keeps these hashes from
   * colliding with identically-worded JSX blocks — translators
   * should be able to change a `t("Save")` translation without
   * also touching every `<Button>Save</Button>`.
   *
   * When context is non-null it enters the descriptor so the same
   * source text with different meanings (gettext's msgctxt) hashes
   * distinctly.
   */
  visitTCall(
    text: string,
    context: string | null,
    node: { span: { start: number; end: number } },
    component: string,
  ): void {
    if (text === "") return;

    const desc = `t${CONTEXT_SEPARATOR}${context ?? ""}`;
    const hash = hashKey(text, desc);
    if (this.seenHashes.has(hash)) return;
    this.seenHashes.add(hash);

    const line = lineFromOffset(this.code, node.span.start);
    const properties: Block["properties"] = {
      file: this.filename,
      line,
      component,
      jsxPath: "t()",
      element: "t",
    };
    if (context) properties.locNote = context;

    // The runs, not the raw string: a `t()` argument is a placeholder and is
    // carried as one, so the editor protects it and DiffRunCodes can see it.
    // The hash above stays a function of `text` — the runs are a reading of
    // that string, and re-reading it must never re-key it.
    const { runs, placeholders } = tCallRuns(text);
    this.out.push({
      id: `${this.filename}:${line}:t`,
      hash,
      translatable: true,
      type: "js:t",
      editions: sourceEditions(runs),
      placeholders,
      properties,
    });
  }

  // ─── Head hook calls ─────────────────────────────────────────

  /**
   * Emit a Block for a `@neokapi/i18n-react/head` hook call
   * (`useTranslatedTitle("…")`, `useTranslatedDescription("…")`,
   * `useTranslatedMeta("…", …)`). Head strings share one descriptor channel
   * (`HEAD_DESCRIPTOR`) so the runtime hook — which self-hashes with the same
   * descriptor — resolves against this block, and so identically-worded head
   * kinds (`<title>` / `og:title`) reuse a single translation. The precise kind
   * lives on the runtime registry, not the hash, so it isn't needed here.
   */
  visitHeadCall(
    text: string,
    node: { span: { start: number; end: number } },
    component: string,
  ): void {
    if (text === "") return;

    const hash = hashKey(text, HEAD_DESCRIPTOR);
    if (this.seenHashes.has(hash)) return;
    this.seenHashes.add(hash);

    const line = lineFromOffset(this.code, node.span.start);
    this.out.push({
      id: `${this.filename}:${line}:head`,
      hash,
      translatable: true,
      type: "js:t",
      editions: sourceEditions([{ text }]),
      placeholders: [],
      properties: {
        file: this.filename,
        line,
        component,
        jsxPath: "head",
        element: "head",
      },
    });
  }

  // ─── Element blocks ─────────────────────────────────────────

  private emitElementBlock(
    el: JSXElement,
    ancestors: readonly JSXElement[],
    locNote: string | undefined,
    component: string,
  ): string | null {
    const jsxPath = buildJSXPath(ancestors, el, this.componentMap);
    const desc = locNote ? `${jsxPath}${CONTEXT_SEPARATOR}${locNote}` : jsxPath;
    const { runs, flatText, placeholders } = buildRuns(el, {
      componentMap: this.componentMap,
      sourceSlice: (start, end) => this.sliceSource(start, end),
    });
    if (flatText === "") return null;

    const hash = hashKey(flatText, desc);
    if (this.seenHashes.has(hash)) return hash;
    this.seenHashes.add(hash);

    this.out.push({
      id: `${this.filename}:${lineFromOffset(this.code, el.span.start)}:${this.out.length}`,
      hash,
      translatable: true,
      type: "jsx:element",
      editions: sourceEditions(runs),
      placeholders,
      properties: this.withSlotFacts(
        el,
        blockProperties(this.filename, el, this.code, jsxPath, component, locNote),
      ),
    });
    return hash;
  }

  /**
   * Adds the slot facts the element states for its own text
   * (`data-i18n-kind`, `data-i18n-max-chars`) to its block's properties, and
   * reports a value that is not a slug or a positive whole number. They stay
   * out of the hash: a changed limit never re-keys a string.
   */
  private withSlotFacts(el: JSXElement, properties: Block["properties"]): Block["properties"] {
    const facts = slotFacts(el);
    for (const name of facts.invalid) this.warn("slot-fact-invalid", name, el);
    if (facts.kind) properties.kind = facts.kind;
    if (facts.maxChars) properties.maxChars = facts.maxChars;
    return properties;
  }

  // ─── Attribute blocks ───────────────────────────────────────

  private emitAttributeBlocks(
    el: JSXElement,
    ancestors: readonly JSXElement[],
    locNote: string | undefined,
    component: string,
    attrDecisions?: Record<string, string>,
  ): void {
    for (const attr of el.opening.attributes ?? []) {
      if (attr.type !== "JSXAttribute") continue;
      if (attr.name.type !== "Identifier") continue;
      const name = attr.name.value;
      if (!isTranslatableAttribute(name, getTagName(el) ?? "")) continue;
      if (!attr.value) continue;

      // Plain string literal: single block (the dominant case).
      if (attr.value.type === "StringLiteral") {
        const h = this.emitOneAttributeBlock(
          el,
          ancestors,
          locNote,
          component,
          name,
          attr.value.value,
          null,
        );
        if (h && attrDecisions) attrDecisions[name] = h;
        continue;
      }

      // `title={cond ? "A" : "B"}` — extract both branches so neither
      // silently bypasses translation. Branches disambiguate via a
      // branch index (::0 / ::1) appended to the attribute context;
      // transform rewrites each branch to its own __t() call using
      // the same suffix scheme.
      if (
        attr.value.type === "JSXExpressionContainer" &&
        attr.value.expression.type === "ConditionalExpression"
      ) {
        const cond = attr.value.expression;
        const cLit = cond.consequent.type === "StringLiteral";
        const aLit = cond.alternate.type === "StringLiteral";
        if (cLit && aLit) {
          // Both string literals — extract one block per branch.
          this.emitOneAttributeBlock(
            el,
            ancestors,
            locNote,
            component,
            name,
            (cond.consequent as { value: string }).value,
            0,
          );
          this.emitOneAttributeBlock(
            el,
            ancestors,
            locNote,
            component,
            name,
            (cond.alternate as { value: string }).value,
            1,
          );
          continue;
        }
        // Warn when exactly one branch is a string literal with text in
        // it: the other half is unextractable, so the attr's translation
        // state is half-broken. An empty literal, as in
        // `show ? label : ""`, holds nothing to translate. When both are
        // non-literals (e.g. `cond ? t("A") : t("B")`) the t()-call walker
        // handles them separately, so no warning is needed either.
        const literal = cLit ? cond.consequent : aLit ? cond.alternate : null;
        if (cLit !== aLit && (literal as { value: string }).value.trim() !== "") {
          this.warn("ternary-attr-complex", `${name}`, el);
        }
      }
    }
  }

  /**
   * Emit a Block for every translatable string literal in a conditional among
   * `children`. Runs whether or not the enclosing element emits a block of its
   * own: an expression container is spliced into a block's call verbatim, so
   * what it renders is never part of the sentence around it.
   *
   * Called before the walker descends, so child spans are still in raw SWC
   * coordinates; `spanBase` aligns them with `code` for the line number.
   */
  private emitConditionalBranchBlocks(
    children: readonly JSXElementChild[],
    contextBase: string,
    locNote: string | undefined,
    component: string,
    element: string,
  ): void {
    for (const child of children) {
      if (child.type !== "JSXExpressionContainer") continue;
      if (child.expression.type === "JSXEmptyExpression") continue;
      for (const branch of conditionalLiteralBranches(child.expression as Expression)) {
        const context = branchContext(contextBase, branch.index);
        const desc = locNote ? `${context}${CONTEXT_SEPARATOR}${locNote}` : context;
        const hash = hashKey(branch.text, desc);
        if (this.seenHashes.has(hash)) continue;
        this.seenHashes.add(hash);

        const line = lineFromOffset(this.code, Math.max(0, branch.span.start - this.spanBase));
        const properties: Block["properties"] = {
          file: this.filename,
          line,
          component,
          jsxPath: context,
          element,
        };
        if (locNote) properties.locNote = locNote;
        this.out.push({
          id: `${this.filename}:${line}:branch${branch.index}`,
          hash,
          translatable: true,
          type: "jsx:element",
          editions: sourceEditions([{ text: branch.text }]),
          placeholders: [],
          properties,
        });
      }
    }
  }

  private emitOneAttributeBlock(
    el: JSXElement,
    ancestors: readonly JSXElement[],
    locNote: string | undefined,
    component: string,
    name: string,
    text: string,
    branchIndex: number | null,
  ): string | null {
    if (!text.trim()) return null;

    const jsxPath = buildJSXPath(ancestors, el, this.componentMap);
    const context =
      branchIndex === null ? `${jsxPath}[${name}]` : `${jsxPath}[${name}::${branchIndex}]`;
    const desc = locNote ? `${context}${CONTEXT_SEPARATOR}${locNote}` : context;
    const hash = hashKey(text, desc);
    if (this.seenHashes.has(hash)) return hash;
    this.seenHashes.add(hash);

    const idSuffix = branchIndex === null ? name : `${name}:${branchIndex}`;
    this.out.push({
      id: `${this.filename}:${lineFromOffset(this.code, el.span.start)}:${idSuffix}`,
      hash,
      translatable: true,
      type: "jsx:attribute",
      editions: sourceEditions([{ text }]),
      placeholders: [],
      properties: blockProperties(this.filename, el, this.code, context, component, locNote),
    });
    return hash;
  }

  // ─── Source helpers ─────────────────────────────────────────

  private sliceSource(start: number, end: number): string {
    const a = start - this.spanBase;
    const b = end - this.spanBase;
    if (a < 0 || b <= a) return "";
    return this.code.slice(a, b);
  }
}

// ─── Helpers ──────────────────────────────────────────────────────

function blockProperties(
  filename: string,
  el: JSXElement,
  code: string,
  jsxPath: string,
  component: string,
  locNote: string | undefined,
): Block["properties"] {
  const properties: Block["properties"] = {
    file: filename,
    line: lineFromOffset(code, el.span.start),
    component,
    jsxPath,
    element: getTagName(el) ?? "",
  };
  if (locNote) properties.locNote = locNote;
  return properties;
}

// ─── AST traversal plumbing ───────────────────────────────────────

/**
 * Walk every JSX element in the module. Each visit receives:
 *
 *   - the element itself
 *   - its ancestor stack (immutable snapshot)
 *   - the name of the innermost enclosing React component, if any
 *
 * The component name is derived from the nearest ancestor function
 * or variable declarator that contains the JSX; it's the value a
 * consumer would refer to when writing "a TagChip block". Spans
 * are normalized to be zero-based against the input string so
 * downstream slicing works on the raw code.
 */
function walkJsx(
  module: Module,
  visit: (
    el: JSXElement,
    ancestors: readonly JSXElement[],
    component: string,
    consumed: boolean,
  ) => boolean,
  visitFragment?: (
    frag: JSXFragment,
    ancestors: readonly JSXElement[],
    component: string,
  ) => boolean,
): void {
  const base = findBaseOffset(module);
  const ancestors: JSXElement[] = [];
  const components: string[] = [];

  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  function descend(node: any, consumed: boolean): void {
    if (!node || typeof node !== "object") return;

    if (node.span && typeof node.span.start === "number" && base > 0) {
      node.span.start -= base;
      node.span.end -= base;
    }

    const pushedComponent = enterComponentScope(node, components);

    if (node.type === "JSXElement") {
      const el = node as JSXElement;
      const currentComponent = components[components.length - 1] ?? "";
      const emitted = visit(el, [...ancestors], currentComponent, consumed);

      ancestors.push(el);
      const childrenConsumed = consumed || emitted;
      for (const child of el.children ?? []) {
        // An expression container is spliced into the block's call as
        // one param, so what it holds is ordinary JSX again however
        // deep in a consumed subtree it sits.
        descend(child, child.type === "JSXExpressionContainer" ? false : childrenConsumed);
      }
      // An attribute value is spliced verbatim too, so JSX inside one
      // is never consumed by an enclosing block.
      if (el.opening) descend(el.opening, false);
      if (el.closing) descend(el.closing, false);
      ancestors.pop();
    } else if (node.type === "JSXFragment") {
      const frag = node as JSXFragment;
      const currentComponent = components[components.length - 1] ?? "";
      const emitted =
        !consumed && visitFragment ? visitFragment(frag, [...ancestors], currentComponent) : false;
      const childrenConsumed = consumed || emitted;
      for (const child of frag.children ?? []) {
        descend(child, child.type === "JSXExpressionContainer" ? false : childrenConsumed);
      }
    } else {
      for (const key of Object.keys(node)) {
        if (key === "type") continue;
        const val = (node as Record<string, unknown>)[key];
        if (Array.isArray(val)) for (const item of val) descend(item, consumed);
        else if (val && typeof val === "object" && "type" in val) descend(val, consumed);
      }
    }

    if (pushedComponent) components.pop();
  }

  descend(module, false);
}

/**
 * Pushes a component name onto the stack if `node` is a function-like
 * declaration whose name is PascalCase (the React convention).
 * Returns true if a name was pushed so the caller knows to pop.
 */
function enterComponentScope(
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  node: any,
  components: string[],
): boolean {
  const name = componentNameFromNode(node);
  if (!name) return false;
  components.push(name);
  return true;
}

// eslint-disable-next-line @typescript-eslint/no-explicit-any
function componentNameFromNode(node: any): string | null {
  switch (node.type) {
    case "FunctionDeclaration":
      return pascal(node.identifier?.value);
    case "ExportDefaultDeclaration": {
      // Anonymous default export — we leave the name blank; the
      // walker will fall back to the file's basename.
      return null;
    }
    case "VariableDeclarator": {
      const nameValue = node.id?.value;
      const init = node.init;
      if (!init) return null;
      if (init.type !== "ArrowFunctionExpression" && init.type !== "FunctionExpression") {
        return null;
      }
      return pascal(nameValue);
    }
    default:
      return null;
  }
}

function pascal(name: string | undefined): string | null {
  if (!name) return null;
  const first = name[0];
  if (first >= "A" && first <= "Z") return name;
  return null;
}

/**
 * SWC reports `BytePos` offsets anchored to a process-global base that
 * grows with every `parseSync` call. For the first parse of a fresh
 * process the base is 1 (position 1 → byte 0); for subsequent parses
 * the base can be in the thousands, so we can't hardcode it.
 *
 * `module.span.start` points at the first non-whitespace byte, so it's
 * off by any leading whitespace — but leading whitespace doesn't
 * affect the line count used in warnings (a newline in whitespace
 * gets counted either way since lineFromOffset counts over the
 * input `code`, not the SWC view of it), and it's robust across
 * test-vs-standalone invocations. Accurate source slicing via
 * `sourceSlice` stays correct because each span is normalised by
 * the same offset.
 */
function findBaseOffset(module: Module): number {
  return module.span?.start ?? 1;
}

function tryParse(code: string, filename: string): Module | null {
  try {
    return parseSync(code, parseSyntaxFor(filename));
  } catch (err) {
    // A file that cannot be parsed is not a file with nothing to say, and
    // reporting it as one is how a whole module goes missing in silence.
    console.warn(
      `[neokapi] ${filename}: could not be parsed, so nothing in it was ` +
        `extracted: ${err instanceof Error ? err.message.split("\n")[0] : String(err)}`,
    );
    return null;
  }
}
