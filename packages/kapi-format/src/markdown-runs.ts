/**
 * Reads a run sequence written in Markdown as the document reads: paragraphs
 * with hard-wrapped lines joined, headings, lists and fenced code, and inline
 * code, emphasis and links. A surface draws the result with its own
 * components, on the web or on a phone.
 *
 * The runs are projected through a declared {@link RunSpec}: text runs carry
 * the Markdown, and every other kind (a placeholder, a paired code's two ends,
 * a subblock, a plural or select) becomes an atom the reader keeps in place.
 * The Markdown syntax is read over the text alone, so a placeholder inside
 * emphasis stays inside it and no run is dropped.
 */

import type { Run } from "./block.ts";
import { projectRuns, type RunSpec } from "./run-projection.ts";

/** The kinds of run an atom stands for: every kind but text, and unknown. */
export type MarkdownAtomKind =
  | "ph"
  | "pcOpen"
  | "pcClose"
  | "sub"
  | "plural"
  | "select"
  | "unknown";

/** One piece of inline content. */
export type MarkdownInline =
  | { t: "text"; text: string }
  /** A code span. Its text is literal; it may hold atoms. */
  | { t: "code"; children: MarkdownInline[] }
  | { t: "strong"; children: MarkdownInline[] }
  | { t: "em"; children: MarkdownInline[] }
  | { t: "link"; href: string; children: MarkdownInline[] }
  /** A run that is not text, kept where it stood. */
  | { t: "run"; kind: MarkdownAtomKind; run: Run };

/** One block of the reading. */
export type MarkdownBlock =
  | { t: "paragraph"; inlines: MarkdownInline[] }
  | { t: "heading"; level: number; inlines: MarkdownInline[] }
  | { t: "list"; ordered: boolean; items: MarkdownInline[][] }
  /** A fenced code block, its lines kept as they are. */
  | { t: "code"; inlines: MarkdownInline[] };

type Segment = { t: "text"; text: string } | { t: "atom"; kind: MarkdownAtomKind; run: Run };

const atom =
  (kind: MarkdownAtomKind) =>
  (run: Run): Segment => ({ t: "atom", kind, run });

const SEGMENTS: RunSpec<Run, Segment> = {
  text: (r) => ({ t: "text", text: r.text }),
  ph: atom("ph"),
  pcOpen: atom("pcOpen"),
  pcClose: atom("pcClose"),
  sub: atom("sub"),
  plural: atom("plural"),
  select: atom("select"),
  fallback: () => ({ t: "atom", kind: "unknown", run: { text: "" } }),
};

// Each atom stands in the text as one character from the Private Use Area,
// so the Markdown reader passes over it as it would a letter.
const PUA_START = 0xe000;
const PUA_END = 0xf8ff;
const PUA_RE = /[-]/;

function encode(segments: readonly Segment[]): { text: string; atoms: Segment[] } | null {
  let text = "";
  const atoms: Segment[] = [];
  for (const seg of segments) {
    if (seg.t === "text") {
      if (PUA_RE.test(seg.text)) return null;
      text += seg.text;
    } else {
      if (PUA_START + atoms.length > PUA_END) return null;
      text += String.fromCharCode(PUA_START + atoms.length);
      atoms.push(seg);
    }
  }
  return { text, atoms };
}

/** Splits text into text pieces and the atoms it encodes. */
function literal(s: string, atoms: readonly Segment[]): MarkdownInline[] {
  const out: MarkdownInline[] = [];
  let buf = "";
  for (const ch of s) {
    const code = ch.charCodeAt(0);
    const a = code >= PUA_START && code <= PUA_END ? atoms[code - PUA_START] : undefined;
    if (a?.t === "atom") {
      if (buf) out.push({ t: "text", text: buf });
      buf = "";
      out.push({ t: "run", kind: a.kind, run: a.run });
    } else {
      buf += ch;
    }
  }
  if (buf) out.push({ t: "text", text: buf });
  return out;
}

const WORD = /[\p{L}\p{N}]/u;
const ESCAPABLE = "\\`*_[]()#+-.!";

/** Reads inline Markdown: code spans, strong and plain emphasis, links. */
function inline(s: string, atoms: readonly Segment[]): MarkdownInline[] {
  const out: MarkdownInline[] = [];
  let buf = "";
  const flush = () => {
    if (buf) out.push(...literal(buf, atoms));
    buf = "";
  };
  let i = 0;
  while (i < s.length) {
    const c = s[i];
    if (c === "\\" && i + 1 < s.length && ESCAPABLE.includes(s[i + 1])) {
      buf += s[i + 1];
      i += 2;
      continue;
    }
    if (c === "`") {
      let n = 1;
      while (s[i + n] === "`") n++;
      const fence = "`".repeat(n);
      const end = s.indexOf(fence, i + n);
      if (end > i + n) {
        flush();
        let body = s.slice(i + n, end);
        if (body.length > 2 && body.startsWith(" ") && body.endsWith(" ")) body = body.slice(1, -1);
        out.push({ t: "code", children: literal(body, atoms) });
        i = end + n;
        continue;
      }
      buf += fence;
      i += n;
      continue;
    }
    if ((c === "*" || c === "_") && s[i + 1] === c) {
      const delim = c + c;
      const end = s.indexOf(delim, i + 2);
      const body = end > i + 2 ? s.slice(i + 2, end) : "";
      if (body && !/^\s|\s$/.test(body)) {
        flush();
        out.push({ t: "strong", children: inline(body, atoms) });
        i = end + 2;
        continue;
      }
    } else if (c === "*" || c === "_") {
      const before = i > 0 ? s[i - 1] : "";
      const opens = c === "*" || !WORD.test(before);
      const end = opens ? closing(s, c, i + 1) : -1;
      if (end > i + 1) {
        flush();
        out.push({ t: "em", children: inline(s.slice(i + 1, end), atoms) });
        i = end + 1;
        continue;
      }
    } else if (c === "[") {
      const close = s.indexOf("]", i + 1);
      if (close > i + 1 && s[close + 1] === "(") {
        const end = s.indexOf(")", close + 2);
        const href = end > close + 2 ? s.slice(close + 2, end) : "";
        if (href && !/\s/.test(href)) {
          flush();
          out.push({ t: "link", href, children: inline(s.slice(i + 1, close), atoms) });
          i = end + 1;
          continue;
        }
      }
    }
    buf += c;
    i++;
  }
  flush();
  return out;
}

/** The index of the delimiter that closes plain emphasis opened before `from`, or -1. */
function closing(s: string, c: string, from: number): number {
  if (from >= s.length || /\s/.test(s[from])) return -1;
  for (let j = from + 1; j < s.length; j++) {
    if (s[j] !== c || /\s/.test(s[j - 1]) || s[j + 1] === c) continue;
    if (c === "_" && j + 1 < s.length && WORD.test(s[j + 1])) continue;
    return j;
  }
  return -1;
}

const FENCE = /^\s*(```|~~~)/;
const HEADING = /^(#{1,6})\s+(.*?)\s*#*\s*$/;
const ITEM = /^\s*([-*+]|\d+[.)])\s+(.*)$/;

/**
 * Reads runs written in Markdown into blocks. Returns null when the runs
 * cannot be read this way (their text already holds Private Use Area
 * characters, or they hold more atoms than that area has room for); the
 * surface then draws the runs as they are.
 */
export function markdownBlocks(runs: readonly Run[]): MarkdownBlock[] | null {
  const encoded = encode(projectRuns(runs, SEGMENTS));
  if (!encoded) return null;
  const { text, atoms } = encoded;
  const blocks: MarkdownBlock[] = [];
  let para: string[] = [];
  let list: { ordered: boolean; items: string[] } | null = null;

  const endPara = () => {
    if (para.length) blocks.push({ t: "paragraph", inlines: inline(para.join(" "), atoms) });
    para = [];
  };
  const endList = () => {
    if (list) {
      blocks.push({
        t: "list",
        ordered: list.ordered,
        items: list.items.map((item) => inline(item, atoms)),
      });
    }
    list = null;
  };

  const lines = text.split(/\r?\n/);
  for (let n = 0; n < lines.length; n++) {
    const line = lines[n];
    if (line.trim() === "") {
      endPara();
      endList();
      continue;
    }
    if (FENCE.test(line)) {
      endPara();
      endList();
      const body: string[] = [];
      for (n++; n < lines.length && !FENCE.test(lines[n]); n++) body.push(lines[n]);
      blocks.push({ t: "code", inlines: literal(body.join("\n"), atoms) });
      continue;
    }
    const heading = HEADING.exec(line);
    if (heading) {
      endPara();
      endList();
      blocks.push({ t: "heading", level: heading[1].length, inlines: inline(heading[2], atoms) });
      continue;
    }
    const item = ITEM.exec(line);
    if (item) {
      endPara();
      const ordered = /\d/.test(item[1]);
      if (!list || list.ordered !== ordered) {
        endList();
        list = { ordered, items: [] };
      }
      list.items.push(item[2].trim());
      continue;
    }
    if (list) {
      // A wrapped line continues the item above it.
      const items: string[] = list.items;
      items[items.length - 1] += ` ${line.trim()}`;
      continue;
    }
    para.push(line.trim());
  }
  endPara();
  endList();
  return blocks;
}
