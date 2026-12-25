import { describe, expect, it, vi } from "vite-plus/test";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ApiAdapter } from "../api/adapter";
import type { AddConceptRequest, ConceptInfo, PermissionName } from "../types/api";
import { AddTermDialog, type AddTermDialogProps } from "../components/AddTermDialog";
import { createMockAdapter } from "../stories/mock-adapter";
import { renderPane } from "./reviewPane";

const stored = (req: AddConceptRequest, revision?: string): ConceptInfo => ({
  id: "c-1",
  created_at: "",
  updated_at: "",
  ...req,
  ...(revision && { revision }),
});

function open(props: Partial<AddTermDialogProps> = {}, over: Partial<ApiAdapter> = {}) {
  const adapter = { ...createMockAdapter(), ...over };
  const create = vi.spyOn(adapter, "createConcept");
  if (!over.createConcept) create.mockImplementation(async (_ws, req) => stored(req, "r1"));
  const propose = vi.spyOn(adapter, "appendChangesetOp");
  const submit = vi.spyOn(adapter, "submitChangeset");
  const onClose = vi.fn();
  const onAdded = vi.fn();
  renderPane(
    adapter,
    <AddTermDialog
      projectId="p-web"
      words="berth"
      sourceLocale="en"
      locale="nb"
      onClose={onClose}
      onAdded={onAdded}
      {...props}
    />,
  );
  return { create, propose, submit, onClose, onAdded };
}
const may = (...permissions: PermissionName[]): Partial<ApiAdapter> => ({
  getCallerPermissions: async () => ({ permissions, languages: [] }),
});
const press = (name: string) => userEvent.click(screen.getByRole("button", { name }));
const choose = (name: string) => userEvent.click(screen.getByRole("radio", { name }));
const translation = () => screen.queryByRole("textbox", { name: /^Translation/ });

describe("adding a term", () => {
  it("writes the words with their translation, for this project", async () => {
    const { create, onAdded, onClose } = open();
    expect(screen.getByRole("textbox", { name: /^Term/ })).toHaveValue("berth");
    expect(translation()).toHaveFocus();
    await userEvent.type(translation()!, " køyeplass {Enter}");
    await waitFor(() => expect(onClose).toHaveBeenCalled());
    expect(create).toHaveBeenCalledExactlyOnceWith("demo", {
      project_id: "p-web",
      domain: "",
      definition: "",
      terms: [
        { text: "berth", locale: "en", status: "approved" },
        { text: "køyeplass", locale: "nb", status: "approved" },
      ],
    });
    expect(onAdded).toHaveBeenCalledWith("Added to the terms.");
  });

  it("is a suggestion from a person who does not write the terms", async () => {
    const { onAdded, propose } = open(
      {},
      { ...may("view_content", "translate"), createConcept: async (_ws, req) => stored(req) },
    );
    await waitFor(() => expect(screen.queryByRole("radio")).toBeNull());
    await userEvent.type(translation()!, "køyeplass");
    await press("Suggest");
    await waitFor(() => expect(onAdded).toHaveBeenCalledWith("Suggested. It waits for approval."));
    expect(propose).not.toHaveBeenCalled();
  });

  it("says that a term waits when the server keeps it as a suggestion", async () => {
    const { onAdded } = open({}, { createConcept: async (_ws, req) => stored(req) });
    await press("Add");
    await waitFor(() => expect(onAdded).toHaveBeenCalledWith("Suggested. It waits for approval."));
  });

  it("says that a word holds when nobody else could approve it", async () => {
    const { onAdded } = open(
      {},
      { submitChangeset: vi.fn().mockResolvedValue({ id: "cs-new", status: "merged" }) },
    );
    await choose("Do not use");
    await press("Suggest");
    await waitFor(() => expect(onAdded).toHaveBeenCalledWith("Added to the terms."));
  });

  it.each([
    ["Do not translate", { do_not_translate: true }, "approved"],
    ["Do not use", {}, "forbidden"],
  ])("sends a word for approval: %s", async (use, flag, status) => {
    const { create, propose, submit, onAdded } = open();
    await choose(use);
    expect(translation()).toBeNull();
    await press("Suggest");
    await waitFor(() => expect(onAdded).toHaveBeenCalledWith("Suggested. It waits for approval."));
    expect(create).not.toHaveBeenCalled();
    expect(propose).toHaveBeenCalledWith("demo", "cs-new", {
      op: "concept.create",
      payload: {
        concept: {
          id: expect.stringMatching(/^[0-9a-f]{32}$/),
          project_id: "p-web",
          properties: { project_id: "p-web" },
          domain: "",
          definition: "",
          ...flag,
          terms: [{ text: "berth", locale: "en", status }],
          created_at: expect.any(String),
          updated_at: expect.any(String),
        },
      },
    });
    expect(submit).toHaveBeenCalledWith("demo", "cs-new");
  });

  it("asks for no translation on the original", async () => {
    const { create } = open({ locale: undefined });
    expect(translation()).toBeNull();
    expect(screen.getByRole("radio", { name: "Use" })).toBeChecked();
    await press("Add");
    await waitFor(() => expect(create).toHaveBeenCalled());
    expect(create.mock.calls[0][1].terms).toHaveLength(1);
  });

  it("says that the words are a term already", async () => {
    const known = [
      { term: "Berth", renderings: ["køyeplass"] },
      { term: "Seaside", keep: true },
      { term: "boat", avoid: true },
    ];
    open({ known });
    expect(screen.getByRole("textbox", { name: /^Term/ })).toHaveAccessibleDescription(
      "Already a term: køyeplass",
    );
    const term = screen.getByRole("textbox", { name: /^Term/ });
    const says = async (words: string) => {
      await userEvent.clear(term);
      await userEvent.type(term, words);
      return term;
    };
    expect(await says("seaside")).toHaveAccessibleDescription("Already a term: do not translate");
    expect(await says("boat")).toHaveAccessibleDescription("Already a term: do not use");
    expect(await says("boats")).not.toHaveAccessibleDescription();
  });

  describe("that the project uses with no translation yet", () => {
    const held: ConceptInfo = {
      id: "c-9",
      domain: "ferries",
      definition: "A bed on board.",
      terms: [{ text: "berth", locale: "en", status: "preferred" }],
      created_at: "",
      updated_at: "",
      revision: "r7",
    };
    const known = [{ id: "c-9", term: "berth", renderings: [] }];

    it.each([
      ["holds", held, "Added to the terms."],
      ["waits", null, "Suggested. It waits for approval."],
    ])("gives that term the translation, which %s", async (_, answer, said) => {
      const updateConcept = vi.fn(async () => answer);
      const { create, onAdded } = open({ known }, { updateConcept });
      expect(screen.getByRole("textbox", { name: /^Term/ })).toHaveAccessibleDescription(
        /^Already a term, with no translation into Norwegian/,
      );
      expect(screen.queryByRole("radio")).toBeNull();
      expect(screen.getByRole("button", { name: "Add" })).toBeDisabled();
      await userEvent.type(translation()!, "køyeplass{Enter}");
      await waitFor(() => expect(onAdded).toHaveBeenCalledWith(said));
      expect(create).not.toHaveBeenCalled();
      expect(updateConcept).toHaveBeenCalledExactlyOnceWith("demo", "c-9", {
        changes: [{ field: "terms", now: { text: "køyeplass", locale: "nb", status: "approved" } }],
      });
    });
  });

  it("keeps what was typed when the term is turned down", async () => {
    const { onClose, onAdded } = open(
      {},
      { createConcept: () => Promise.reject(new Error("no answer")) },
    );
    await userEvent.type(translation()!, "køyeplass");
    await press("Add");
    expect(await screen.findByText("The term was not added")).toBeInTheDocument();
    expect(translation()).toHaveValue("køyeplass");
    expect(onClose).not.toHaveBeenCalled();
    expect(onAdded).not.toHaveBeenCalled();
  });
});
