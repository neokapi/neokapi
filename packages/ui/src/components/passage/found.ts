import * as React from "react";

/** The name the found words are highlighted under (`::highlight` in the styles). */
const FOUND = "passage-found";

/**
 * The text nodes of `el` that are content: a chip's label says what a code is,
 * and a character reference is drawn as its characters.
 */
function textNodes(el: Element): Text[] {
  const nodes: Text[] = [];
  const walk = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
  for (let node = walk.nextNode(); node; node = walk.nextNode()) {
    if (!node.parentElement?.closest("[data-inline-code]:not([data-characters])")) {
      nodes.push(node as Text);
    }
  }
  return nodes;
}

const SOFT_HYPHENS = /\u00ad/g;

/**
 * Text as a reader types it: in lower case, one plain space for any white space,
 * and no soft hyphen. Whoever searched the document reads it so (passage.AsSeen).
 */
const asSeen = (text: string) =>
  text.toLowerCase().replace(SOFT_HYPHENS, "").replace(/\s+/g, " ").trim();

/** What the nodes say as a reader types it, and where each letter of that is drawn. */
function drawnAs(nodes: readonly Text[]) {
  let said = "";
  const drawn: { node: Text; start: number; end: number }[] = [];
  for (const node of nodes) {
    let end = 0;
    for (const letter of node.data) {
      const start = end;
      end += letter.length;
      const space = /\s/.test(letter);
      if (letter === "\u00ad" || (space && said.endsWith(" "))) continue;
      const as = space ? " " : letter.toLowerCase();
      said += as;
      for (let i = 0; i < as.length; i++) drawn.push({ node, start, end });
    }
  }
  return { said, drawn };
}

/**
 * Where the texts drawn in `root` say `words`, however the two are written. An
 * inline code has no text, so the words can go on across it, as they do for
 * whoever searched the document.
 */
export function foundRanges(root: Element, words: string): Range[] {
  const wanted = asSeen(words);
  if (!wanted) return [];
  const ranges: Range[] = [];
  for (const el of root.querySelectorAll("[data-passage-side]")) {
    const nodes = textNodes(el);
    if (!asSeen(nodes.map((n) => n.data).join("")).includes(wanted)) continue;
    const { said, drawn } = drawnAs(nodes);
    for (let i = said.indexOf(wanted); i >= 0; i = said.indexOf(wanted, i + wanted.length)) {
      const first = drawn[i]!;
      const last = drawn[i + wanted.length - 1]!;
      const range = document.createRange();
      range.setStart(first.node, first.start);
      range.setEnd(last.node, last.end);
      ranges.push(range);
    }
  }
  return ranges;
}

/**
 * Fills the words a document was searched for, in each text of it. The browser
 * paints them over the text, so the text and its marks are drawn as they are
 * without a search. A browser that cannot shows the texts it found, unfilled.
 */
export function useFoundWords(root: () => Element | null | undefined, words: string | undefined) {
  // The text on screen can change with any drawing of it.
  React.useEffect(() => {
    if (!words || typeof Highlight === "undefined" || !CSS.highlights) return;
    const el = root();
    const ranges = el ? foundRanges(el, words) : [];
    if (ranges.length === 0) return;
    const found = CSS.highlights.get(FOUND) ?? new Highlight();
    for (const range of ranges) found.add(range);
    CSS.highlights.set(FOUND, found);
    return () => {
      for (const range of ranges) found.delete(range);
    };
  });
}
