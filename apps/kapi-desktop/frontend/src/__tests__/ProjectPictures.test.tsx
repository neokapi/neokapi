// The pictures of a document on the desktop: which file they are read from,
// what stands there when one can't be read, and when it is read again.

import { afterEach, beforeEach, expect, it, vi } from "vite-plus/test";
import { act, render, screen, waitFor } from "./testUtils";
import { PassageAt } from "@neokapi/ui-primitives/passage";
import { ProjectPictures } from "../components/ProjectPictures";
import { api } from "../hooks/useApi";
import { memoryPassages, memoryUnit } from "../stories/memoryPassages";

const { heard } = vi.hoisted(() => ({ heard: new Map<string, Set<() => void>>() }));
vi.mock("../hooks/useWailsEvent", async () => {
  const { useEffect } = await import("react");
  const useWailsEvents = (names: readonly string[], callback: () => void) =>
    useEffect(() => {
      for (const n of names) heard.set(n, (heard.get(n) ?? new Set()).add(callback));
      return () => names.forEach((n) => heard.get(n)?.delete(callback));
    }, [names, callback]);
  return { useWailsEvents, useWailsEvent: () => {} };
});
const emit = (name: string) => act(async () => heard.get(name)?.forEach((f) => f()));

const DOC = "slides/season.pptx";
const HARBOUR = "ppt/media/harbour.png";
const read = memoryPassages([
  {
    doc: DOC,
    title: "The season",
    format: "openxml",
    units: [
      memoryUnit(DOC, "s1", "paragraph", "Forty boats came in May.", {
        pictures: [{ id: HARBOUR, at: "below", text: "The harbour", width: 480, height: 288 }],
      }),
    ],
  },
]);
const png = (bytes: string) => `data:image/png;base64,${bytes}`;
const answer = (what: object) => Promise.resolve(JSON.stringify(what));
const page = (tab = "t1") => (
  <ProjectPictures tabID={tab}>
    <PassageAt at={{ doc: DOC, block: "s1" }} read={read} />
  </ProjectPictures>
);

beforeEach(() => {
  vi.spyOn(api, "documentPicture").mockImplementation(() => answer({ url: png("AAAA") }));
});
afterEach(() => vi.restoreAllMocks());

it("reads a picture out of its document in the project of the tab", async () => {
  render(page("t7"));
  expect(await screen.findByAltText("The harbour")).toHaveAttribute("src", png("AAAA"));
  expect(vi.mocked(api.documentPicture).mock.calls).toEqual([["t7", DOC, HARBOUR]]);
});

it.each([
  ["unsupported", "This kind of picture is not shown here"],
  ["budget_exceeded", "Too large to show here"],
  ["not_found", "The picture could not be read"],
])("says why the backend gave no picture: %s", async (code, said) => {
  vi.mocked(api.documentPicture).mockImplementation(() =>
    answer({ error: { code, message: "slides/season.pptx: secret words" } }),
  );
  render(page());
  expect(await screen.findByText(said)).toBeInTheDocument();
  expect(screen.getByText("The harbour")).toBeInTheDocument();
  expect(document.body.textContent).not.toContain("secret words");
});

it("says so when the backend doesn't answer", async () => {
  vi.mocked(api.documentPicture).mockRejectedValue(new Error("gone"));
  render(page());
  expect(await screen.findByText("The picture could not be read")).toBeInTheDocument();
});

it("reads the picture again when a file of the project changes, and keeps it until then", async () => {
  render(page());
  await screen.findByAltText("The harbour");
  let now!: (raw: string) => void;
  vi.mocked(api.documentPicture).mockReturnValue(new Promise((resolve) => (now = resolve)));
  await emit("project-files-changed");
  await waitFor(() => expect(api.documentPicture).toHaveBeenCalledTimes(2));
  expect(screen.getByAltText("The harbour")).toHaveAttribute("src", png("AAAA"));
  await act(async () => now(JSON.stringify({ url: png("BBBB") })));
  expect(screen.getByAltText("The harbour")).toHaveAttribute("src", png("BBBB"));
});
