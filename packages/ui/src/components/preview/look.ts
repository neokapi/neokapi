// look: how a document's own colours, sizes and edges are drawn.
//
// What to draw comes from `drawLook` in @neokapi/kapi-format, which the phone
// shares. Here it becomes the props of an element. A colour is given for both
// themes, and the style sheet's `color-scheme` picks one.

import { LOOK_SCALE, type DrawnLook, type ThemedColor } from "@neokapi/kapi-format";
import type * as React from "react";
import styles from "./FormatPreview.module.css";

/** The props of an element that is drawn the way its document shows it. */
export interface LookProps {
  className?: string;
  style?: React.CSSProperties;
  /** Whether the element has a background of the document's, for a style sheet. */
  "data-look"?: "ground" | "text";
}

const byTheme = ({ light, dark }: ThemedColor) => `light-dark(${light}, ${dark})`;

/** The props that draw a look, and none for a text with no look of its own. */
export function lookProps({ align, color, background, size }: DrawnLook): LookProps {
  if (!align && !color && !background && !size) return {};
  const style: Record<string, string> = {};
  if (align) style.textAlign = align;
  if (size) style.fontSize = `${LOOK_SCALE[size]}em`;
  if (color) style["--look-ink"] = byTheme(color);
  if (background) style["--look-ground"] = byTheme(background);
  const className = [color && styles.ink, background && styles.ground].filter(Boolean).join(" ");
  return {
    ...(className ? { className } : {}),
    style,
    "data-look": background ? "ground" : "text",
  };
}
