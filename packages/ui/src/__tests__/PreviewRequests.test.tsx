// @vitest-environment jsdom
import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vite-plus/test";
import DocumentViewer from "../components/preview/DocumentViewer";
import FormatPreview from "../components/preview/FormatPreview";
import type { ContentTree } from "../components/preview/types";
import { ofTheWeb, withMedia } from "../stories/preview/pictures";

afterEach(cleanup);

// A document names the addresses in it. An element that carries one asks for
// it, and that tells whoever wrote the document that somebody opened it.
const carried = () =>
  [...document.querySelectorAll("*")].flatMap((el) =>
    [...el.attributes].filter((a) => a.value.includes("example.com")).map((a) => a.name),
  );

describe("what a preview asks the web for", () => {
  it("asks for no picture of the document's, in either reading", () => {
    render(<FormatPreview tree={ofTheWeb} />);
    expect(screen.getByRole("img", { name: "Harbour at noon" })).toBeTruthy();
    expect(carried()).toEqual([]);
    cleanup();
    // A transition takes the reading that draws codes as chips.
    render(<FormatPreview tree={ofTheWeb} transition="crossfade" />);
    expect(document.body.textContent).toContain("The harbour opens at six.");
    expect(carried()).toEqual([]);
  });

  it.each([
    ["image/png", "img"],
    ["audio/mpeg", "audio"],
    ["video/mp4", "video"],
  ])("plays no %s from an address the document gives", (mimeType, element) => {
    render(<DocumentViewer filename="harbour" tree={withMedia(mimeType)} defaultTab="media" />);
    expect(document.querySelector(element)).toBeNull();
    expect(screen.getByText("This preview cannot play or show the file itself.")).toBeTruthy();
    expect(carried()).toEqual([]);
    cleanup();
    const own = "data:application/octet-stream;base64,AA==";
    const tree: ContentTree = withMedia(mimeType, own);
    render(<DocumentViewer filename="harbour" tree={tree} defaultTab="media" />);
    expect(document.querySelector(element)?.getAttribute("src")).toBe(own);
  });
});
