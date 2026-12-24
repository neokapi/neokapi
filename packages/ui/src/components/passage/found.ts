import * as React from "react";

/** The name the found words are highlighted under (`::highlight` in the styles). */
const FOUND = "passage-found";

/** The text nodes of `el` that are content. A chip's label says what a code is. */
function textNodes(el: Element): Text[] {
  const nodes: Text[] = [];
  const walk = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
  for (let node = walk.nextNode(); node; node = walk.nextNode()) {
    if (!node.parentElement?.closest("[data-inline-code]")) nodes.push(node as Text);
  }
  return nodes;
}

/**
 * Where the texts drawn in `root` say `words`, in upper or lower case. An inline
 * code has no text, so the words can go on across it, as they do for whoever
 * searched the document.
 */
export function foundRanges(root: Element, words: string): Range[] {
  const wanted = words.trim().toLowerCase();
  if (!wanted) return [];
  const ranges: Range[] = [];
  for (const el of root.querySelectorAll("[data-passage-side]")) {
    const nodes = textNodes(el);
    const said = nodes.map((n) => n.data).join("");
    const lower = said.toLowerCase();
    // A few letters change their length with their case, and the places with it.
    if (lower.length !== said.length) continue;
    const at = (offset: number, end: boolean): [Text, number] => {
      let left = offset;
      for (const node of nodes) {
        if (left < node.length || (end && left === node.length)) return [node, left];
        left -= node.length;
      }
      const last = nodes[nodes.length - 1]!;
      return [last, last.length];
    };
    for (let i = lower.indexOf(wanted); i >= 0; i = lower.indexOf(wanted, i + wanted.length)) {
      const range = document.createRange();
      range.setStart(...at(i, false));
      range.setEnd(...at(i + wanted.length, true));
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
