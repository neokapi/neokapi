/** Words the reader selected in one of the two texts of a translation. */
export interface ChosenText {
  side: "source" | "edition";
  words: string;
}

const SIDE = "[data-passage-side]";

/** The text a node is in, where that text is the one under review. */
function textOf(node: Node, root: Element): HTMLElement | undefined {
  const at = node instanceof Element ? node : node.parentElement;
  const text = at?.closest<HTMLElement>(SIDE);
  if (!text || !root.contains(text)) return undefined;
  // In the document only the place is under review, and not the text around it.
  const unit = text.closest("[data-passage-unit]");
  return !unit || unit.matches("[data-passage-place]") ? text : undefined;
}

/**
 * The words selected in the source or in the translation under review, without
 * the inline codes among them. Nothing where the selection is empty or reaches
 * past one text.
 */
export function chosenText(root: Element | null): ChosenText | undefined {
  const selection = window.getSelection();
  if (!root || !selection || selection.rangeCount === 0 || selection.isCollapsed) return undefined;
  const range = selection.getRangeAt(0);
  const text = textOf(range.startContainer, root);
  if (!text || textOf(range.endContainer, root) !== text) return undefined;
  const cut = range.cloneContents();
  for (const code of cut.querySelectorAll("[data-inline-code]")) code.remove();
  const words = cut.textContent?.trim();
  if (!words) return undefined;
  return { side: text.dataset.passageSide === "source" ? "source" : "edition", words };
}
