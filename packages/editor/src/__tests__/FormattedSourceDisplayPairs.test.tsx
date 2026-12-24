// @vitest-environment jsdom
import { describe, it, expect } from "vite-plus/test";
import { render } from "@testing-library/react";
import type { Run } from "@neokapi/kapi-format";

import { FormattedSourceDisplay } from "../views/FormattedSourceDisplay";

/** The text spans the display tinted as inside a paired code. */
function tinted(container: HTMLElement): string[] {
  return Array.from(container.querySelectorAll<HTMLElement>("span"))
    .filter((s) => s.style.backgroundColor !== "" && s.dataset.inlineCode === undefined)
    .map((s) => s.textContent ?? "");
}

describe("FormattedSourceDisplay: paired codes", () => {
  it("reads a character reference as text, inside a pair too", () => {
    const runs: Run[] = [
      { pcOpen: { id: "1", type: "fmt:bold", data: "<b>", equiv: "" } },
      { text: "Terms " },
      { ph: { id: "2", type: "code:entity", subType: "html:entity", data: "&amp;", equiv: "" } },
      { text: " conditions" },
      { pcClose: { id: "1", type: "fmt:bold", data: "</b>" } },
    ];
    const { container } = render(<FormattedSourceDisplay runs={runs} />);
    expect(container.textContent).toBe("Terms & conditions");
    expect(tinted(container)).toEqual(["Terms ", "&", " conditions"]);
  });

  it("tints the text between a matched pair and nothing after it", () => {
    const runs: Run[] = [
      { text: "Read " },
      { pcOpen: { id: "1", type: "fmt:bold", data: "<b>", equiv: "" } },
      { text: "the guide" },
      { pcClose: { id: "1", type: "fmt:bold", data: "</b>" } },
      { text: " please" },
    ];
    const { container } = render(<FormattedSourceDisplay runs={runs} />);
    expect(tinted(container)).toEqual(["the guide"]);
  });

  // The ListCapRow draft: the model wrote <x id="1"/> where the placeholder's
  // tag is <x id="1/"/>, and each became an opening with no closing.
  it("draws an opening with no closing as a code and tints no text after it", () => {
    const runs: Run[] = [
      { text: "Viser de første " },
      { pcOpen: { id: "1", type: "", data: "", equiv: "" } },
      { text: " av " },
      { pcOpen: { id: "2", type: "", data: "", equiv: "" } },
      { text: "\n\nWait, let me re-check." },
    ];
    const { container } = render(<FormattedSourceDisplay runs={runs} />);
    expect(tinted(container)).toEqual([]);
    expect(container.querySelectorAll("[data-inline-code]")).toHaveLength(2);
  });
});
