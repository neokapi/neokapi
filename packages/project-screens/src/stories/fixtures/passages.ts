// The KapiMart site as text, and a reader over it: what Decide's questions
// count, and the passages a host answers with when a place is opened. The
// places and the counts of the questions come from the same text, so a story
// shows the sentences its numbers claim.

import type { Passage, PassageAddress, PassageRole, PassageUnit } from "@neokapi/contract-types";
import { PassageRefused, type PassageRead } from "@neokapi/ui-primitives/passage";
import type { RuleReported } from "../../types";

type Line = [role: PassageRole, text: string];

const SITE: Record<string, { title: string; lines: Line[] }> = {
  "site/index.html": {
    title: "KapiMart",
    lines: [
      ["heading", "Sell to the people who already watch you"],
      ["paragraph", "Quickcast puts your products beside your stream, so nobody leaves to buy."],
      ["paragraph", "Visit our shop."],
      ["list_item", "Start a Quickcast in two minutes."],
      ["list_item", "Pay when you sell, and never before."],
      ["button", "Open your store"],
    ],
  },
  "site/products/index.html": {
    title: "Products",
    lines: [
      ["heading", "Go live"],
      ["paragraph", "Try Quick cast today."],
      ["paragraph", "A Quickcast runs in the browser. Your customers need no app and no account."],
      ["heading", "After the stream"],
      ["paragraph", "Each Quickcast stays in your store for thirty days."],
      ["paragraph", "Quick cast keeps the questions people asked, with your answers beside them."],
      ["paragraph", "Export a Quickcast as a video, or as a page of its own."],
    ],
  },
  "site/products/plans.html": {
    title: "Plans",
    lines: [
      ["heading", "Choose a plan"],
      ["paragraph", "Every plan includes one Quickcast a week."],
      ["paragraph", "The business plan adds a second host to each Quickcast."],
      ["paragraph", "Move between plans whenever you like."],
    ],
  },
  "site/help/streaming.html": {
    title: "Help with streaming",
    lines: [
      ["heading", "Before you start"],
      ["paragraph", "Close other tabs, then open Quickcast from the menu."],
      ["paragraph", "Quickcast asks for your camera and your microphone once."],
      ["heading", "When something goes wrong"],
      ["paragraph", "If QuickCast stops, reload the page. Your customers wait for you."],
      ["paragraph", "Quickcast tells you which connection dropped."],
      ["paragraph", "A second Quick cast can start while the first one is saved."],
    ],
  },
  "site/about.html": {
    title: "About us",
    lines: [
      ["heading", "Who we are"],
      ["paragraph", "Our business plan."],
      ["paragraph", "We run Quickcast from two offices and a barn."],
      ["paragraph", "Every business we work with began as a shop on one street."],
      ["paragraph", "Write to us about Quickcast, and a person answers."],
    ],
  },
};

const blockOf = (i: number) => `p${i + 1}`;

/** Every block of the site that writes one of the words, as a check reports it. */
export function reportedIn(...words: string[]): RuleReported {
  const places = Object.entries(SITE).flatMap(([doc, { lines }]) =>
    lines.flatMap(([, text], i): PassageAddress[] => {
      const said = words
        .map((w) => ({ w, at: text.indexOf(w) }))
        .filter(({ at }) => at >= 0)
        .sort((a, b) => a.at - b.at)[0];
      return said ? [{ doc, block: blockOf(i), words: said.w }] : [];
    }),
  );
  return { blocks: places.length, places: places.slice(0, 10) };
}

/** Reads a place of the KapiMart site, in its section. */
export const readKapiMart: PassageRead = async ({ ref }) => {
  const page = SITE[ref.doc];
  const at = page?.lines.findIndex((_, i) => blockOf(i) === ref.block) ?? -1;
  if (!page || at < 0) {
    throw new PassageRefused({
      code: "not_found",
      field: page ? "block" : "doc",
      message: "not found",
    });
  }
  const isHeading = ([role]: Line) => role === "heading";
  const from = page.lines
    .slice(0, at + 1)
    .map(isHeading)
    .lastIndexOf(true);
  const next = page.lines.findIndex((l, i) => i > from && isHeading(l));
  const to = next < 0 ? page.lines.length : next;
  const said = ref.words ? page.lines[at][1].indexOf(ref.words) : -1;
  return {
    schema: "kapi.passage/v1",
    ref,
    ...(ref.words
      ? {
          words:
            said < 0
              ? { found: false }
              : {
                  found: true,
                  count: 1,
                  span: {
                    kind: "range",
                    start: { run: 0, offset: said },
                    end: { run: 0, offset: said + ref.words.length },
                  },
                },
        }
      : {}),
    document: { doc: ref.doc, title: page.title, format: "html", language: "en" },
    container: {
      kind: "section",
      title: page.lines[from][1],
      more_before: from > 0,
      more_after: to < page.lines.length,
    },
    units: page.lines.slice(from, to).map(([role, text], i): PassageUnit => ({
      ref: { doc: ref.doc, block: blockOf(from + i) },
      role,
      ...(role === "heading" ? { level: from + i === 0 ? 1 : 2 } : {}),
      source: { rev: "r:0a1b2c3d4e5f6071", runs: [{ text }] },
    })),
    rung: "laid_out",
    ladder: [
      { rung: "live", reached: false, why: "no_component" },
      { rung: "rendered", reached: false, why: "no_copy" },
      { rung: "laid_out", reached: true },
      { rung: "neighbours", reached: true },
    ],
    marks: [],
  } satisfies Passage;
};
