import {
  $createRangeSelection,
  $getRoot,
  $getSelection,
  $isRangeSelection,
  $setSelection,
  type PointType,
} from "lexical";
import type { SpanInfo } from "../../types/span";
import { $createTagChipNode } from "./TagChipNode";

/** Moves the cursor to a point, where the next node goes in. */
function $cursorAt({ key, offset, type }: Pick<PointType, "key" | "offset" | "type">) {
  const cursor = $createRangeSelection();
  cursor.anchor.set(key, offset, type);
  cursor.focus.set(key, offset, type);
  $setSelection(cursor);
  return cursor;
}

/**
 * Puts one code, or the two halves of a pair, where the person is in the text,
 * and at its end when they have not been in it. The halves go around the words
 * that are selected, and the codes among those stay. With nothing selected the
 * cursor ends up between them. Call it in an update of the editor.
 */
export function $placeCodes(codes: readonly [SpanInfo] | readonly [SpanInfo, SpanInfo]): void {
  const now = $getSelection();
  const selection = $isRangeSelection(now) ? now : $getRoot().selectEnd();
  const backward = selection.isBackward();
  const [start, end] = (
    backward ? [selection.focus, selection.anchor] : [selection.anchor, selection.focus]
  ).map(({ key, offset, type }) => ({ key, offset, type }));
  const [first, last] = codes;
  if (!last) {
    $cursorAt(first.span_type === "opening" ? start : end).insertNodes([$createTagChipNode(first)]);
    return;
  }
  const open = $createTagChipNode(first);
  const close = $createTagChipNode(last);
  if (selection.isCollapsed()) {
    selection.insertNodes([open, close]);
    open.selectNext(0, 0);
    return;
  }
  // The end first: what stands before it keeps its place.
  $cursorAt(end).insertNodes([close]);
  $cursorAt(start).insertNodes([open]);
  close.selectNext(0, 0);
}
