// @vitest-environment jsdom
import { describe, expect, it } from "vite-plus/test";
import { render } from "@testing-library/react";
import type { Run } from "@neokapi/kapi-format";

import { FormattedSourceDisplay, type ChangedParts } from "../views";
import type { EditorEntity } from "../model";

const seats: Run = { ph: { id: "2", type: "code:variable", data: "{seats}", equiv: "{seats}" } };
const runs: Run[] = [
  { text: "Open " },
  { pcOpen: { id: "1", type: "fmt:bold", data: "<b>", equiv: "" } },
  { text: "your plan" },
  { pcClose: { id: "1", type: "fmt:bold", data: "</b>" } },
  { text: " for " },
  seats,
  { text: " seats" },
];

const marked = (container: HTMLElement) =>
  [...container.querySelectorAll("[data-changed]")].map((el) => el.textContent);

function draw(changed?: ChangedParts, over: { runs?: Run[]; entities?: EditorEntity[] } = {}) {
  return render(<FormattedSourceDisplay runs={runs} changed={changed} {...over} />).container;
}

describe("FormattedSourceDisplay: what another text does not have", () => {
  it("marks nothing where it is not told what differs", () => {
    expect(marked(draw())).toEqual([]);
  });

  it("marks the stretches of the text, across the codes in them", () => {
    const container = draw({ text: [{ start: 2, end: 9 }], codes: new Set() });
    expect(marked(container)).toEqual(["en ", "your"]);
    expect(container.textContent).toBe(draw().textContent);
  });

  it("marks a code by its number among the codes", () => {
    const container = draw({ text: [], codes: new Set([2]) });
    const [code] = container.querySelectorAll("[data-inline-code]");
    expect(marked(container)).toEqual([code.textContent]);
  });

  const dash: Run = { ph: { id: "4", type: "code:entity", data: "&mdash;", equiv: "&mdash;" } };
  const withDash: Run[] = [{ text: "Open " }, dash, { text: " for " }, seats];

  it("counts a character reference among the codes, so the code after it keeps its number", () => {
    const container = draw({ text: [], codes: new Set([1]) }, { runs: withDash });
    expect(container.textContent).toContain("Open \u2014 for ");
    expect(marked(container)).toEqual([container.querySelector("[data-inline-code]")?.textContent]);
  });

  it("marks a character reference on the character it shows", () => {
    const container = draw({ text: [], codes: new Set([0]) }, { runs: withDash });
    expect(marked(container)).toEqual(["\u2014"]);
  });

  it("counts a character outside the basic plane as one", () => {
    const container = draw(
      { text: [{ start: 2, end: 5 }], codes: new Set() },
      { runs: [{ text: "🎉 now open" }] },
    );
    expect(marked(container)).toEqual(["now"]);
  });

  it("keeps the marks of the entities in a changed stretch", () => {
    const container = draw(
      { text: [{ start: 0, end: 8 }], codes: new Set() },
      {
        runs: [{ text: "Acme and Fernwell" }],
        entities: [
          { key: "e1", text: "Acme", type: "entity:organization", start: 0, end: 4 },
        ] as EditorEntity[],
      },
    );
    expect(marked(container).join("")).toBe("Acme and");
    const entity = [...container.querySelectorAll("mark[data-changed] span")].find(
      (el) => el.textContent === "Acme",
    );
    expect(entity).toBeDefined();
  });
});
