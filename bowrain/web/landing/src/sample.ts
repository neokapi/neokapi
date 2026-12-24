import type { ContentTree, PreviewHighlights } from "@neokapi/ui-primitives/preview";

// The sample project the page follows: one help page of a made-up company, and
// the places its wording reaches. This is document content, so it is data and
// stays out of the string catalogs: a translated front page still shows an
// English document and its Norwegian translation.

type Block = ContentTree["root"][number];

/** A paragraph or heading, with its Norwegian text when it has one. */
function block(id: string, type: "heading" | "text", source: string, nb?: string): Block {
  return {
    kind: "block",
    id,
    type,
    source: [{ text: source }],
    ...(nb ? { targets: { nb: [{ text: nb }] } } : {}),
  };
}

/** A markdown document holding the given blocks. */
export function page(...root: Block[]): ContentTree {
  return {
    format: "markdown",
    root,
    stats: { layers: 0, groups: 0, blocks: root.length, data: 0, media: 0, runs: root.length },
  };
}

/** Marks `words` in a block's text on one side, the way a finding addresses it. */
export function mark(
  tree: ContentTree,
  id: string,
  words: string,
  label: string,
  tone: "destructive" | "warning" | "muted",
  side: "source" | "nb" = "source",
): PreviewHighlights {
  const node = tree.root.find((n) => n.id === id);
  const runs = side === "source" ? node?.source : node?.targets?.[side];
  const at = (runs?.[0]?.text ?? "").indexOf(words);
  if (at < 0) throw new Error(`sample: ${JSON.stringify(words)} is not in block ${id} (${side})`);
  return {
    [id]: [
      {
        side,
        anchor: {
          kind: "range",
          start: { run: 0, offset: at },
          end: { run: 0, offset: at + words.length },
        },
        tone,
        label,
      },
    ],
  };
}

export const TITLE = block("title", "heading", "Billing", "Fakturering");
export const DRAFTED = block("invoices", "text", "Login to see your invoices, then download them.");
export const DECIDED = block(
  "invoices",
  "text",
  "Sign in to see your invoices, then download them.",
  "Logg på for å se fakturaene dine, og last dem ned.",
);
export const RECEIPT = block(
  "receipt",
  "text",
  "Every member gets a receipt by email.",
  "Alle medlemmer får kvittering på e-post.",
);
export const CREDITS = block(
  "credits",
  "text",
  "Your credits reset on 1 March.",
  "Kredittene dine fornyes 1. mars.",
);
export const PLAN = block("plan", "text", "Change your plan at any time.");
export const NEXT_TITLE = block("title", "heading", "Change your plan");
export const NEXT = block("next", "text", "Sign in to change your plan or add a member.");
