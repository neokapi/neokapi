import { describe, expect, it } from "vite-plus/test";

import { findingToneMarkClass } from "../../lib/finding-severity";
import { overlayStyle, overlayTypes, resolveOverlaySpans } from "./overlayHighlight";
import type { OverlayView, Run } from "./types";

const runs: Run[] = [{ text: "the server and the server list" }];

const term = (start: number, end: number, text: string): OverlayView => ({
  type: "term",
  side: "source",
  spans: [
    {
      range: { kind: "range", start: { run: 0, offset: start }, end: { run: 0, offset: end } },
      text,
      props: { term: "server" },
    },
  ],
});

describe("resolveOverlaySpans", () => {
  it("places a span where its anchor points, not at the first match of its text", () => {
    // The second "server", which a text search would have put on the first.
    const [span] = resolveOverlaySpans([term(19, 25, "server")], "source", runs);
    expect(span).toMatchObject({ start: 19, end: 25, type: "term" });
  });

  it("drops a span whose anchor addresses nothing in the runs", () => {
    expect(resolveOverlaySpans([term(40, 46, "server")], "source", runs)).toEqual([]);
  });

  it("resolves only the overlays on the side asked for", () => {
    expect(resolveOverlaySpans([{ ...term(4, 10, "server"), side: "nb" }], "source", runs)).toEqual(
      [],
    );
  });
});

describe("span facts", () => {
  const fact = (type: string, props: Record<string, string>): OverlayView => ({
    type,
    side: "source",
    spans: [
      {
        range: { kind: "range", start: { run: 0, offset: 4 }, end: { run: 0, offset: 10 } },
        text: "server",
        props,
      },
    ],
  });

  it("names a language span's language and leaves the bookkeeping out", () => {
    const [span] = resolveOverlaySpans(
      [fact("language", { lang: "la", source: "0:4-0:10" })],
      "source",
      runs,
    );
    expect(span.style.label).toBe("Language");
    expect(span.tooltip).toMatch(/^Language · .*la/);
    expect(span.tooltip).not.toContain("source");
  });

  it("names a role span's role", () => {
    const [span] = resolveOverlaySpans([fact("role", { role: "product_name" })], "source", runs);
    expect(span.tooltip).toBe("Role · Product name");
  });

  it("marks span facts without a fill, apart from the findings", () => {
    const [span] = resolveOverlaySpans([fact("role", { role: "code" })], "source", runs);
    expect(span.style.className).toContain("bg-transparent");
    expect(span.style.className).toContain("text-current");
  });

  it("puts no mark on words that only look different", () => {
    const overlays = [fact("appearance", {}), fact("role", { role: "code" })];
    expect(resolveOverlaySpans(overlays, "source", runs)).toHaveLength(1);
    expect(overlayTypes(overlays)).toEqual(["role"]);
  });
});

describe("the ink of a mark", () => {
  // A document's page is white in a dark app too, so a colour picked for the
  // theme would be pale on it.
  it("is that of the text around it, for every kind", () => {
    const voice = { ...term(0, 3, "the").spans[0], props: { category: "voice-vocabulary" } };
    const styles = [
      ...["term", "terms", "qa", "entity", "entities", "segmentation", "alignment"].map((type) =>
        overlayStyle(type),
      ),
      ...["language", "role", "a-kind-of-its-own"].map((type) => overlayStyle(type)),
      overlayStyle("qa", voice),
    ].map((style) => style.className);
    const tones = (["destructive", "warning", "muted"] as const).map(findingToneMarkClass);
    for (const classes of [...styles, ...tones]) {
      expect(classes.match(/\S*\btext-\S+/g)).toEqual([
        expect.stringMatching(/^text-(inherit|current)$/),
      ]);
    }
  });
});
