// The number of a list item, drawn as the document has it. A list of a document
// can start at any number, and a preview often shows only a part of it, so no
// number is counted here.
import type * as React from "react";

/** The style of an item with the number `marker`, and none for one with a bullet. */
export function numberedItem(marker: string | undefined): React.CSSProperties | undefined {
  return marker ? { listStyleType: JSON.stringify(`${marker}\u00a0`) } : undefined;
}

/** The style of a list around items with these numbers: a long one needs more room. */
export function numberedList(
  markers: readonly (string | undefined)[],
): React.CSSProperties | undefined {
  const longest = Math.max(...markers.map((m) => m?.length ?? 0));
  return longest > 3 ? { paddingInlineStart: `${longest + 1}ch` } : undefined;
}
