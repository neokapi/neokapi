// @vitest-environment jsdom
import { describe, it, expect } from "vite-plus/test";
import { render } from "@testing-library/react";

import { CollapsedTargetCell } from "../views/GridTargetRenderer";
import type { EditorBlock } from "../model";

function makeBlock(overrides: Partial<EditorBlock> = {}): EditorBlock {
  return {
    id: "b1",
    source: "Welcome",
    targets: {},
    translatable: true,
    properties: {},
    ...overrides,
  };
}

describe("CollapsedTargetCell — writing direction", () => {
  it("puts dir/lang on the plain-text branch for an RTL target", () => {
    const block = makeBlock({ targets: { "ar-EG": "مرحباً" } });
    const { getByTestId } = render(
      <CollapsedTargetCell block={block} locale="ar-EG" testId="cell" />,
    );
    const cell = getByTestId("cell");
    expect(cell.getAttribute("dir")).toBe("rtl");
    expect(cell.getAttribute("lang")).toBe("ar-EG");
    expect(cell.textContent).toContain("مرحباً");
  });

  it("puts dir/lang on the chip branch for an RTL target", () => {
    const count = { ph: { id: "0", type: "jsx:var", data: "{count}", equiv: "count" } };
    const block = makeBlock({
      source_runs: [{ text: "Welcome " }, count],
      targets: { "ar-EG": "مرحباً {count}" },
      targets_runs: { "ar-EG": [{ text: "مرحباً " }, count] },
    });
    const { getByTestId } = render(
      <CollapsedTargetCell block={block} locale="ar-EG" testId="cell" />,
    );
    const cell = getByTestId("cell");
    expect(cell.getAttribute("dir")).toBe("rtl");
    expect(cell.getAttribute("lang")).toBe("ar-EG");
    expect(cell.querySelector("[data-plural-preview]")).toBeNull();
    expect(cell.textContent).toContain("مرحباً");
  });

  it("puts dir/lang on the plural-preview branch for an RTL target", () => {
    const block = makeBlock({
      targets: { "ar-EG": "{count, plural, one {واحد} other {# عناصر}}" },
    });
    const { getByTestId } = render(
      <CollapsedTargetCell block={block} locale="ar-EG" testId="cell" />,
    );
    const cell = getByTestId("cell");
    expect(cell.getAttribute("dir")).toBe("rtl");
    expect(cell.getAttribute("lang")).toBe("ar-EG");
  });

  it("defaults to ltr for an LTR target locale", () => {
    const block = makeBlock({ targets: { fr: "Bienvenue" } });
    const { getByTestId } = render(<CollapsedTargetCell block={block} locale="fr" testId="cell" />);
    const cell = getByTestId("cell");
    expect(cell.getAttribute("dir")).toBe("ltr");
  });
});
