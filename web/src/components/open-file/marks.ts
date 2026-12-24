// What the engine marked on a document, listed for the panel beside it. The
// document draws the same spans, so the list and the page cannot differ.

import {
  isKeyedFormat,
  type ContentNode,
  type ContentTree,
  type OverlaySpan,
  type RenderNode,
} from "@neokapi/ui-primitives/preview";

/** One marked span and the block it is in. */
export interface Mark {
  block: string;
  text: string;
  props: Readonly<Record<string, string>>;
}

export interface Marks {
  /** The uses of each term, by the term's own name. */
  terms: ReadonlyMap<string, Mark[]>;
  findings: Mark[];
}

/**
 * The blocks the page draws. A keyed file is drawn whole. Any other leaves out
 * text that is not on its page, such as a Word file's title property.
 */
function drawnBlocks(tree: ContentTree): ReadonlySet<string> | undefined {
  if (!tree.render || isKeyedFormat(tree.format)) return undefined;
  const ids = new Set<string>();
  const visit = (node: RenderNode) => {
    if (node.blockId) ids.add(node.blockId);
    node.children?.forEach(visit);
  };
  visit(tree.render);
  return ids;
}

export function collectMarks(tree: ContentTree): Marks {
  const drawn = drawnBlocks(tree);
  const terms = new Map<string, Mark[]>();
  const findings: Mark[] = [];
  const mark = (block: string, span: OverlaySpan): Mark => ({
    block,
    text: span.text ?? "",
    props: span.props ?? {},
  });
  const visit = (node: ContentNode) => {
    if (node.kind === "block" && node.id && (!drawn || drawn.has(node.id))) {
      for (const overlay of node.overlays ?? []) {
        if (overlay.side !== "source") continue;
        for (const span of overlay.spans) {
          const m = mark(node.id, span);
          if (overlay.type === "term") {
            const name = m.props.term ?? m.text;
            terms.set(name, [...(terms.get(name) ?? []), m]);
          } else if (overlay.type === "qa") {
            findings.push(m);
          }
        }
      }
    }
    node.children?.forEach(visit);
  };
  tree.root.forEach(visit);
  return { terms, findings };
}
