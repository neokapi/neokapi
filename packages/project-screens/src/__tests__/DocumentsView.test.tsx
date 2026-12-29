// @vitest-environment jsdom
import { describe, it, expect, vi } from "vite-plus/test";
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ChangesOff } from "@neokapi/ui-primitives";
import {
  DocumentsView,
  share,
  type DocumentItem,
  type DocumentTarget,
  type DocumentsViewProps,
} from "../DocumentsView";

const guide: DocumentItem = {
  name: "docs/guide/start.md",
  collection: "Docs",
  texts: 200,
  words: 2400,
  languages: {
    nb: { untranslated: 1, waiting: 12, rejected: 2 },
    de: { untranslated: 200, waiting: 0, rejected: 0 },
  },
};
const terms: DocumentItem = { name: "docs/terms.md", texts: 9, words: 80 };

const address = ({ name, locale, standing }: DocumentTarget) =>
  ["", name, locale, standing].filter((x) => x !== undefined).join("/");

function draw(over: Partial<DocumentsViewProps> = {}) {
  const props = {
    documents: [guide, terms],
    total: 2,
    base: "docs/",
    languages: [
      { locale: "nb", waiting: 12 },
      { locale: "de", waiting: 0 },
    ],
    columns: ["nb", "de"],
    filter: {},
    onFilter: vi.fn(),
    onShowAll: vi.fn(),
    link: (to: DocumentTarget, p: object) => <a href={address(to)} {...p} />,
    ...over,
  } satisfies DocumentsViewProps;
  return { ...props, ...render(<DocumentsView {...props} />) };
}

const row = (name: string) =>
  document.querySelector<HTMLElement>(`[data-slot="document"][data-document="${name}"]`)!;
const nameOf = (name: string) =>
  row(name).querySelector<HTMLElement>("[data-slot='document-open']")!;
const href = (el: HTMLElement) => el.getAttribute("href");

describe("the list of documents", () => {
  it("names each document by its file, with the folder the list does not say", () => {
    draw();
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Documents");
    const name = nameOf(guide.name);
    expect(name).toHaveTextContent("start.mdDocs · guide");
    expect(name).toHaveAttribute("title", "docs/guide/start.md");
    expect(href(name)).toBe("/docs/guide/start.md");
  });

  it("opens a document in the language of the cell, and at what waits there", () => {
    draw();
    const cell = within(row(guide.name));
    expect(href(cell.getByRole("link", { name: /start\.md in Norwegian.*, 99% translated/ }))).toBe(
      "/docs/guide/start.md/nb",
    );
    expect(
      href(
        cell.getByRole("link", {
          name: /^12 blocks of start\.md waiting for approval in Norwegian/,
        }),
      ),
    ).toBe("/docs/guide/start.md/nb/waiting");
    expect(
      cell.getByRole("link", { name: /start\.md in German, 0% translated/ }),
    ).toBeInTheDocument();
    expect(cell.queryByRole("link", { name: /approval in German/ })).toBeNull();
  });

  it("draws no share for a document that is not translated", () => {
    draw();
    expect(within(row(terms.name)).getAllByRole("link")).toHaveLength(1);
  });

  it("opens a document in the picked language, on the texts the list is narrowed to", () => {
    draw({
      filter: { locale: "nb", standing: "rejected" },
      counts: { all: 200, untranslated: 1, waiting: 12, rejected: 2, failing: 0 },
    });
    expect(href(nameOf(guide.name))).toBe("/docs/guide/start.md/nb/rejected");
    // The language means nothing for a document that is not translated.
    expect(href(nameOf(terms.name))).toBe("/docs/terms.md");
  });

  it("shows where the texts stand once a language is picked, and drops that with the language", async () => {
    const { rerender, onFilter, ...props } = draw({ filter: { text: "guide" } });
    expect(screen.queryByRole("button", { name: /Waiting/ })).toBeNull();
    const filter = { text: "guide", locale: "nb", standing: "waiting" as const };
    rerender(
      <DocumentsView
        {...props}
        onFilter={onFilter}
        filter={filter}
        counts={{ all: 200, untranslated: 1, waiting: 12, rejected: 0, failing: 0 }}
      />,
    );
    await userEvent.click(screen.getByRole("combobox", { name: "Language" }));
    await userEvent.click(screen.getByRole("option", { name: "All languages" }));
    expect(onFilter).toHaveBeenLastCalledWith({
      text: "guide",
      locale: undefined,
      standing: undefined,
    });
  });

  it("offers the texts that fail a check where there are any", async () => {
    const counts = { all: 200, untranslated: 1, waiting: 12, rejected: 0, failing: 4 };
    const { onFilter } = draw({ filter: { locale: "nb" }, counts });
    await userEvent.click(screen.getByRole("button", { name: /^Fails a check/ }));
    expect(onFilter).toHaveBeenLastCalledWith({ locale: "nb", standing: "failing" });
    cleanup();
    draw({ documents: [], total: 0, filter: { locale: "nb", standing: "failing" } });
    expect(screen.getByText("No document has a block that fails a check.")).toBeInTheDocument();
  });

  it("offers every document again when the filters leave none", async () => {
    const { onShowAll } = draw({ documents: [], total: 0, filter: { text: "invoice" } });
    expect(screen.getByText("Nothing found")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Show every document" }));
    expect(onShowAll).toHaveBeenCalledOnce();
  });

  it("offers no choice of language where there is one, and starts from the upload there", () => {
    const only = { languages: [{ locale: "nb", waiting: 12 }], columns: ["nb"] };
    draw({ ...only, filter: { locale: "nb" } });
    expect(screen.queryByRole("combobox", { name: "Language" })).toBeNull();
    expect(screen.getByRole("button", { name: /^Waiting for approval/ })).toBeInTheDocument();
    cleanup();
    draw({ ...only, documents: [], total: 0, filter: { locale: "nb" }, onUpload: vi.fn() });
    expect(screen.getByText("No documents yet")).toBeInTheDocument();
  });

  it("starts an empty project with an upload, where the person may add files", () => {
    const { unmount } = draw({ documents: [], total: 0, base: "", onUpload: vi.fn() });
    expect(screen.getByText("No documents yet")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Choose files" })).toBeInTheDocument();
    expect(screen.queryByRole("textbox")).toBeNull();
    unmount();
    draw({ documents: [], total: 0, base: "" });
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("takes files from the button and from a drop, and leaves dragged text alone", () => {
    const onUpload = vi.fn();
    draw({ onUpload });
    const file = new File(["{}"], "app.json");
    fireEvent.change(document.querySelector("[data-slot='upload-files']")!, {
      target: { files: [file] },
    });
    expect(onUpload).toHaveBeenLastCalledWith([file]);

    const page = document.querySelector("[data-slot='documents']")!;
    const drag = (types: string[], files: File[] = []) => ({ dataTransfer: { types, files } });
    // A page that lets a drag over it takes the drop.
    expect(fireEvent.dragOver(page, drag(["text/plain"]))).toBe(true);
    expect(fireEvent.dragOver(page, drag(["Files"]))).toBe(false);
    fireEvent.drop(page, drag(["Files"], [file, file]));
    expect(onUpload).toHaveBeenLastCalledWith([file, file]);
    fireEvent.drop(page, drag(["text/plain"]));
    expect(onUpload).toHaveBeenCalledTimes(2);
  });

  it("takes no file while changes are off, and shows the reason on the button", () => {
    const onUpload = vi.fn();
    const props = draw({ onUpload });
    props.rerender(
      <ChangesOff reason="The trial has ended">
        <DocumentsView {...props} />
      </ChangesOff>,
    );
    const button = screen.getByRole("button", { name: "Upload" });
    expect(button).toBeDisabled();
    expect(button).toHaveAttribute("title", "The trial has ended");
    const page = document.querySelector("[data-slot='documents']")!;
    const file = new File(["{}"], "app.json");
    fireEvent.drop(page, { dataTransfer: { types: ["Files"], files: [file] } });
    expect(onUpload).not.toHaveBeenCalled();
  });

  it("reads the next page on the press", async () => {
    const onMore = vi.fn();
    draw({ onMore });
    await userEvent.click(screen.getByRole("button", { name: "Show more" }));
    expect(onMore).toHaveBeenCalledOnce();
  });
});

describe("share", () => {
  it.each([
    [0, 200, 0],
    [1, 200, 1],
    [100, 200, 50],
    [199, 200, 99],
    [200, 200, 100],
    [0, 0, 100],
  ])("%i of %i is %i%%", (n, texts, percent) => expect(share(n, texts)).toBe(percent));
});
