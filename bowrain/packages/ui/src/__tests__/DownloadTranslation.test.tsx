import { beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ApiAdapter } from "../api/adapter";
import { DownloadTranslation } from "../components/document/DownloadTranslation";
import { ApiError } from "../errors/ApiError";
import { sampleProject } from "../stories/fixtures";
import { createMockAdapter } from "../stories/mock-adapter";
import type { FileTranslation, ItemInfo, ProjectInfo } from "../types/api";
import { renderPane } from "./reviewPane";

const save = vi.hoisted(() => vi.fn());
vi.mock("@neokapi/ui-primitives", async (load) => ({
  ...(await load<typeof import("@neokapi/ui-primitives")>()),
  downloadBlob: save,
}));

const about: FileTranslation = {
  texts: 11,
  translated: 8,
  waiting: 3,
  writable: true,
  file_name: "proposal.nb.docx",
};
const guide: ItemInfo = {
  id: "i1",
  name: "proposal.docx",
  format: "openxml",
  type: "file",
  block_count: 11,
  translatable: 11,
};
const project: ProjectInfo = { ...sampleProject, editable: true, collections: [] };
const original = new File(["original"], "my copy.docx");

function show(
  over: Partial<ApiAdapter> = {},
  props: { project?: ProjectInfo; onOpenInBrowser?: () => void } = {},
) {
  const adapter = {
    ...createMockAdapter(),
    getItem: async () => guide,
    getFileTranslation: vi.fn(async () => about),
    translateFile: vi.fn(async () => ({
      content: new Blob(["translated"]),
      texts: 11,
      translated: 8,
    })),
    ...over,
  };
  renderPane(
    adapter,
    <DownloadTranslation
      project={project}
      stream="main"
      item="proposal.docx"
      locale="nb"
      {...props}
    />,
  );
  return adapter;
}

const button = () => screen.queryByRole("button", { name: "Download translation" });
const open = async () =>
  userEvent.click(await screen.findByRole("button", { name: "Download translation" }));
const give = async (file: File) => {
  await screen.findByRole("button", { name: /^Choose/ });
  await userEvent.upload(
    document.querySelector<HTMLInputElement>('[data-slot="original-file"]')!,
    file,
  );
};
const refuse = (code: string, details?: Record<string, unknown>) =>
  vi.fn(async () => {
    throw new ApiError({ message: "no", status: 409, code, details, bodyText: "" });
  });

beforeEach(() => save.mockReset());

describe("the download of a translation", () => {
  it("says what is translated, takes the original and saves the answer", async () => {
    const adapter = show();
    await open();
    expect(await screen.findByText("8 of 11 blocks translated")).toBeTruthy();
    expect(screen.getByText("3 wait for review")).toBeTruthy();
    await give(original);
    expect(await screen.findByText("proposal.nb.docx is in your downloads.")).toBeTruthy();
    const request = { item: "proposal.docx", locale: "nb", stream: "main" };
    expect(adapter.translateFile).toHaveBeenCalledExactlyOnceWith(
      "demo",
      project.id,
      request,
      original,
      undefined,
    );
    expect(save).toHaveBeenCalledOnce();
    expect(save.mock.calls[0][0]).toBe("proposal.nb.docx");
    expect(await (save.mock.calls[0][1] as Blob).text()).toBe("translated");
  });

  it("offers no file when no translation is ready", async () => {
    show({ getFileTranslation: async () => ({ ...about, translated: 0, waiting: 1 }) });
    await open();
    expect(await screen.findByText("No translation is ready yet.")).toBeTruthy();
    expect(screen.getByText("1 block waits for review.")).toBeTruthy();
    expect(screen.queryByRole("button", { name: /^Choose/ })).toBeNull();
  });

  it("offers no file for a kind that is only read", async () => {
    show({ getFileTranslation: async () => ({ ...about, writable: false }) });
    await open();
    expect(await screen.findByText(/can't write them/)).toBeTruthy();
    expect(screen.queryByRole("button", { name: /^Choose/ })).toBeNull();
  });

  it("lets the person decide about a file with other texts", async () => {
    const translateFile = refuse("file_differs", { matched: 10, in_file: 12, in_document: 11 });
    const adapter = show({ translateFile });
    await open();
    await give(original);
    expect(await screen.findByText("10 of 12 blocks in this file match the document")).toBeTruthy();
    expect(screen.getByText("The document has 11 blocks")).toBeTruthy();
    expect(save).not.toHaveBeenCalled();

    adapter.translateFile = vi.fn(async () => ({
      content: new Blob(["partly"]),
      texts: 12,
      translated: 7,
    }));
    await userEvent.click(screen.getByRole("button", { name: "Download anyway" }));
    expect(await screen.findByText("7 of 12 blocks translated")).toBeTruthy();
    expect(vi.mocked(adapter.translateFile).mock.calls[0].slice(3)).toEqual([original, true]);
    expect(save).toHaveBeenCalledOnce();
  });

  it("has nothing to go on with in a file of another document", async () => {
    show({ translateFile: refuse("file_differs", { matched: 0, in_file: 5, in_document: 11 }) });
    await open();
    await give(original);
    expect(await screen.findByText("This file has none of the document's blocks.")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Download anyway" })).toBeNull();
    expect(screen.getByRole("button", { name: "Choose another file" })).toBeTruthy();
  });

  it.each([
    ["file_unreadable", "This file can't be read."],
    ["file_unwritable", "The translation can't be written into this file."],
    ["file_in_other_language", "This file already contains a translation into another language."],
  ])("says what is wrong with a file: %s", async (code, said) => {
    show({ translateFile: refuse(code) });
    await open();
    await give(original);
    expect((await screen.findByRole("alert")).textContent).toBe(said);
    expect(screen.getByRole("button", { name: "Choose another file" })).toBeTruthy();
    expect(save).not.toHaveBeenCalled();
  });

  it("shows any other failure", async () => {
    show({ translateFile: refuse("no_such_code") });
    await open();
    await give(original);
    expect((await screen.findByRole("alert")).textContent).toContain("conflicts");
  });

  it("opens the page in a browser for an app that can't save a file", async () => {
    const onOpenInBrowser = vi.fn();
    const adapter = show({}, { onOpenInBrowser });
    await open();
    expect(onOpenInBrowser).toHaveBeenCalledOnce();
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(adapter.getFileTranslation).not.toHaveBeenCalled();
  });

  it("is there only for a document a person uploaded", async () => {
    const collections = [
      { id: "c1", name: "Docs", kind: "connected", editable: false },
      { id: "c2", name: "Files", kind: "uploaded" },
    ] as ProjectInfo["collections"];
    const inCollection = (collection_id: string) => ({
      getItem: vi.fn(async () => ({ ...guide, collection_id })),
    });
    const synced = show(inCollection("c1"), { project: { ...project, collections } });
    await waitFor(() => expect(synced.getItem).toHaveBeenCalled());
    await new Promise((done) => setTimeout(done, 20));
    expect(button()).toBeNull();
    show(inCollection("c2"), { project: { ...project, collections } });
    await waitFor(() => expect(button()).toBeTruthy());
  });

  it("is not there in a language the person can't read", async () => {
    const getCallerPermissions = vi.fn(async () => ({
      permissions: ["view_content" as const],
      languages: ["fr"],
    }));
    show({ getCallerPermissions });
    await waitFor(() => expect(getCallerPermissions).toHaveBeenCalled());
    await new Promise((done) => setTimeout(done, 20));
    expect(button()).toBeNull();
  });
});
