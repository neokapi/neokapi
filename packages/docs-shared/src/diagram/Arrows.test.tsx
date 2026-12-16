// @vitest-environment jsdom
import { cleanup, render } from "@testing-library/react";
import { afterEach, expect, it } from "vite-plus/test";
import { PhaseFlow } from "./PhaseFlow";
import { RoundTripDiagram } from "./RoundTripDiagram";
import { SwimlaneDiagram } from "./SwimlaneDiagram";

afterEach(cleanup);

const actors = [{ label: "Writer", sub: "source" }, { label: "Reviewer" }];

it("keeps the first swimlane message below the headers and the last note inside the lanes", () => {
  const { container, getByText } = render(
    <SwimlaneDiagram
      actors={actors}
      messages={[
        { from: 0, to: 1, label: "Request review" },
        { from: 1, to: 1, label: "Review", detail: "Check the names of all products" },
      ]}
    />,
  );
  const header = container.querySelector("rect")!;
  const bottom = Number(header.getAttribute("y")) + Number(header.getAttribute("height"));
  const message = getByText("Request review");
  expect(
    Number(message.getAttribute("y")) - Number(message.getAttribute("font-size")),
  ).toBeGreaterThan(bottom);

  const note = getByText("Check the names of all products");
  expect(note.closest("[text-anchor]")?.getAttribute("text-anchor")).toBe("end");
  const noteX = Number(note.getAttribute("x"));
  expect(noteX).toBeLessThan(Number(getByText("Reviewer").getAttribute("x")));
  expect(noteX - Number(getByText("Writer").getAttribute("x"))).toBeGreaterThan(150);
});

it("moves the next swimlane message below wrapped details", () => {
  const detail = "Check the terms in the review before sending the file for approval";
  const { getByText, container } = render(
    <SwimlaneDiagram
      actors={actors}
      messages={[
        { from: 0, to: 1, label: "Request", detail },
        { from: 1, to: 0, label: "Reply" },
      ]}
    />,
  );
  const lines = Array.from(container.querySelectorAll("text.kdx-note"));
  expect(lines.length).toBeGreaterThan(1);
  expect(lines.map((line) => line.textContent).join(" ")).toBe(detail);
  const last = Number(lines.at(-1)!.getAttribute("y"));
  expect(Number(getByText("Reply").getAttribute("y")) - last).toBeGreaterThan(12);
});

it("rotates a forward arrow at the end of each edge and resolves it in its own SVG", () => {
  // Two phase diagrams share a document. A duplicate marker ID would resolve in the first.
  const nodes = [{ label: "Extract" }, { label: "Review", loop: "Revise" }];
  const { container } = render(
    <>
      <PhaseFlow nodes={nodes} />
      <PhaseFlow nodes={nodes} />
      <SwimlaneDiagram actors={actors} messages={[{ from: 1, to: 0, label: "Return" }]} />
    </>,
  );
  const svgs = container.querySelectorAll("svg");
  expect(svgs).toHaveLength(3);
  for (const [i, svg] of svgs.entries()) {
    const edges = svg.querySelectorAll("[marker-end]");
    expect(edges).toHaveLength(i < 2 ? 2 : 1);
    for (const edge of edges) {
      const id = edge.getAttribute("marker-end")!.slice(5, -1);
      const marker = document.getElementById(id)!;
      expect(svg.contains(marker)).toBe(true);
      expect(marker.getAttribute("orient")).toBe("auto");
      expect(marker.querySelector("path")?.getAttribute("d")).toBe("M0,0 L6,3 L0,6 Z");
    }
  }
});

it("draws the return trip toward the preceding stage", () => {
  const stages = [{ label: "File" }, { label: "Bundle" }];
  const { container } = render(
    <RoundTripDiagram forward={stages} back={stages} hub={{ label: "Memory" }} />,
  );
  const [forward, back] = container.querySelectorAll("line[marker-end]");
  expect(Number(forward.getAttribute("x2"))).toBeGreaterThan(Number(forward.getAttribute("x1")));
  expect(Number(back.getAttribute("x2"))).toBeLessThan(Number(back.getAttribute("x1")));
});
