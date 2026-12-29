import { Image as ImageIcon } from "lucide-react";
import React from "react";
import { t } from "@neokapi/i18n-react/runtime";
import {
  CODE_KIND_WORDS,
  codeWord,
  cutByLook,
  drawLook,
  groundOf,
  placeLooks,
  textLook,
  type ThemedColor,
} from "@neokapi/kapi-format";
import { DocumentPicture, PictureDocContext, PictureLine } from "./DocumentPicture";
import { placePictures, type PlacedPictures, type ShownPictures } from "./placePictures";
import { cn } from "../../lib/utils";
import styles from "./FormatPreview.module.css";
import { directionAttrs } from "../../lib/text-direction";
import { numberedItem, numberedList } from "./listMarker";
import { lookProps, type LookProps } from "./look";
import { headingLevel, inlineSegments, type InlineSeg } from "./projectionRender";
import { INLINE_TAG } from "./inlineStyle";
import { linkAddress } from "./linkAddress";
import { ownBytes, type ResolveImage } from "./ownBytes";
import type { BlockElementProps } from "./blockElement";
import { segmentText, type ResolvedSpan, type TextSegment } from "./overlayHighlight";
import type { RenderNode } from "./types";

// RenderedDocument paints the Go generative-projection render AST
// (ContentTree.render, core/projection) as the document a human recognizes:
// headings, paragraphs with real inline formatting (bold/italic/links/images),
// reconstructed tables, and lists. It is the preview-fidelity payoff — the same
// projected tree every cross-format writer renders, shown faithfully instead of
// flattened to plain text (preview-fidelity #1/#2). Each leaf names the block it
// was projected from, so a host can address the block's element and draw the
// block's marks on its words. Pure presentational; diff and transitions stay on
// the structured FormatPreview path.

/** What a host draws on the blocks of a projected document. */
export interface RenderedBlocks {
  /** The props of a block's own element: its identity and its selection. */
  propsFor: (blockId: string) => BlockElementProps;
  /** The marks over a leaf's text, located over its runs. */
  marksFor: (node: RenderNode) => readonly ResolvedSpan[];
  /** Draws one mark around the text or the code it covers. */
  renderMark: (mark: ResolvedSpan, children: React.ReactNode, key: string) => React.ReactNode;
}

export interface RenderedDocumentProps {
  /** The projected render tree (ContentTree.render). */
  node: RenderNode;
  /**
   * The locale of the rendered text. Sets `dir`/`lang` on the document root so
   * an RTL document (Arabic, Hebrew, Persian, Urdu) reads right-to-left, and
   * embedded LTR fragments — URLs, code, product names — resolve in the right
   * visual order rather than scrambling.
   */
  locale?: string;
  /**
   * Gives the address to load a picture from. A picture that holds its own
   * bytes is drawn without it. For any other, no answer means nothing is
   * requested, and the picture's text is shown in its place.
   */
  resolveImage?: ResolveImage;
  /** The pictures the document holds, and where it shows them. */
  pictures?: ShownPictures;
  /** What to draw on each block. Absent, the document is drawn as it is. */
  blocks?: RenderedBlocks;
  className?: string;
}

const ResolveImageContext = React.createContext<ResolveImage | undefined>(undefined);

// The canonical run type → inline element map is shared with the structured
// preview (see ./inlineStyle), so both readings agree on what a bold or code
// pair renders as.

export default function RenderedDocument({
  node,
  locale,
  resolveImage,
  pictures,
  blocks,
  className,
}: RenderedDocumentProps): React.ReactElement {
  const placed = React.useMemo(() => pictures && placePictures(node, pictures), [node, pictures]);
  return (
    <ResolveImageContext.Provider value={resolveImage}>
      <PictureDocContext.Provider value={pictures?.doc}>
        <div
          {...directionAttrs(locale)}
          className={cn("kapi-rendered space-y-2 text-sm leading-relaxed", className)}
        >
          {placed?.first.map((p, i) => (
            <PictureLine key={`first.${i}`} picture={p} />
          ))}
          {renderNode(node, "n", { blocks, pictures: placed })}
        </div>
      </PictureDocContext.Provider>
    </ResolveImageContext.Provider>
  );
}

/** What a part of the document is drawn with. */
interface Drawing {
  blocks?: RenderedBlocks;
  pictures?: PlacedPictures;
  /** The colour behind it, where it stands in a cell that has one. */
  behind?: ThemedColor;
}

function renderChildren(node: RenderNode, keyBase: string, on: Drawing): React.ReactNode {
  const out: React.ReactNode[] = [];
  const children = node.children ?? [];
  for (let i = 0; i < children.length; i++) {
    const key = `${keyBase}.${i}`;
    if (children[i].role !== "list-item") {
      out.push(renderNode(children[i], key, on));
      continue;
    }
    // Items a format records with no list around them, such as a Word
    // document's, read as one list with the items that follow.
    const items: React.ReactNode[] = [];
    let end = i;
    for (; children[end]?.role === "list-item"; end++) {
      items.push(listItem(children[end], `${keyBase}.${end}`, on));
    }
    out.push(
      <ul key={key} className="list-disc pl-6" style={listStyle(children.slice(i, end))}>
        {items}
      </ul>,
    );
    i = end - 1;
  }
  return out;
}

function listStyle(items: readonly RenderNode[] = []): React.CSSProperties | undefined {
  return numberedList(items.map((item) => item.marker));
}

function listItem(node: RenderNode, key: string, on: Drawing): React.ReactNode {
  const props = leafProps(node, on);
  return (
    <li key={key} {...props} style={{ ...props.style, ...numberedItem(node.marker) }}>
      {pictureLines(node, "above", on)}
      {renderInline(node, on)}
      {pictureLines(node, "below", on)}
      {renderChildren(node, key, on)}
    </li>
  );
}

/** The pictures that stand above or below a node, each on a line of its own. */
function pictureLines(node: RenderNode, at: "above" | "below", on: Drawing): React.ReactNode {
  return on.pictures?.at
    .get(node)
    ?.[at].map((picture, i) => <PictureLine key={`${at}.${i}`} picture={picture} />);
}

/** The props of a block's element: its identity, with the class of its drawing. */
function blockProps(node: RenderNode, on: Drawing, className?: string): BlockElementProps {
  const own = node.blockId ? on.blocks?.propsFor(node.blockId) : undefined;
  return { ...own, className: cn(className, own?.className) || undefined };
}

/** The props of a leaf's element: those of its block, and its look. */
function leafProps(node: RenderNode, on: Drawing, className?: string): BlockElementProps {
  const { className: own, ...look } = textProps(node, on);
  return { ...blockProps(node, on, cn(className, own)), ...look };
}

/** How the document shows the text of a leaf. */
function textProps(node: RenderNode, on: Drawing): LookProps {
  const look = textLook(node.appearance, headingLevel(node) !== null, on.behind);
  const { className, ...drawn } = lookProps(look);
  return { className: cn(className, look.background && styles.groundText) || undefined, ...drawn };
}

/** The text of a cell, whose look is its own and not the cell's. */
function cellText(cell: RenderNode, on: Drawing): React.ReactNode {
  const text = renderInline(cell, on);
  const look = textProps(cell, on);
  return text !== null && look.style ? <div {...look}>{text}</div> : text;
}

/** A node, with the pictures that stand above and below it. */
function renderNode(node: RenderNode, key: string, on: Drawing): React.ReactNode {
  const drawn = drawNode(node, key, on);
  if (!on.pictures?.at.has(node)) return drawn;
  return (
    <React.Fragment key={key}>
      {pictureLines(node, "above", on)}
      {drawn}
      {pictureLines(node, "below", on)}
    </React.Fragment>
  );
}

function drawNode(node: RenderNode, key: string, on: Drawing): React.ReactNode {
  const role = node.role ?? "";

  // Structural containers.
  if (role === "document")
    return <React.Fragment key={key}>{renderChildren(node, key, on)}</React.Fragment>;
  if (role === "table") return <TableNode key={key} node={node} keyBase={key} on={on} />;
  if (role === "list") {
    const items = (node.children ?? []).map((c, i) => listItem(c, `${key}.${i}`, on));
    return node.ordered ? (
      <ol key={key} className="list-decimal pl-6" style={listStyle(node.children)}>
        {items}
      </ol>
    ) : (
      <ul key={key} className="list-disc pl-6" style={listStyle(node.children)}>
        {items}
      </ul>
    );
  }

  // Heading leaves.
  const hl = headingLevel(node);
  if (hl !== null) {
    const Tag = `h${Math.min(Math.max(hl, 1), 6)}` as keyof React.JSX.IntrinsicElements;
    return (
      <Tag key={key} {...leafProps(node, on, "font-semibold")}>
        {renderInline(node, on)}
      </Tag>
    );
  }

  // Code block.
  if (role === "code") {
    const { appearance: _, ...plain } = node;
    return (
      <pre key={key} {...leafProps(plain, on, "rounded bg-muted p-2 font-mono text-xs")}>
        <code>{node.runs?.map((r) => r.text ?? "").join("")}</code>
      </pre>
    );
  }

  // Other leaves (paragraph, caption, …): render inline runs, then any children.
  const inline = renderInline(node, on);
  const kids = (node.children ?? []).length > 0 ? renderChildren(node, key, on) : null;
  if (inline === null && kids === null) return null;
  return (
    <p key={key} {...leafProps(node, on, "whitespace-pre-wrap")}>
      {inline}
      {kids}
    </p>
  );
}

function TableNode({
  node,
  keyBase,
  on,
}: {
  node: RenderNode;
  keyBase: string;
  on: Drawing;
}): React.ReactElement {
  return (
    <div
      className={cn(styles.docTableBox, "mb-4")}
      role="region"
      aria-label={t("Table")}
      data-scroll-box="true"
      tabIndex={0}
    >
      <table className={styles.docTable}>
        <tbody>
          {(node.children ?? []).map((row, ri) => {
            const cells = row.children ?? [];
            const heads = cells.some(isHead) && cells.every((c) => isHead(c) || isBlank(c));
            return (
              <tr key={`${keyBase}.r${ri}`}>
                {cells.map((cell, ci) => {
                  const key = `${keyBase}.r${ri}.c${ci}`;
                  const Tag = isHead(cell) ? "th" : "td";
                  const color = cell.appearance?.cellBackground;
                  const ground = lookProps(drawLook({ background: color }));
                  const inside = { ...on, behind: groundOf(color) };
                  const look = cn(
                    styles.docCell,
                    heads && isBlank(cell) && styles.docCellAmongHeads,
                    ground.className,
                  );
                  return (
                    <Tag
                      key={key}
                      {...ground}
                      {...blockProps(cell, on, look)}
                      colSpan={cell.colSpan && cell.colSpan > 1 ? cell.colSpan : undefined}
                      rowSpan={cell.rowSpan && cell.rowSpan > 1 ? cell.rowSpan : undefined}
                    >
                      {pictureLines(cell, "above", inside)}
                      {cellText(cell, inside)}
                      {pictureLines(cell, "below", inside)}
                      {renderChildren(cell, key, inside)}
                    </Tag>
                  );
                })}
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

const isHead = (cell: RenderNode) => cell.header === true || cell.role === "table-header";

/** A cell of the document with nothing in it. */
const isBlank = (cell: RenderNode) => !cell.runs?.length && !cell.children?.length;

// renderInline turns a leaf's run sequence into nested React inline elements,
// driving the shared inlineSegments decoder through a small open/close stack so
// pcOpen/pcClose pairs become real <strong>/<em>/<a>/… and placeholders become
// <img>/labelled spans. A mark over the leaf's text is drawn in each stretch of
// text it covers, so one that crosses a bold word keeps the word bold. A mark on
// a code goes around what the code draws. Returns null for empty content.
function renderInline(node: RenderNode, on: Drawing): React.ReactNode {
  const segs = inlineSegments(node.runs);
  if (segs.length === 0) return null;
  const { blocks } = on;
  const pictures = on.pictures?.at.get(node)?.inText;
  const marks = blocks?.marksFor(node) ?? [];
  const marked = marks.length > 0 ? segmentText(textOf(segs), [...marks]) : [];
  const behind = groundOf(node.appearance?.background) ?? on.behind;
  const looks = placeLooks(node.runs, node.looks, headingLevel(node) !== null, behind);
  const nextLook = { index: 0 };

  interface Frame {
    type: string;
    attrs?: Record<string, string>;
    mark?: ResolvedSpan;
    children: React.ReactNode[];
  }
  const root: Frame = { type: "", children: [] };
  const stack: Frame[] = [root];
  let k = 0;
  let at = 0;
  const top = () => stack[stack.length - 1];
  const markOn = (id: string | undefined) =>
    id ? marks.find((m) => m.code === id && m.start === at) : undefined;
  const draw = (mark: ResolvedSpan | undefined, children: React.ReactNode, key: number) =>
    mark && blocks ? blocks.renderMark(mark, children, `m${key}`) : children;
  const closeFrame = () => {
    const frame = stack.pop()!;
    const key = k++;
    top().children.push(
      draw(frame.mark, inlineElement(frame.type, frame.attrs, frame.children, key), key),
    );
  };

  for (const seg of segs) {
    switch (seg.kind) {
      case "text":
        for (const piece of marks.length > 0
          ? piecesBetween(marked, at, at + seg.text.length)
          : [seg]) {
          const mark = "overlay" in piece ? piece.overlay : undefined;
          for (const { text, look } of cutByLook(piece.text, at, looks, nextLook)) {
            const key = k++;
            const read = draw(mark, <React.Fragment key={key}>{text}</React.Fragment>, key);
            top().children.push(
              look ? (
                <span key={`l${key}`} {...lookProps(look)}>
                  {read}
                </span>
              ) : (
                read
              ),
            );
          }
          at += piece.text.length;
        }
        break;
      case "open":
        stack.push({ type: seg.type, attrs: seg.attrs, mark: markOn(seg.id), children: [] });
        break;
      case "close":
        if (stack.length > 1) closeFrame();
        break;
      case "placeholder": {
        const key = k++;
        const own = seg.id ? pictures?.filter((p) => p.code === seg.id) : undefined;
        const drawn = own?.length
          ? own.map((p, i) => <DocumentPicture key={`${key}.${i}`} picture={p} />)
          : placeholderElement(seg, key);
        top().children.push(draw(markOn(seg.id), drawn, key));
        break;
      }
    }
  }
  // Close any unbalanced frames defensively.
  while (stack.length > 1) closeFrame();
  return root.children;
}

/** The text a leaf reads, which its marks are located over. */
function textOf(segs: readonly InlineSeg[]): string {
  let out = "";
  for (const seg of segs) if (seg.kind === "text") out += seg.text;
  return out;
}

/** The part of the marked text between two offsets. */
function piecesBetween(marked: readonly TextSegment[], from: number, to: number): TextSegment[] {
  const out: TextSegment[] = [];
  let at = 0;
  for (const piece of marked) {
    const text = piece.text.slice(Math.max(0, from - at), Math.max(0, to - at));
    at += piece.text.length;
    if (text) out.push({ ...piece, text });
  }
  return out;
}

function inlineElement(
  type: string,
  attrs: Record<string, string> | undefined,
  children: React.ReactNode[],
  key: number,
): React.ReactNode {
  if (type === "link:hyperlink") {
    const href = linkAddress(attrs?.href);
    // A new tab, so the page that shows the document stays, with what is open in it.
    const follow = href ? { href, target: "_blank", rel: "noopener noreferrer" } : undefined;
    return (
      <a key={key} title={attrs?.title} {...follow}>
        {children}
      </a>
    );
  }
  const Tag = INLINE_TAG[type];
  if (Tag) return <Tag key={key}>{children}</Tag>;
  // Unknown paired type: render its content without markup.
  return <React.Fragment key={key}>{children}</React.Fragment>;
}

/** A picture, or the text that stands for one the preview does not load. */
function Picture({
  address,
  alt,
  title,
}: {
  address: string | undefined;
  alt: string;
  title: string | undefined;
}): React.ReactElement {
  const resolve = React.useContext(ResolveImageContext);
  const src = ownBytes(address) ?? (address === undefined ? undefined : resolve?.(address));
  if (src) {
    return <img src={src} alt={alt} title={title} className="inline-block max-h-40" />;
  }
  return (
    <span
      role="img"
      aria-label={alt || CODE_KIND_WORDS.image}
      title={title}
      className="inline-flex items-center gap-1 rounded border border-border px-1 text-muted-foreground"
      data-picture-not-loaded="true"
    >
      <ImageIcon aria-hidden className="size-3.5 shrink-0" />
      {alt}
    </span>
  );
}

function placeholderElement(
  seg: Extract<InlineSeg, { kind: "placeholder" }>,
  key: number,
): React.ReactNode {
  if (seg.type === "media:image") {
    return (
      <Picture
        key={key}
        address={seg.attrs?.src}
        alt={seg.attrs?.alt ?? seg.display.name ?? ""}
        title={seg.attrs?.title}
      />
    );
  }
  // What the page shows for it as text, such as the number a field gives.
  if (seg.display.page !== undefined) {
    return <React.Fragment key={key}>{seg.display.page}</React.Fragment>;
  }
  if (seg.display.kind === "break") return <br key={key} />;
  // A variable / control placeholder: its human name, else the word for its
  // kind. A synthesized identifier or native data is never shown.
  const word = codeWord(seg.display);
  return (
    <span key={key} className="rounded bg-amber-500/15 px-1" title={word}>
      {word}
    </span>
  );
}
