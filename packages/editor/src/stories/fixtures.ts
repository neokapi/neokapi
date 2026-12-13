/**
 * Fixtures the block-view stories share: inline codes as the runs a reader
 * produces, run samples built from them, and term matches.
 */

import type { Run } from "@neokapi/kapi-format";
import type { SpanInfo } from "@neokapi/ui-primitives";
import { codeSpans } from "../editorText";
import type { EditorTermMatch } from "../model";

// ---------------------------------------------------------------------------
// Inline codes, as the runs a reader produces
// ---------------------------------------------------------------------------

/** A paired code: its opening and closing halves share an id. */
export function pair(
  id: string,
  type: string,
  open: string,
  close: string,
  equiv: string,
): [Run, Run] {
  return [
    { pcOpen: { id, type, data: open, equiv } },
    { pcClose: { id, type, data: close, equiv } },
  ];
}

/** Runs from text and codes in order: a string is a text run. */
export function runsOf(...parts: Array<string | Run>): Run[] {
  return parts.map((part) => (typeof part === "string" ? { text: part } : part));
}

/** The chip a single code run renders as, for stories of the chip primitives. */
export function chip(run: Run): SpanInfo {
  return codeSpans([run])[0];
}

export const [boldOpen, boldClose] = pair("1", "fmt:bold", "<b>", "</b>", "b");
export const [italicOpen, italicClose] = pair("2", "fmt:italic", "<i>", "</i>", "i");
export const [linkOpen, linkClose] = pair(
  "3",
  "link:hyperlink",
  '<a href="https://example.com">',
  "</a>",
  "a",
);
export const [codeOpen, codeClose] = pair("4", "fmt:code", "<code>", "</code>", "code");
export const lineBreak: Run = {
  ph: { id: "5", type: "struct:break", data: "<br/>", equiv: "br" },
};
export const imgTag: Run = {
  ph: { id: "6", type: "media:image", data: '<img src="logo.png"/>', equiv: "img" },
};

// A type no vocabulary pack defines. The registry derives its chip label from
// the type name, so this renders "widget>" / "/widget" rather than "?>" / "/?".
// The same pair exists in the kapi kit's fixtures: both kits import one
// registry, so the chip must read the same in both Storybooks.
export const [unknownOpen, unknownClose] = pair(
  "9",
  "custom:widget",
  "<widget>",
  "</widget>",
  "widget",
);
export const [underlineOpen, underlineClose] = pair("7", "fmt:underline", "<u>", "</u>", "u");
export const [strikeOpen, strikeClose] = pair("8", "fmt:strikethrough", "<s>", "</s>", "s");
export const [supOpen, supClose] = pair("9", "fmt:superscript", "<sup>", "</sup>", "sup");

// Markdown-style codes (semantic types, delimiter data)
export const [mdBoldOpen, mdBoldClose] = pair("1", "bold", "**", "**", "b");
export const [mdItalicOpen, mdItalicClose] = pair("2", "italic", "*", "*", "i");
export const [mdCodeOpen, mdCodeClose] = pair("3", "code", "`", "`", "code");
export const [mdLinkOpen, mdLinkClose] = pair("4", "link", "[", "](https://docs.example.com)", "a");

// ---------------------------------------------------------------------------
// Run samples
// ---------------------------------------------------------------------------

/** "Click <b>here</b> to continue" */
export const simpleBoldRuns = runsOf("Click ", boldOpen, "here", boldClose, " to continue");

/** "Visit <a>our website</a> for <i>more info</i>" */
export const linkAndItalicRuns = runsOf(
  "Visit ",
  linkOpen,
  "our website",
  linkClose,
  " for ",
  italicOpen,
  "more info",
  italicClose,
);

/** "Use <code>kapi init</code> to set up" */
export const codeInlineRuns = runsOf("Use ", codeOpen, "kapi init", codeClose, " to set up");

/** "First line<br/>Second line" */
export const lineBreakRuns = runsOf("First line", lineBreak, "Second line");

/** All tag types in one segment */
export const richRuns = runsOf(
  boldOpen,
  "Bold",
  boldClose,
  " and ",
  italicOpen,
  "italic",
  italicClose,
  " with ",
  linkOpen,
  "a link",
  linkClose,
  " plus ",
  codeOpen,
  "code",
  codeClose,
  " and ",
  lineBreak,
);

/** Markdown: "Click **here** to *learn more*" */
export const mdFormattingRuns = runsOf(
  "Click ",
  mdBoldOpen,
  "here",
  mdBoldClose,
  " to ",
  mdItalicOpen,
  "learn more",
  mdItalicClose,
);

/** Markdown: "Run `kapi init` and visit [docs](url)" */
export const mdRichRuns = runsOf(
  "Run ",
  mdCodeOpen,
  "kapi init",
  mdCodeClose,
  " and visit ",
  mdLinkOpen,
  "docs",
  mdLinkClose,
);

// ---------------------------------------------------------------------------
// Term match samples
// ---------------------------------------------------------------------------

export const sampleTermMatches: EditorTermMatch[] = [
  {
    source_term: "localization",
    target_terms: ["localisation", "adaptation"],
    domain: "i18n",
    status: "preferred",
    start: 0,
    end: 12,
  },
  {
    source_term: "content memory",
    target_terms: ["m\u00e9moire de traduction"],
    domain: "i18n",
    status: "approved",
    start: 20,
    end: 38,
  },
  {
    source_term: "term",
    target_terms: ["terme"],
    domain: "linguistics",
    status: "admitted",
    start: 44,
    end: 48,
  },
];

export const deprecatedTermMatch: EditorTermMatch = {
  source_term: "internationalization",
  target_terms: [],
  domain: "i18n",
  status: "deprecated",
  start: 0,
  end: 20,
};
