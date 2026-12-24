// The words a reader has selected in a text, named the way an address names
// them: the words, and which time the text says them.

/** Exact words of a text. */
export interface ChosenWords {
  words: string;
  /** Which time the text says them, counted from 1. Absent when it says them once. */
  occurrence?: number;
}

/**
 * What `drawn` says, and where the part that `range` covers begins and ends in
 * it. An inline code has no text of its own, so its chip counts for nothing.
 */
function coveredBy(range: Range, drawn: Element): { says: string; start: number; end: number } {
  const nodes = document.createTreeWalker(drawn, NodeFilter.SHOW_TEXT, (node) =>
    node.parentElement?.closest("[data-inline-code]")
      ? NodeFilter.FILTER_REJECT
      : NodeFilter.FILTER_ACCEPT,
  );
  let says = "";
  let start = -1;
  let end = -1;
  for (let node = nodes.nextNode(); node; node = nodes.nextNode()) {
    const { data, length } = node as Text;
    const at = says.length;
    if (range.intersectsNode(node)) {
      const from = node === range.startContainer ? range.startOffset : 0;
      const to = node === range.endContainer ? range.endOffset : length;
      if (start < 0) start = at + from;
      end = at + to;
    }
    says += data;
  }
  return { says, start, end };
}

/** How often `text` says `words`, and where each begins. One does not reach into the next. */
function sayings(text: string, words: string): number[] {
  const starts: number[] = [];
  for (let at = text.indexOf(words); at >= 0; at = text.indexOf(words, at + words.length)) {
    starts.push(at);
  }
  return starts;
}

/**
 * The words selected in `drawn`, which draws `text`. Nothing when the selection
 * is empty or reaches out of it, and when the words cannot be named: the text is
 * drawn as other than it is, or the selection starts inside an earlier saying of
 * the same words.
 */
export function chosenWords(
  drawn: Element | null | undefined,
  text: string,
  selection: Selection | null,
): ChosenWords | undefined {
  if (!drawn || !selection || selection.rangeCount === 0 || selection.isCollapsed) return undefined;
  const range = selection.getRangeAt(0);
  if (!drawn.contains(range.startContainer) || !drawn.contains(range.endContainer)) {
    return undefined;
  }
  const { says, start, end } = coveredBy(range, drawn);
  if (start < 0 || says !== text) return undefined;
  const covered = text.slice(start, end);
  const words = covered.trim();
  if (!words) return undefined;
  const all = sayings(text, words);
  const which = all.indexOf(start + covered.indexOf(words));
  if (which < 0) return undefined;
  return all.length === 1 ? { words } : { words, occurrence: which + 1 };
}
