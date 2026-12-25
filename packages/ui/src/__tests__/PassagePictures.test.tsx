// @vitest-environment jsdom
// The pictures of a document: where each one stands, what is drawn, and what
// stands in the place of one that isn't.
import type { Passage, PassagePicture } from "@neokapi/contract-types";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vite-plus/test";
import { LoadPictureContext, PassageView, type LoadPicture } from "../components/passage";
import {
  guideTranslated,
  guideWithPictures,
  loadFromFile,
  picturesNotShown,
  sheetWithPictures,
  slidesWithPictures,
} from "../stories/preview/officePictures";
import { passage, unit } from "../stories/preview/passages";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const OWN = "data:image/png;base64,iVBORw0KGgo=";

function draw(p: Passage, load?: LoadPicture) {
  const view = (at: Passage) => (
    <LoadPictureContext.Provider value={load}>
      <PassageView passage={at} />
    </LoadPictureContext.Provider>
  );
  const { rerender } = render(view(p));
  return (at: Passage) => rerender(view(at));
}

const pictures = () => [...document.querySelectorAll<HTMLElement>("[data-document-picture]")];
const images = () => [...document.querySelectorAll("img")];
/** The page in reading order: the units by id, and the pictures by their words. */
const order = () =>
  [...document.querySelectorAll<HTMLElement>("[data-passage-unit], [data-document-picture]")].map(
    (e) => e.dataset.passageUnit ?? `[${e.querySelector("img")?.alt ?? e.textContent}]`,
  );

const one = (over: Partial<PassagePicture>): Passage =>
  passage({ units: [unit("p1", "paragraph", "Text", { pictures: [{ at: "below", ...over }] })] });

describe("PassageView: pictures", () => {
  it("draws each picture where the document has it", async () => {
    draw(guideWithPictures, loadFromFile);
    await waitFor(() => expect(images()).toHaveLength(3));
    expect(order()).toEqual([
      "h1",
      "p1",
      "[Buoy]",
      "[Picture]",
      "cap",
      "p2",
      "[A plan of the guest berths]",
    ]);
    const paragraph = document.querySelector<HTMLElement>('[data-passage-unit="p1"]')!;
    expect(paragraph.textContent).toContain("Keep the red buoy  to your left and slow down.");
    expect(within(paragraph).getByAltText("Buoy")).toBeTruthy();
  });

  it("draws a picture in the text once when both languages are shown", async () => {
    draw(guideTranslated, loadFromFile);
    await waitFor(() => expect(images()).toHaveLength(2));
    const translation = screen.getByAltText("Buoy").closest("[data-passage-unit]");
    expect(translation?.textContent).toContain("Hold den røde bøyen");
    expect(translation?.textContent).toContain("Keep the red buoy");
  });

  it("puts a picture of a sheet into its own cell", async () => {
    draw(sheetWithPictures, loadFromFile);
    const cell = (await screen.findByAltText("The north pier")).closest("td")!;
    expect(cell.cellIndex).toBe(1);
    expect(cell.closest("tr")!.textContent).toContain("North pier");
    expect(screen.getAllByRole("row")).toHaveLength(3);
  });

  it("names a slide without a text once, at its first picture", async () => {
    draw(slidesWithPictures, loadFromFile);
    await waitFor(() => expect(images()).toHaveLength(4));
    expect(screen.getAllByText(/^Slide /).map((e) => e.textContent)).toEqual([
      "Slide 3, which has no text",
    ]);
  });

  it("shows the part of a picture that the document shows", async () => {
    draw(
      one({
        id: "a",
        width: 100,
        height: 50,
        crop: { left: 0.5, top: 0.25, right: 0.25, bottom: 0 },
      }),
      () => Promise.resolve({ url: OWN }),
    );
    const { style } = await screen.findByRole("img");
    expect([style.width, style.left]).toEqual(["400%", "-200%"]);
    expect(Number.parseFloat(style.height)).toBeCloseTo(133.33, 1);
    expect(Number.parseFloat(style.top)).toBeCloseTo(-33.33, 1);
  });

  it("draws the whole picture when a crop leaves nothing of it", async () => {
    draw(
      one({ id: "a", width: 100, height: 50, crop: { left: 0.5, top: 0, right: 0.5, bottom: 0 } }),
      () => Promise.resolve({ url: OWN }),
    );
    expect((await screen.findByRole("img")).style.width).toBe("");
  });

  it("says in the frame what the picture shows and why it isn't there", async () => {
    draw(picturesNotShown, loadFromFile);
    await screen.findByText("Too large to show here");
    expect(images()).toHaveLength(0);
    expect(pictures().map((p) => p.textContent)).toEqual([
      "The harbour from the airLinked, not part of the file",
      "Visitors for each monthThis kind of picture is not shown here",
      "All berthsToo large to show here",
      "PictureThe picture could not be read",
      "Flag",
      "A picture with no sizeLinked, not part of the file",
    ]);
    expect(pictures()[4]?.title).toBe("This kind of picture is not shown here");
  });

  it("asks nobody for a linked picture", async () => {
    const load = vi.fn<LoadPicture>(() => Promise.resolve({ url: OWN }));
    draw(picturesNotShown, load);
    await waitFor(() => expect(load).toHaveBeenCalledTimes(4));
    expect(load.mock.calls.map(([doc, id]) => [doc, id])).toEqual([
      ["guides/harbour.docx", "media/chart.wmf"],
      ["guides/harbour.docx", "media/aerial.png"],
      ["guides/harbour.docx", "media/torn.png"],
      ["guides/harbour.docx", "media/chart.wmf"],
    ]);
  });

  it("has a frame with the words where nobody reads the file", () => {
    draw(guideWithPictures);
    expect(images()).toHaveLength(0);
    expect(pictures().map((p) => p.textContent)).toEqual([
      "Buoy",
      "Picture",
      "A plan of the guest berths",
    ]);
  });

  it("follows no address out of the app", async () => {
    draw(one({ id: "a" }), () => Promise.resolve({ url: "https://example.com/seen.png" }));
    await screen.findByText("The picture could not be read");
    expect(images()).toHaveLength(0);
  });

  it("says so when the browser can't draw what it was given", async () => {
    draw(one({ id: "a" }), () => Promise.resolve({ url: OWN }));
    fireEvent.error(await screen.findByRole("img"));
    expect(screen.getByText("The picture could not be read")).toBeTruthy();
  });

  it("never shows the picture of one place at another", async () => {
    let answer: (url: string) => void = () => {};
    const show = draw(one({ id: "a", text: "First" }), (_, id) =>
      id === "a"
        ? new Promise((resolve) => (answer = (url) => resolve({ url })))
        : Promise.resolve({ withheld: "size" }),
    );
    show(one({ id: "b", text: "Second" }));
    await screen.findByText("Too large to show here");
    answer(OWN);
    await Promise.resolve();
    expect(images()).toHaveLength(0);
    expect(screen.getByText("Second")).toBeTruthy();
  });

  it("asks for a picture when the reader comes near it", async () => {
    const near: (() => void)[] = [];
    class Observer {
      constructor(private readonly tell: IntersectionObserverCallback) {}
      observe() {
        near.push(() =>
          this.tell(
            [{ isIntersecting: true } as IntersectionObserverEntry],
            this as unknown as IntersectionObserver,
          ),
        );
      }
      disconnect() {}
    }
    vi.stubGlobal("IntersectionObserver", Observer);
    const load = vi.fn<LoadPicture>(() => Promise.resolve({ url: OWN }));
    draw(slidesWithPictures, load);
    expect(load).not.toHaveBeenCalled();
    expect(near).toHaveLength(4);
    near[1]?.();
    await waitFor(() => expect(images()).toHaveLength(1));
    expect(load).toHaveBeenCalledTimes(1);
  });

  it("leaves out what stands after a text when the document is narrowed", () => {
    draw({ ...guideWithPictures, only: "waiting" } as Passage);
    expect(pictures().map((p) => p.textContent)).toEqual(["Buoy"]);
  });
});
