// @vitest-environment jsdom
import { afterEach, describe, expect, it } from "vite-plus/test";
import { cleanup, render } from "@testing-library/react";
import { ConceptNamingProvider, useConceptName } from "../naming";
import type { ConceptNaming } from "../concept-meta";
import type { ConceptSummary } from "../types";

afterEach(cleanup);

// Terms listed Arabic first, each preferred in its own locale.
const concept: ConceptSummary = {
  id: "c1",
  terms: [
    { text: "مستودع", locale: "ar", status: "preferred" },
    { text: "Lager", locale: "de-DE", status: "preferred" },
    { text: "Warehouse", locale: "en-US", status: "preferred" },
    { text: "Entrepôt", locale: "fr-FR", status: "preferred" },
  ],
};

function Name() {
  return <span>{useConceptName(concept)}</span>;
}

function nameUnder(naming?: ConceptNaming): string | null {
  const { container } = render(
    <ConceptNamingProvider naming={naming}>
      <Name />
    </ConceptNamingProvider>,
  );
  return container.textContent;
}

describe("useConceptName", () => {
  it("names the concept in the source locale", () => {
    expect(nameUnder({ sourceLocale: "de-DE" })).toBe("Lager");
  });

  it("uses the viewer's locale when the source locale has no term", () => {
    expect(nameUnder({ sourceLocale: "nb-NO", uiLocale: "fr-FR" })).toBe("Entrepôt");
  });

  it("names the concept in English with no locale hints", () => {
    expect(nameUnder()).toBe("Warehouse");
  });

  it("names the concept in English outside a provider", () => {
    const { container } = render(<Name />);
    expect(container.textContent).toBe("Warehouse");
  });
});
