import { describe, it, expect, vi } from "vite-plus/test";
import type { ReactNode } from "react";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { FieldSave } from "@neokapi/contract-types";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiProvider } from "../context/ApiContext";
import { WorkspaceProvider } from "../context/WorkspaceContext";
import type { ApiAdapter } from "../api/adapter";
import { apiErrorFromResponse, governedRefusalError } from "../errors/ApiError";
import type { ConceptInfo, Membership, Workspace } from "../types/api";
import type { ConceptStory } from "../types/brand-graph";
import { ConceptsSection } from "../context-hub/concepts/ConceptsSection";

const workspace: Workspace = {
  id: "ws-1",
  name: "Demo",
  slug: "demo",
  description: "",
  logo_url: "",
  type: "personal",
  role: "owner",
};

const cart: ConceptInfo = {
  id: "c-cart",
  domain: "commerce",
  definition: "The items a shopper has chosen and not yet paid for.",
  terms: [
    { text: "cart", locale: "en-US", status: "preferred" },
    { text: "basket", locale: "en-US", status: "deprecated" },
    { text: "Warenkorb", locale: "de-DE", status: "approved" },
  ],
  properties: { coordinates: "brand=kapimart" },
  created_at: "2026-06-01T09:00:00Z",
  updated_at: "2026-06-12T09:00:00Z",
};

const paiement: ConceptInfo = {
  id: "c-pay",
  revision: "rev-pay",
  domain: "commerce",
  definition: "Paying for an order.",
  terms: [
    { text: "payment", locale: "en-US", status: "proposed" },
    { text: "Paiement", locale: "fr-FR", status: "proposed" },
  ],
  created_at: "2026-06-02T09:00:00Z",
  updated_at: "2026-06-02T09:00:00Z",
};

const story: ConceptStory = {
  concept_id: "c-cart",
  entries: [
    { kind: "revision", at: "2026-06-01T09:00:00Z", actor: "u-alex", summary: "Created" },
    { kind: "revision", at: "2026-06-12T09:00:00Z", actor: "u-maria", summary: "Revised" },
  ],
};

const members: Membership[] = [
  {
    user_id: "u-alex",
    workspace_id: "ws-1",
    role: "admin",
    user: { id: "u-alex", email: "alex@acme.example", name: "Alex Romero", avatar_url: "" },
  },
  {
    user_id: "u-maria",
    workspace_id: "ws-1",
    role: "member",
    user: { id: "u-maria", email: "maria@acme.example", name: "Maria Lund", avatar_url: "" },
  },
];

function mockAdapter(overrides: Partial<ApiAdapter> = {}): ApiAdapter {
  const concepts = [cart, paiement];
  return {
    listConcepts: vi.fn().mockImplementation(async (_ws: string, params?: { q?: string }) => {
      const list = params?.q
        ? concepts.filter((c) => c.terms.some((t) => t.text.includes(params.q!)))
        : concepts;
      return { concepts: list, total_count: list.length };
    }),
    getConcept: vi
      .fn()
      .mockImplementation(async (_ws: string, id: string) => concepts.find((c) => c.id === id)),
    getConceptStatusCounts: vi.fn().mockResolvedValue({ total: 2, by_status: {} }),
    getConceptStory: vi.fn().mockResolvedValue(story),
    listConceptRelations: vi.fn().mockResolvedValue([]),
    listConceptComments: vi.fn().mockResolvedValue([]),
    listObservations: vi.fn().mockResolvedValue([]),
    listMarkets: vi.fn().mockResolvedValue([]),
    listMembers: vi.fn().mockResolvedValue(members),
    listChangesets: vi.fn().mockResolvedValue([]),
    listProjects: vi
      .fn()
      .mockResolvedValue([
        { id: "p-1", name: "Website", default_source_language: "en-US", target_languages: [] },
      ]),
    updateConcept: vi.fn().mockImplementation(async () => paiement),
    ...overrides,
  } as unknown as ApiAdapter;
}

function renderSection(ui: ReactNode, adapter: ApiAdapter) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <ApiProvider adapter={adapter}>
        <WorkspaceProvider initialWorkspace={workspace}>{ui}</WorkspaceProvider>
      </ApiProvider>
    </QueryClientProvider>,
  );
  return client;
}

describe("ConceptsSection", () => {
  it("lists one row per concept with its term, status and language count", async () => {
    renderSection(<ConceptsSection />, mockAdapter());

    const rows = await screen.findAllByTestId("concept-row");
    expect(rows).toHaveLength(2);
    expect(within(rows[0]).getByText("cart")).toBeInTheDocument();
    expect(within(rows[0]).getByText("Preferred")).toBeInTheDocument();
    // English and German: two languages, whatever their terms' statuses.
    expect(within(rows[0]).getByTitle("2 languages")).toHaveTextContent("2");
    expect(screen.getByText("2 terms")).toBeInTheDocument();
  });

  it("asks the server for a search rather than filtering a page", async () => {
    const user = userEvent.setup();
    const adapter = mockAdapter();
    renderSection(<ConceptsSection />, adapter);

    await screen.findAllByTestId("concept-row");
    await user.type(screen.getByTestId("concept-search"), "pay");

    await waitFor(() => {
      const calls = (adapter.listConcepts as ReturnType<typeof vi.fn>).mock.calls;
      expect(calls.some(([, params]) => params?.q === "pay")).toBe(true);
    });
    // A page at a time, never the whole vocabulary.
    const calls = (adapter.listConcepts as ReturnType<typeof vi.fn>).mock.calls;
    expect(calls.every(([, params]) => (params?.limit ?? 0) <= 100)).toBe(true);
    await waitFor(() => expect(screen.getAllByTestId("concept-row")).toHaveLength(1));
    expect(screen.getByText("1 match")).toBeInTheDocument();
  });

  it("selects a row and reports it, so the route can carry it", async () => {
    const user = userEvent.setup();
    const onSelect = vi.fn();
    renderSection(<ConceptsSection onSelect={onSelect} />, mockAdapter());

    const rows = await screen.findAllByTestId("concept-row");
    await user.click(rows[1]);
    expect(onSelect).toHaveBeenCalledWith("c-pay");
    expect(await screen.findByTestId("concept-view")).toHaveAttribute("data-concept", "c-pay");
  });

  it("shows the selected concept's definition, discouraged forms and languages", async () => {
    renderSection(<ConceptsSection selectedId="c-cart" />, mockAdapter());

    const detail = await screen.findByTestId("concept-view");
    expect(
      await within(detail).findByText("The items a shopper has chosen and not yet paid for."),
    ).toBeInTheDocument();
    const discouraged = within(detail).getByRole("region", { name: "Discouraged forms" });
    expect(within(discouraged).getByText("basket")).toBeInTheDocument();
    expect(within(discouraged).getByText("cart")).toBeInTheDocument();
    const languages = within(detail).getByRole("region", { name: "Terms by language" });
    expect(within(languages).getByText("Warenkorb")).toBeInTheDocument();
    // A discouraged form is not listed among the terms in use.
    expect(within(languages).queryByText("basket")).not.toBeInTheDocument();
  });

  it("names who added the concept and who changed it, from its story", async () => {
    renderSection(<ConceptsSection selectedId="c-cart" />, mockAdapter());

    const provenance = await screen.findByRole("region", { name: "Where it came from" });
    await waitFor(() => expect(within(provenance).getByText("Alex Romero")).toBeInTheDocument());
    expect(within(provenance).getByText("Maria Lund")).toBeInTheDocument();
    expect(within(provenance).getByText("Every project in the workspace")).toBeInTheDocument();
  });

  it("tells the history of a term in sentences, an entry stored before included", async () => {
    const name = `Mark "basket" (en) forbidden`;
    const op = (to: string) => ({
      op: "term.status" as const,
      payload: { concept_id: "c-cart", locale: "en", text: "basket", from: "admitted", to },
    });
    const change = (id: string, status: string, actor: string, at: string, to: string) => ({
      kind: "changeset" as const,
      at,
      actor,
      ref: id,
      summary: `${name} (${status})`,
      data: { id, name, status },
      ops: [op(to)],
    });
    const revision = (id: string, actor: string, at: string, to: string) => ({
      kind: "revision" as const,
      at,
      actor,
      summary: name,
      data: { changeset_id: id, summary: `merged change-set ${JSON.stringify(name)}` },
      ops: [op(to)],
    });
    const entries = [
      revision("cs-1", "u-alex", "2026-06-01T09:00:00Z", "forbidden"),
      change("cs-1", "merged", "u-alex", "2026-06-01T09:00:00Z", "forbidden"),
      change("cs-2", "merged", "u-maria", "2026-06-02T09:00:00Z", "admitted"),
      revision("cs-2", "u-alex", "2026-06-02T09:00:00Z", "admitted"),
      change("cs-3", "in_review", "u-maria", "2026-06-03T09:00:00Z", "forbidden"),
      { kind: "revision" as const, at: "2026-05-01T09:00:00Z", data: { changeset_id: "cs-0" } },
    ] as ConceptStory["entries"];
    renderSection(
      <ConceptsSection selectedId="c-cart" />,
      mockAdapter({
        getConceptStory: vi.fn().mockResolvedValue({ concept_id: "c-cart", entries }),
      }),
    );

    const detail = await screen.findByTestId("concept-view");
    const lines = await waitFor(() => {
      const found = [...detail.querySelectorAll("[data-slot='concept-history-entry']")];
      expect(found).toHaveLength(5);
      return found.map((li) => li.textContent ?? "");
    });
    // Newest first. A change that took effect is told once, except where
    // somebody else applied it.
    expect(lines[0]).toMatch(/^Avoid “basket”English.*Maria Lund.*Waits for approval$/);
    expect(lines[1]).toMatch(/^Set “basket” to admittedEnglish.*Maria Lund.*Applied$/);
    expect(lines[2]).toMatch(/^Changed “basket” \(English\) to Admitted.*Alex Romero/);
    expect(lines[3]).toMatch(/^Changed “basket” \(English\) to Forbidden.*Alex Romero/);
    expect(lines[4]).toMatch(/^Changed the term/);
    expect(detail.textContent).not.toMatch(/change-set|\\/);
  });

  it("opens a concept the list has not read, from its link", async () => {
    const adapter = mockAdapter({
      listConcepts: vi.fn().mockResolvedValue({ concepts: [cart], total_count: 1 }),
    });
    renderSection(<ConceptsSection selectedId="c-pay" />, adapter);

    const detail = await screen.findByTestId("concept-view");
    expect(await within(detail).findByText("Paying for an order.")).toBeInTheDocument();
    expect(adapter.getConcept).toHaveBeenCalledWith("demo", "c-pay");
  });

  it("approves a proposed headline term through the concept's terms", async () => {
    const user = userEvent.setup();
    const adapter = mockAdapter();
    renderSection(<ConceptsSection selectedId="c-pay" />, adapter);

    const approve = await screen.findByRole("button", { name: /Approve/ });
    await user.click(approve);

    await waitFor(() => expect(adapter.updateConcept).toHaveBeenCalledTimes(1));
    const [payment] = paiement.terms;
    // Only the headline term moves.
    expect(adapter.updateConcept).toHaveBeenCalledWith("demo", "c-pay", {
      changes: [{ field: "terms", was: payment, now: { ...payment, status: "approved" } }],
    });
  });

  it("offers no Approve on a concept whose headline term is already decided", async () => {
    renderSection(<ConceptsSection selectedId="c-cart" />, mockAdapter());
    await screen.findByTestId("concept-view");
    expect(screen.queryByRole("button", { name: /Approve/ })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Edit/ })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Relate/ })).toBeInTheDocument();
  });

  // The refusal the adapter raises for the server's 409.
  const refusal = governedRefusalError("a term status transition to/from forbidden or preferred");

  it("sends an edit the server refuses as governed for review, and opens its change-set", async () => {
    const user = userEvent.setup();
    const createChangeset = vi.fn().mockResolvedValue({ id: "cs-new" });
    const appendChangesetOp = vi.fn().mockResolvedValue({});
    const submitChangeset = vi.fn().mockResolvedValue({ id: "cs-new" });
    const adapter = mockAdapter({
      updateConcept: vi.fn().mockRejectedValue(refusal),
      createChangeset,
      appendChangesetOp,
      submitChangeset,
    });
    const onOpenChangeSet = vi.fn();
    renderSection(
      <ConceptsSection selectedId="c-pay" onOpenChangeSet={onOpenChangeSet} />,
      adapter,
    );

    await user.click(await screen.findByRole("button", { name: /Approve/ }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("This change needs review")).toBeInTheDocument();
    expect(createChangeset).not.toHaveBeenCalled();
    await user.click(within(dialog).getByRole("button", { name: /Send for review/ }));

    await waitFor(() => expect(onOpenChangeSet).toHaveBeenCalledWith("cs-new"));
    expect(createChangeset).toHaveBeenCalledWith("demo", {
      name: 'Mark "payment" (en-US) approved',
    });
    expect(appendChangesetOp).toHaveBeenCalledWith("demo", "cs-new", {
      op: "term.status",
      payload: {
        concept_id: "c-pay",
        locale: "en-US",
        text: "payment",
        from: "proposed",
        to: "approved",
      },
    });
    expect(submitChangeset).toHaveBeenCalledWith("demo", "cs-new");
  });

  it("stays on the term when the server puts the owner's edit in force at once", async () => {
    const user = userEvent.setup();
    const submitChangeset = vi.fn().mockResolvedValue({ id: "cs-new", status: "merged" });
    const listConcepts = vi.spyOn(mockAdapter(), "listConcepts");
    const adapter = mockAdapter({
      updateConcept: vi.fn().mockRejectedValue(refusal),
      createChangeset: vi.fn().mockResolvedValue({ id: "cs-new" }),
      appendChangesetOp: vi.fn().mockResolvedValue({}),
      submitChangeset,
      listConcepts,
    });
    const onOpenChangeSet = vi.fn();
    renderSection(
      <ConceptsSection selectedId="c-pay" onOpenChangeSet={onOpenChangeSet} />,
      adapter,
    );

    await user.click(await screen.findByRole("button", { name: /Approve/ }));
    const reads = listConcepts.mock.calls.length;
    await user.click(await screen.findByRole("button", { name: /Send for review/ }));

    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    await waitFor(() => expect(listConcepts.mock.calls.length).toBeGreaterThan(reads));
    expect(onOpenChangeSet).not.toHaveBeenCalled();
  });

  it("sends the removal of a replacement for review, and names the relation", async () => {
    const user = userEvent.setup();
    const relation = {
      id: "r-1",
      source_id: "c-cart",
      target_id: "c-pay",
      relation_type: "REPLACED_BY" as const,
      created_at: "2026-06-12T09:00:00Z",
    };
    const createChangeset = vi.fn().mockResolvedValue({ id: "cs-new" });
    const appendChangesetOp = vi.fn().mockResolvedValue({});
    const deleteConceptRelation = vi
      .fn()
      .mockRejectedValue(governedRefusalError("the removal of a REPLACED_BY relation"));
    const adapter = mockAdapter({
      listConceptRelations: vi.fn().mockResolvedValue([relation]),
      deleteConceptRelation,
      createChangeset,
      appendChangesetOp,
      submitChangeset: vi.fn().mockResolvedValue({ id: "cs-new" }),
    });
    renderSection(<ConceptsSection selectedId="c-pay" />, adapter);

    await user.click(await screen.findByRole("button", { name: "Remove relation to cart" }));
    const dialog = await screen.findByRole("dialog");
    expect(deleteConceptRelation).toHaveBeenCalledWith("demo", "c-pay", "r-1");
    expect(screen.queryByText("The relation was not removed")).not.toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: /Send for review/ }));

    await waitFor(() =>
      expect(appendChangesetOp).toHaveBeenCalledWith("demo", "cs-new", {
        op: "relation.remove",
        payload: { relation_id: "r-1", relation },
      }),
    );
    expect(createChangeset).toHaveBeenCalledWith("demo", {
      name: 'Stop replacing "cart" with "payment"',
    });
  });

  it("abandons the draft and says so when a change cannot be submitted", async () => {
    const user = userEvent.setup();
    const abandonChangeset = vi.fn().mockResolvedValue({});
    const adapter = mockAdapter({
      updateConcept: vi.fn().mockRejectedValue(refusal),
      createChangeset: vi.fn().mockResolvedValue({ id: "cs-new" }),
      appendChangesetOp: vi.fn().mockResolvedValue({}),
      submitChangeset: vi.fn().mockRejectedValue(new Error("409: the terms have changed")),
      abandonChangeset,
    });
    const onOpenChangeSet = vi.fn();
    renderSection(
      <ConceptsSection selectedId="c-pay" onOpenChangeSet={onOpenChangeSet} />,
      adapter,
    );

    await user.click(await screen.findByRole("button", { name: /Approve/ }));
    await user.click(await screen.findByRole("button", { name: /Send for review/ }));

    expect(await screen.findByText("The change was not sent for review")).toBeInTheDocument();
    expect(abandonChangeset).toHaveBeenCalledWith("demo", "cs-new");
    expect(onOpenChangeSet).not.toHaveBeenCalled();
  });

  it("saves the definition at once and sends do-not-translate for review", async () => {
    const user = userEvent.setup();
    const updateConcept = vi.fn().mockImplementation(async (_ws, _id, { changes }: FieldSave) => {
      if (changes.some((c) => c.field === "do_not_translate")) throw refusal;
      return { ...paiement, definition: "Settling an order." };
    });
    const appendChangesetOp = vi.fn().mockResolvedValue({});
    const adapter = mockAdapter({
      updateConcept,
      createChangeset: vi.fn().mockResolvedValue({ id: "cs-new" }),
      appendChangesetOp,
      submitChangeset: vi.fn().mockResolvedValue({ id: "cs-new" }),
    });
    renderSection(<ConceptsSection selectedId="c-pay" />, adapter);

    await user.click(await screen.findByRole("button", { name: /Edit/ }));
    const definition = await screen.findByLabelText("Definition");
    await user.clear(definition);
    await user.type(definition, "Settling an order.");
    await user.click(screen.getByLabelText("Do not translate"));
    await user.click(screen.getByRole("button", { name: "Save" }));
    await user.click(await screen.findByRole("button", { name: /Send for review/ }));

    await waitFor(() => expect(appendChangesetOp).toHaveBeenCalled());
    expect(updateConcept).toHaveBeenCalledTimes(2);
    expect(updateConcept.mock.calls[0][2]).toEqual({
      changes: [{ field: "definition", was: "Paying for an order.", now: "Settling an order." }],
    });
    expect(appendChangesetOp).toHaveBeenCalledWith("demo", "cs-new", {
      op: "concept.update",
      payload: { concept_id: "c-pay", do_not_translate: true },
    });
  });

  describe("while a colleague changes the same concept", () => {
    const opened = paiement.definition;

    /** Opens the edit dialog, writes a definition, and lets the page read the colleague's version. */
    async function editBeside(theirs: ConceptInfo, updateConcept: ReturnType<typeof vi.fn>) {
      const user = userEvent.setup();
      const adapter = mockAdapter({ updateConcept });
      const client = renderSection(<ConceptsSection selectedId="c-pay" />, adapter);
      await user.click(await screen.findByRole("button", { name: /Edit/ }));
      const definition = await screen.findByLabelText("Definition");
      await user.clear(definition);
      await user.type(definition, "Mine.");
      vi.mocked(adapter.getConcept).mockResolvedValue(theirs);
      const read = vi.mocked(adapter.getConcept).mock.calls.length;
      await act(() => client.invalidateQueries({ queryKey: ["concept"] }));
      expect(vi.mocked(adapter.getConcept).mock.calls.length).toBeGreaterThan(read);
      await user.click(screen.getByRole("button", { name: "Save" }));
      expect(updateConcept).toHaveBeenCalledExactlyOnceWith("demo", "c-pay", {
        changes: [{ field: "definition", was: opened, now: "Mine." }],
      });
      return definition;
    }

    it("sends only the field the person changed, and goes on from what the server answers", async () => {
      const theirs = { ...paiement, domain: "billing" };
      await editBeside(theirs, vi.fn().mockResolvedValue({ ...theirs, definition: "Mine." }));
      await waitFor(() => expect(screen.getByLabelText("Domain")).toHaveValue("billing"));
      expect(screen.getByLabelText("Definition")).toHaveValue("Mine.");
      expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
    });

    it("says so when both changed the same field, and keeps what the person wrote", async () => {
      const theirs = { ...paiement, definition: "Money for goods." };
      const refused = apiErrorFromResponse(
        409,
        JSON.stringify({
          code: "both_changed",
          error: "someone else changed the same part of this concept after you opened it",
          fields: [
            {
              change: { field: "definition", was: opened, now: "Mine." },
              theirs: theirs.definition,
            },
          ],
          current: theirs,
        }),
      );
      const definition = await editBeside(theirs, vi.fn().mockRejectedValue(refused));
      const alert = await screen.findByRole("alert");
      expect(alert).toHaveTextContent("Someone else changed this after you opened it · Definition");
      expect(definition).toHaveValue("Mine.");
    });
  });

  it("links an observation's source only for an http or https address", async () => {
    const user = userEvent.setup();
    const observation = (id: string, source: string, url: string) => ({
      id,
      workspace_id: "ws-1",
      concept_id: "c-cart",
      kind: "web" as const,
      quote: `Quote from ${source}`,
      source,
      url,
      created_by: "u-alex",
      created_at: "2026-06-10T09:00:00Z",
    });
    const adapter = mockAdapter({
      listObservations: vi
        .fn()
        .mockResolvedValue([
          observation("o-1", "Rival landing page", "https://example.com/rival"),
          observation("o-2", "Planted note", "javascript:alert(document.cookie)"),
        ]),
    });
    renderSection(<ConceptsSection selectedId="c-cart" />, adapter);

    await user.click(await screen.findByRole("tab", { name: "Evidence" }));
    const safe = await screen.findByText("Rival landing page");
    expect(safe.closest("a")).toHaveAttribute("href", "https://example.com/rival");
    expect(safe.closest("a")).toHaveAttribute("rel", "noopener noreferrer");

    // A script address is the source's name alone: there is nothing to click.
    const planted = screen.getByText("Planted note");
    expect(planted.closest("a")).toBeNull();
    expect(document.querySelector('a[href^="javascript:"]')).toBeNull();
  });

  it("says the workspace has no concepts yet", async () => {
    const adapter = mockAdapter({
      listConcepts: vi.fn().mockResolvedValue({ concepts: [], total_count: 0 }),
    });
    renderSection(<ConceptsSection />, adapter);
    expect(await screen.findByText("No terms yet")).toBeInTheDocument();
  });

  it("says every concept is waiting on a review when a change-set holds them", async () => {
    const adapter = mockAdapter({
      listConcepts: vi.fn().mockResolvedValue({ concepts: [], total_count: 0 }),
      listChangesets: vi.fn().mockResolvedValue([
        {
          id: "cs-1",
          workspace_id: "ws-1",
          name: "Import the store's terms",
          status: "in_review",
          created_by: "u-alex",
          created_at: "2026-06-01T00:00:00Z",
          updated_at: "2026-06-13T00:00:00Z",
          submitted_at: "2026-06-13T00:00:00Z",
          ops_count: 57,
        },
      ]),
    });
    renderSection(<ConceptsSection />, adapter);
    expect(await screen.findByText("Every term here is waiting on a review")).toBeInTheDocument();
    expect(screen.getByText("Import the store's terms")).toBeInTheDocument();
  });
});
