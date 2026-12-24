import { describe, it, expect, vi } from "vite-plus/test";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ProjectView } from "../components/ProjectView";
import { withProviders } from "../stories/decorators";
import { sampleProject } from "../stories/fixtures";
import type { CollectionInfo, ProjectInfo } from "../types/api";

function collection(id: string, over: Partial<CollectionInfo> = {}): CollectionInfo {
  return {
    id,
    project_id: sampleProject.id,
    name: id,
    kind: "uploaded",
    item_label: "file",
    is_default: false,
    editable: true,
    item_count: 1,
    created_at: "",
    updated_at: "",
    ...over,
  };
}

const item = (name: string, collection_id: string, word_count: number) => ({
  name,
  format: "json",
  block_count: 2,
  word_count,
  collection_id,
});

const project: ProjectInfo = {
  ...sampleProject,
  items: [item("app.json", "app", 1000), item("site.json", "site", 500)],
  collections: [collection("app"), collection("site", { kind: "connected", editable: false })],
};

function renderView(selected: string | null, over: Partial<ProjectInfo> = {}) {
  const calls = { onUploadFiles: vi.fn(), onUploadToCollection: vi.fn(), onSelect: vi.fn() };
  const Story = () => (
    <ProjectView
      project={{ ...project, ...over }}
      onOpenFile={vi.fn()}
      onRemoveFile={vi.fn()}
      onUploadFiles={calls.onUploadFiles}
      onUploadToCollection={calls.onUploadToCollection}
      collection={{ id: selected, onSelect: calls.onSelect }}
    />
  );
  const { container } = render(<>{withProviders(Story as never, {} as never)}</>);
  return { ...calls, input: container.querySelector<HTMLInputElement>('input[type="file"]') };
}

/** The number drawn above a label of the project's card. */
const total = (label: string) =>
  screen.getByText(label, { selector: "div" }).previousElementSibling?.textContent;

describe("ProjectView: which items it lists", () => {
  it("opens on the items of every collection", () => {
    renderView(null);
    expect(screen.getByTestId("file-row-app.json")).toBeInTheDocument();
    expect(screen.getByTestId("file-row-site.json")).toBeInTheDocument();
    expect(screen.getByTestId("collection-all")).toHaveAttribute("aria-current", "true");
  });

  it("keeps the project's numbers under its name while a collection is picked", () => {
    renderView("site");
    expect(screen.queryByTestId("file-row-app.json")).toBeNull();
    expect(screen.getByText("1 file in site")).toBeInTheDocument();
    expect(total("files")).toBe("2");
    expect(total("Words")).toBe("1,500");
  });

  it("offers to remove only the files whose collection takes changes", () => {
    renderView(null);
    expect(screen.getByTestId("remove-file-app.json")).toBeInTheDocument();
    expect(screen.queryByTestId("remove-file-site.json")).toBeNull();
  });

  it("adds a file to the project, or to the picked collection", async () => {
    const file = new File(["{}"], "new.json");
    const all = renderView(null);
    await userEvent.upload(all.input!, file);
    expect(all.onUploadFiles).toHaveBeenCalledWith([file]);
    expect(all.onUploadToCollection).not.toHaveBeenCalled();
  });

  it("adds a file to the picked collection", async () => {
    const file = new File(["{}"], "new.json");
    const picked = renderView("app");
    await userEvent.upload(picked.input!, file);
    expect(picked.onUploadToCollection).toHaveBeenCalledWith("app", [file]);
  });

  it("offers no upload for a project whose source is connected", () => {
    const { input } = renderView(null, { editable: false });
    expect(input).toBeNull();
    expect(screen.queryByTestId("remove-file-app.json")).toBeNull();
  });
});
