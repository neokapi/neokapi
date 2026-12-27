// The two layouts of the app, chosen by the width of its window and by nothing
// else: a phone and a narrow split view have one column, and a wider window has
// two side by side. Every width here is in points.

/** The width from which a window has two columns. */
export const WIDE = 700;

/** The widest a single column of text and cards gets. */
export const READABLE = 720;

/** The classes that hold a scrolling column at READABLE, in the middle of its pane. */
export const readable = "w-full max-w-180 self-center";

export const isWide = (width: number) => width >= WIDE;

const between = (least: number, most: number, width: number) =>
  Math.round(Math.min(most, Math.max(least, width)));

/** The column of a list beside its detail. */
export const listColumn = (width: number) => between(320, 400, width * 0.38);

/** The column of the review deck beside the document. */
export const deckColumn = (width: number) => between(360, 480, width * 0.45);
