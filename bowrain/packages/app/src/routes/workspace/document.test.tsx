// @vitest-environment jsdom
//
// The page a link to a place opens, in a router and over a server of its own:
// what it asks for, where it goes, and the links it gives out.
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  Outlet,
  RouterProvider,
} from "@tanstack/react-router";
import type {
  ChangeResult,
  ChangeSet,
  Passage,
  PassageAccess,
  PassageMark,
  PassageOwner,
  PassageRequest,
  PassageText,
  PassageUnit,
} from "@neokapi/contract-types";
import { passageLink } from "@neokapi/kapi-format";
import type { ReaderFile } from "@neokapi/project-screens";
import {
  ApiProvider,
  RestApiAdapter,
  WorkspaceProvider,
  type JobState,
  type PermissionName,
  type ProposedChanges,
  type Workspace,
} from "@neokapi/ui";
import userEvent from "@testing-library/user-event";
import { passageHistory, passageRouteOptions } from "../../passage-link";
import { DocumentRoute } from "./document";

const DOC = "docs/kunde/prices list.md";
const SITE = { workspace: "acme", project: "p1", stream: "main" };

const said = (says: string, rev: string) => ({ rev, runs: [{ text: says }] });
const units: PassageUnit[] = [
  ["h1", "heading", "Prices", "Priser"],
  ["p1", "paragraph", "The price holds for a year.", "Prisen gjelder i ett år."],
  ["p2", "paragraph", "Ask before you order more.", "Spør før du bestiller mer."],
].map(([block, role, source, edition]) => ({
  ref: { doc: DOC, block },
  role: role as PassageUnit["role"],
  source: said(source, "r:1"),
  edition: { ...said(edition, "r:2"), status: "translated", waiting: true },
}));

const at = { doc: DOC, block: "p2" };
const fix: PassageMark["fix"] = {
  op: "replace_text",
  at,
  if_match: "r:1",
  edits: [{ range: { start: { run: 0, offset: 0 }, end: { run: 0, offset: 3 } }, text: "Tell us" }],
};
/** What a check found in one text and in its translation, each with its fix. */
const marks: PassageMark[] = [
  {
    kind: "term",
    id: "t1",
    ref: at,
    span: { kind: "range", start: { run: 0, offset: 0 }, end: { run: 0, offset: 3 } },
    title: "Tell us, not Ask",
    state: "avoid",
    fails: true,
    fix,
  },
  {
    kind: "term",
    id: "t2",
    ref: { ...at, edition: "nb" },
    span: { kind: "range", start: { run: 0, offset: 0 }, end: { run: 0, offset: 5 } },
    title: "Si fra, not Spør",
    state: "avoid",
    fails: true,
    fix: { ...fix!, at: { ...at, edition: "nb" } },
  },
];

const checked: ReaderFile = {
  path: DOC,
  abs: "",
  blocks: [
    {
      id: "u-2",
      key: "p2",
      runs: [{ text: "Ask before you order more." }],
      findings: [
        { id: "f1", kind: "word", label: "Tell us, not Ask", fails: true, fixable: true, fix },
      ],
    },
    {
      id: "p1",
      runs: [{ text: "The price holds for a year." }],
      findings: [
        { id: "f2", kind: "word", label: "a year, not one", fails: true, fixable: true, fix },
      ],
    },
  ],
  document: [],
  findings: 2,
  fixable: 2,
  verdict: "failed",
  rules: [{ kind: "note", rule: "Address the reader as you.", status: "established" }],
  rules_total: 1,
  attention: [],
  refused: [],
};

const written: ChangeResult = {
  schema: "kapi.change-result/v1",
  status: "applied",
  record: "e-1",
  docs: [],
  ops: [
    {
      i: 0,
      op: "replace_text",
      status: "applied",
      at,
      invalidates: [{ edition: "nb", reason: "basis_moved" }],
    },
  ],
};
const proposed: ProposedChanges = { proposals: [{ id: "sp-1", at }], refused: [] };

const project = {
  id: "p1",
  name: "Prices",
  default_source_language: "en",
  target_languages: ["nb", "de"],
};
const queue = {
  entries: [],
  counts: { kinds: [], languages: [{ locale: "nb", waiting: 2 }] },
};
const context = {
  neighbourhood: { key: "p2", window: 2 },
  point: { default: true, terms_total: 0 },
  terms: [
    {
      source_term: "order",
      target_terms: ["bestiller"],
      domain: "",
      status: "approved",
      start: 15,
      end: 20,
    },
  ],
  notes: [],
  judgement: { findings: [] },
  history: { match: { score: 100, source: "Ask first.", target: "Spør først.", kind: "exact" } },
  provenance: {},
};

/** What the translation said before the reader's visit, most recent first. */
const history = ["Spør før du bestiller mer.", "Spør oss."].map((text, i) => ({
  seq: 2 - i,
  changeType: "target_modified",
  text,
  codedText: JSON.stringify([{ text }]),
  origin: "ai",
  author: "",
  timestamp: "2026-12-20T09:00:00Z",
}));
const notes = [
  { id: "n1", blockId: "p2", author: "Me", text: "Is this so?", createdAt: "", removable: true },
];
const languages = {
  blocks: [{ ref: at, editions: { de: { rev: "r:3", text: "Fragen Sie.", status: "draft" } } }],
};

const answer = ({ ref, only }: PassageRequest): Passage => ({
  schema: "kapi.passage/v1",
  ref,
  ...(only && { only }),
  counts: { all: 3, untranslated: 0, waiting: 3, rejected: 0, failing: 0 },
  ...(ref.words ? { words: { found: false } } : {}),
  document: { doc: DOC, title: "Prices", language: "en" },
  container: { kind: "document", title: "Prices", more_before: false, more_after: false },
  units,
  rung: "laid_out",
  ladder: [{ rung: "laid_out", reached: true }],
  marks: [
    ...(ref.edition ? marks : marks.slice(0, 1)),
    { kind: "note", id: "n1", ref: at, title: "Is this so?" },
  ],
});

afterEach(cleanup);

const editor = () =>
  document.querySelector<HTMLElement>('[data-slot="text-editor"] [contenteditable]')!;

/** Rewrites the words in the editor. jsdom sends it no typing. */
function rewrite(from: string, to: string) {
  const { __lexicalEditor: lexical } = editor() as unknown as {
    __lexicalEditor: {
      getEditorState(): { toJSON(): unknown };
      parseEditorState(json: string): unknown;
      setEditorState(state: unknown): void;
    };
  };
  const state = JSON.stringify(lexical.getEditorState().toJSON());
  expect(state).toContain(from);
  act(() => lexical.setEditorState(lexical.parseEditorState(state.replace(from, to))));
}

describe("the page of a document", () => {
  const copied: string[] = [];
  beforeEach(() => {
    copied.length = 0;
    const writeText = async (link: string) => void copied.push(link);
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText } });
  });

  function open(
    link: string,
    {
      may = ["view_content"],
      result = written,
      owner,
      text,
      job,
    }: {
      job?: () => Partial<JobState>;
      may?: PermissionName[];
      result?: ChangeResult;
      owner?: PassageOwner;
      text?: Partial<PassageText>;
    } = {},
  ) {
    const urls: string[] = [];
    const asked: PassageRequest[] = [];
    const sent: { to: string; set: ChangeSet }[] = [];
    const concepts: unknown[] = [];
    const api = new RestApiAdapter("", null, async (url, init) => {
      urls.push(decodeURIComponent(url.replace(/\+/g, " ")));
      if (url.endsWith("/passages/read")) {
        asked.push(JSON.parse(String(init?.body)));
        const passage = answer(asked[asked.length - 1]);
        const units = passage.units.map((u) => ({
          ...u,
          source: { ...u.source, ...text },
          edition: u.edition && { ...u.edition, ...text },
        }));
        return Response.json({ ...passage, units, document: { ...passage.document, owner } });
      }
      if (url.endsWith("/permissions")) return Response.json({ permissions: may, languages: [] });
      if (url.includes("/reader/main?item=")) return Response.json(checked);
      if (url.endsWith("/p1?view=summary")) return Response.json(project);
      if (url.includes("/review/queue?")) return Response.json(queue);
      if (url.includes("/review-context?")) return Response.json(context);
      if (url.endsWith("/context/redraft?stream=main")) return Response.json({ job_id: "j1" });
      if (url.includes("/history?")) return Response.json(history);
      if (url.endsWith("/notes")) return Response.json(notes);
      if (url.endsWith("/changes/read")) return Response.json(languages);
      if (url.endsWith("/concepts") && init?.method === "POST") {
        concepts.push(JSON.parse(String(init.body)));
        return Response.json(concepts[0], { status: 202 });
      }
      if (url.endsWith("/jobs/j1")) return Response.json({ id: "j1", ...job?.() });
      const change = /\/streams\/main\/(changes(?:\/propose)?)$/.exec(url);
      if (!change) return Response.json([]);
      sent.push({ to: change[1], set: JSON.parse(String(init?.body)) });
      return Response.json(change[1] === "changes" ? result : proposed);
    });
    const root = createRootRoute({ component: Outlet });
    const workspace = createRoute({
      getParentRoute: () => root,
      path: "$workspace",
      beforeLoad: () => ({ activeWorkspace: { slug: "acme" } }),
    });
    const page = createRoute({
      getParentRoute: () => workspace,
      path: "p/$projectId/s/$stream/at/$",
      component: DocumentRoute,
      ...passageRouteOptions,
    });
    const addresses = passageHistory(createMemoryHistory({ initialEntries: ["/"] }));
    addresses.push(link);
    const router = createRouter({
      routeTree: root.addChildren([workspace.addChildren([page])]),
      history: addresses,
    });
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ApiProvider adapter={api}>
          <WorkspaceProvider initialWorkspace={{ slug: "acme" } as Workspace}>
            <RouterProvider router={router} />
          </WorkspaceProvider>
        </ApiProvider>
      </QueryClientProvider>,
    );
    return { asked, urls, history: addresses, sent, concepts };
  }

  const link = (at: { block?: string; edition?: string; words?: string }) =>
    passageLink({ ...SITE, server: window.location.origin, doc: DOC, ...at });
  const path = (at: Parameters<typeof link>[0]) => link(at).slice(window.location.origin.length);
  const place = () => document.querySelector("[data-passage-place]")?.textContent;

  it("reads the document at the place the link names, with its edition and its words", async () => {
    const at = { block: "p1", edition: "nb", words: "gjelder i to år" };
    const { asked, urls } = open(path(at));
    await waitFor(() => expect(place()).toContain("Prisen gjelder i ett år."));
    expect(asked).toEqual([{ ref: { doc: DOC, ...at }, extent: "document" }]);
    for (const url of urls) expect(url).not.toContain("gjelder");
    expect(document.title).toBe(`${DOC} · Bowrain`);
  });

  it("follows the reader in its address, without a step back for each text", async () => {
    const { asked, history } = open(path({ block: "p1", edition: "nb", words: "ett år" }));
    fireEvent.click(await screen.findByText("før du bestiller mer."));
    await waitFor(() => expect(place()).toContain("Spør før du bestiller mer."));
    expect(history.location.href).toBe(path({ block: "p2", edition: "nb" }));
    expect(history.location.state.exactWords).toBeUndefined();
    expect(asked).toHaveLength(1);
    act(() => history.back());
    expect(history.location.href).toBe("/");
  });

  it("narrows the document, and puts the words searched for in no address", async () => {
    const { asked, history, urls } = open(path({ block: "p2", edition: "nb" }));
    fireEvent.click(await screen.findByRole("button", { name: /^Waiting for approval ?3$/ }));
    await waitFor(() => expect(asked[1]?.only).toEqual({ standing: "waiting" }));
    const narrowed = `${path({ block: "p2", edition: "nb" })}&show=waiting`;
    expect(history.location.href).toBe(narrowed);

    const find = screen.getByRole("searchbox", { name: "Find in the document" });
    await userEvent.type(find, "bestiller{Enter}");
    await waitFor(() => expect(asked).toHaveLength(3));
    expect(asked[2]).toEqual({
      ref: { doc: DOC, edition: "nb" },
      extent: "document",
      only: { text: "bestiller", standing: "waiting" },
    });
    await waitFor(() => expect(place()).toContain("Priser"));
    fireEvent.click(await screen.findByText(/før du bestiller mer/));
    await waitFor(() => expect(place()).toContain("Spør"));
    expect(history.location.href).toBe(narrowed);
    expect(history.location.state.find).toBe("bestiller");
    expect(asked).toHaveLength(3);
    fireEvent.click(screen.getByRole("button", { name: "Copy link" }));
    await waitFor(() => expect(copied).toEqual([link({ block: "p2", edition: "nb" })]));
    for (const url of urls) expect(url).not.toContain("bestiller");
  });

  it("gives out the link that opens the place", async () => {
    open(path({ block: "p2" }));
    fireEvent.click(await screen.findByRole("button", { name: "Copy link" }));
    expect(copied).toEqual([link({ block: "p2" })]);
  });

  describe("putting right what was found", () => {
    const fixes = () =>
      [...document.querySelectorAll("[data-passage-fix]")].map((li) => li.textContent);

    it("writes a fix for a member who edits the source, and reads the text again", async () => {
      const { asked, sent } = open(path({ block: "p2" }), { may: ["view_content", "edit_source"] });
      fireEvent.click(await screen.findByRole("button", { name: /^Fix: write “Tell us”/ }));
      expect(await screen.findByText("Fixed. 1 translation needs an update.")).toBeTruthy();
      expect(sent).toEqual([
        {
          to: "changes",
          set: { schema: "kapi.change/v1", note: "Tell us, not Ask", ops: [fix] },
        },
      ]);
      await waitFor(() => expect(asked).toHaveLength(2));
    });

    it("proposes it for a member who reviews", async () => {
      const { sent } = open(path({ block: "p2" }), { may: ["view_content", "review"] });
      fireEvent.click(await screen.findByRole("button", { name: "Suggest this change" }));
      expect(await screen.findByText("Suggested. It waits for approval.")).toBeTruthy();
      expect(sent.map(({ to, set }) => [to, set.ops])).toEqual([["changes/propose", [fix]]]);
    });

    it("offers a member who translates the fixes of the translation alone", async () => {
      open(path({ block: "p2", edition: "nb" }), { may: ["view_content", "translate"] });
      const button = await screen.findByRole("button", { name: /^Fix: write/ });
      expect(button.closest("[data-passage-fix]")?.textContent).toContain("Spør");
      expect(fixes()).toHaveLength(1);
    });

    it("offers nothing to a member who only reads, who sees what was found", async () => {
      open(path({ block: "p2" }));
      await screen.findByText("Ask");
      expect(document.querySelector('[aria-description="Term: Tell us, not Ask"]')).toBeTruthy();
      expect(fixes()).toEqual([]);
      expect(screen.queryByRole("button", { name: /Fix|Suggest/ })).toBeNull();
    });

    it("says why the server turned a fix down", async () => {
      const refused: ChangeResult = {
        ...written,
        status: "refused",
        ops: [
          {
            i: 0,
            op: "replace_text",
            status: "refused",
            error: { code: "stale", message: "the edition is at r:9" },
            current: { rev: "r:9" },
          },
        ],
      };
      open(path({ block: "p2" }), { may: ["view_content", "edit_source"], result: refused });
      fireEvent.click(await screen.findByRole("button", { name: /^Fix: write/ }));
      expect((await screen.findByRole("alert")).textContent).toBe(
        "Somebody changed this block. You now see it as it is.",
      );
    });
  });

  describe("the findings and the rules of the document", () => {
    async function panel() {
      fireEvent.click(await screen.findByRole("button", { name: "About the text" }));
      const sheet = within(await screen.findByRole("dialog", { name: "About the text" }));
      await sheet.findByText("Address the reader as you.");
      return sheet;
    }

    it("list the rules for the language the document is read in", async () => {
      const { urls } = open(path({ block: "p1", edition: "nb" }));
      fireEvent.click(await screen.findByRole("button", { name: "About the text" }));
      const sheet = within(await screen.findByRole("dialog", { name: "About the text" }));
      await userEvent.setup().click(sheet.getByRole("tab", { name: "Document" }));
      await sheet.findByText("Address the reader as you.");
      expect(urls).toContainEqual(expect.stringMatching(/\/reader\/main\?item=.*&language=nb$/));
    });

    it("lead to the text of a finding", async () => {
      const { history } = open(path({ block: "p1" }));
      fireEvent.click((await panel()).getByRole("button", { name: /Tell us, not Ask/ }));
      await waitFor(() => expect(history.location.href).toBe(path({ block: "p2" })));
      expect(screen.queryByRole("dialog")).toBeNull();
    });

    it("write every fix at once, for a member who edits the source", async () => {
      const { sent } = open(path({}), { may: ["view_content", "edit_source"] });
      const sheet = await panel();
      fireEvent.click(sheet.getByRole("button", { name: "Fix all 2" }));
      expect(await sheet.findByText("Fixed. 1 translation needs an update.")).toBeTruthy();
      expect(sent.map(({ to, set }) => [to, set.ops])).toEqual([["changes", [fix, fix]]]);
    });
  });

  describe("the languages of the document", () => {
    const language = () => screen.findByRole("combobox", { name: "Language" });

    it("lead to the same text in another language, with what waits in each", async () => {
      const { history } = open(path({ block: "p2" }));
      fireEvent.click(await language());
      const options = () => screen.getAllByRole("option").map((o) => o.textContent);
      await waitFor(() =>
        expect(options()).toEqual(["Englishen· original", "Norwegian Bokmålnb2", "Germande"]),
      );
      fireEvent.click(screen.getAllByRole("option")[1]);
      await waitFor(() => expect(history.location.href).toBe(path({ block: "p2", edition: "nb" })));
      expect((await language()).textContent).toContain("Norwegian Bokmål");
    });

    it("lead back to the original", async () => {
      const { history } = open(path({ block: "p2", edition: "nb" }));
      fireEvent.click(await language());
      fireEvent.click((await screen.findAllByRole("option"))[0]);
      await waitFor(() => expect(history.location.href).toBe(path({ block: "p2" })));
    });
  });

  describe("writing in the document", () => {
    const acts = () =>
      [...document.querySelectorAll<HTMLElement>('[data-slot="text-acts"] button')].map(
        (b) => b.firstChild?.textContent,
      );
    const translation = path({ block: "p2", edition: "nb" });

    it("offers each act to a member who may do it", async () => {
      const offered = async (to: string, may: PermissionName[]) => {
        open(to, { may: ["view_content", ...may] });
        await screen.findByRole("button", { name: "Copy link" });
        const shown = acts();
        cleanup();
        return shown;
      };
      expect(await offered(translation, [])).toEqual([]);
      // A rejection ends the wait for a reviewer, so it is a reviewer's.
      expect(await offered(translation, ["translate"])).toEqual(["Edit"]);
      expect(await offered(translation, ["translate", "review"])).toEqual([
        "Edit",
        "Reject",
        "Approve",
      ]);
      // No decision is recorded on the wording for one tone or channel.
      const formal = path({ block: "p2", edition: "nb;tone=formal" });
      expect(await offered(formal, ["translate", "review"])).toEqual(["Edit"]);
      expect(await offered(path({ block: "p2" }), ["edit_source"])).toEqual(["Edit"]);
      expect(await offered(path({ block: "p2" }), ["review"])).toEqual(["Suggest a change"]);
      expect(await offered(path({ block: "p2" }), ["translate"])).toEqual([]);
    });

    it("offers neither an edit nor a draft of a text the member may not change", async () => {
      const offered = async (to: string, may: PermissionName[], access?: PassageAccess) => {
        open(to, { may: ["view_content", ...may], text: { access, rejected: true } });
        await screen.findByRole("button", { name: "Copy link" });
        const shown = acts();
        cleanup();
        return shown;
      };
      const original = path({ block: "p2" });
      expect(await offered(translation, ["translate"])).toEqual(["Edit", "Draft again"]);
      expect(await offered(translation, ["translate"], { state: "restricted" })).toEqual([]);
      const mine = { state: "restricted", yours: true } as const;
      expect(await offered(translation, ["translate"], mine)).toEqual(["Edit", "Draft again"]);
      // A decision changes no wording.
      const out = { state: "published" } as const;
      expect(await offered(translation, ["translate", "review"], out)).toEqual([
        "Reject",
        "Approve",
      ]);
      expect(await offered(original, ["edit_source"], out)).toEqual([]);
      expect(await offered(original, ["edit_source", "review"], out)).toEqual(["Suggest a change"]);
    });

    it("offers no edit of an original that a repository owns, and names it", async () => {
      open(path({ block: "p2" }), {
        may: ["view_content", "edit_source", "review"],
        owner: { kind: "repository", name: "acme/site" },
      });
      expect(await screen.findByText("Edited in acme/site")).toBeTruthy();
      expect(acts()).toEqual([]);
    });

    it("approves the wording, and reads the document and what waits again", async () => {
      const { sent, asked, urls } = open(translation, { may: ["view_content", "review"] });
      fireEvent.click(await screen.findByRole("button", { name: "Approve" }));
      await waitFor(() => expect(asked).toHaveLength(2));
      expect(sent.map(({ to, set }) => [to, set.ops])).toEqual([
        [
          "changes",
          [
            {
              op: "decide",
              at: { doc: DOC, block: "p2", edition: "nb" },
              if_match: "r:2",
              basis: "r:1",
              outcome: "establish",
            },
          ],
        ],
      ]);
      expect(sent[0].set.require_basis).toBe(true);
      await waitFor(() => expect(urls.filter((u) => u.includes("/review/queue?"))).toHaveLength(2));
    });

    it("stays at a text that is not saved, and asks before it leaves the page", async () => {
      const { history } = open(translation, { may: ["view_content", "translate"] });
      fireEvent.click(await screen.findByRole("button", { name: "Edit" }));
      rewrite("Spør", "Si fra");
      await waitFor(() => expect(screen.getByRole("button", { name: "Save" })).toBeEnabled());
      fireEvent.click(screen.getByText("Prisen gjelder i ett år."));
      expect(await screen.findByText("Save or cancel first")).toBeTruthy();
      expect(history.location.href).toBe(translation);

      act(() => history.push("/elsewhere"));
      const asks = within(await screen.findByRole("dialog", { name: "Leave without saving?" }));
      fireEvent.click(asks.getByRole("button", { name: "Stay" }));
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      expect(history.location.href).toBe(translation);
      expect(editor().textContent).toContain("Si fra");

      act(() => history.push("/elsewhere"));
      fireEvent.click(await screen.findByRole("button", { name: "Leave" }));
      await waitFor(() => expect(history.location.href).toBe("/elsewhere"));
    });
  });

  describe("a new draft", () => {
    const rejected = { waiting: false, rejected: true };
    const ask = async (job: () => Partial<JobState>, text: Partial<PassageText>) => {
      const page = open(path({ block: "p2", edition: "nb" }), {
        may: ["view_content", "translate"],
        text,
        job,
      });
      fireEvent.click(await screen.findByRole("button", { name: "Draft again" }));
      return page;
    };

    it("is shown once its job has written it", async () => {
      let status: JobState["status"] = "processing";
      const text: Partial<PassageText> = { ...rejected };
      const { asked, urls } = await ask(() => ({ status }), text);
      expect(await screen.findByText("Draft requested")).toBeTruthy();
      expect(asked).toHaveLength(1);
      expect(urls.filter((u) => u.endsWith("/jobs/j1"))).toHaveLength(1);

      status = "completed";
      Object.assign(text, said("Spør oss først.", "r:7"), { waiting: true, rejected: false });
      await waitFor(() => expect(place()).toContain("Spør oss først."), { timeout: 3000 });
      expect(screen.queryByText("Draft requested")).toBeNull();
      expect(asked[1]).toEqual({ ref: { doc: DOC, block: "p2", edition: "nb" }, marks: [] });
    });

    it("says that it came back with the same wording", async () => {
      await ask(() => ({ status: "completed" }), rejected);
      expect(await screen.findByText("The new draft is the same")).toBeTruthy();
      expect(screen.getByRole("button", { name: "Draft again" })).toBeTruthy();
    });

    it("says why its job wrote none", async () => {
      const error = "Who may change this text has changed since the draft was asked for.";
      await ask(() => ({ status: "failed", error }), rejected);
      expect(await screen.findByText("No draft was written")).toBeTruthy();
      expect(screen.getByText(error)).toBeTruthy();
    });
  });

  describe("what is known about a text", () => {
    async function about(link: string, may: PermissionName[]) {
      const page = open(link, { may: ["view_content", ...may] });
      fireEvent.click(await screen.findByRole("button", { name: "About the text" }));
      return { ...page, sheet: within(await screen.findByRole("dialog")) };
    }

    it("offers a recycled translation to a member who translates", async () => {
      const { sheet, sent } = await about(path({ block: "p2", edition: "nb" }), ["translate"]);
      fireEvent.click(await sheet.findByRole("button", { name: "Use this wording" }));
      await waitFor(() => expect(sent).toHaveLength(1));
      expect(sent[0].set.ops).toEqual([
        {
          op: "set_content",
          at: { doc: DOC, block: "p2", edition: "nb" },
          if_match: "r:2",
          runs: [{ text: "Spør først." }],
        },
      ]);
    });

    it("writes an earlier version back as an edit of the text", async () => {
      const { sheet, sent } = await about(path({ block: "p2", edition: "nb" }), ["translate"]);
      fireEvent.click(await sheet.findByRole("button", { name: "Earlier versions" }));
      fireEvent.click(sheet.getByRole("button", { name: "Restore" }));
      await waitFor(() => expect(sent).toHaveLength(1));
      // With the revision it was read at, and under the checks of any other edit.
      expect(sent[0].set).toEqual({
        schema: "kapi.change/v1",
        ops: [
          {
            op: "set_content",
            at: { doc: DOC, block: "p2", edition: "nb" },
            if_match: "r:2",
            runs: [{ text: "Spør oss." }],
          },
        ],
      });
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    });

    it("leads to the text in another language", async () => {
      const { sheet, history, urls } = await about(path({ block: "p2", edition: "nb" }), []);
      const head = await sheet.findByRole("button", { name: "Other languages" });
      expect(urls.some((url) => url.endsWith("/changes/read"))).toBe(false);
      fireEvent.click(head);
      fireEvent.click(await sheet.findByRole("button", { name: /Fragen Sie\./ }));
      await waitFor(() => expect(history.location.href).toBe(path({ block: "p2", edition: "de" })));
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    });

    it("deletes a note of the reader's own", async () => {
      const { sheet, sent } = await about(path({ block: "p2", edition: "nb" }), []);
      fireEvent.click(await sheet.findByRole("button", { name: "Delete note" }));
      const asks = within(await screen.findByRole("dialog", { name: "Delete this note?" }));
      fireEvent.click(asks.getByRole("button", { name: "Delete" }));
      await waitFor(() => expect(sent).toHaveLength(1));
      expect(sent[0].set.ops).toEqual([
        expect.objectContaining({ op: "unannotate", at: { doc: DOC, block: "p2" }, id: "n1" }),
      ]);
    });

    it("shows it to one who only reads, without the button", async () => {
      const { sheet } = await about(path({ block: "p2", edition: "nb" }), []);
      expect(await sheet.findByText("Spør først.")).toBeTruthy();
      expect(sheet.queryByRole("button", { name: "Use this wording" })).toBeNull();
    });

    it("opens on the document for the original, and takes a note on the text", async () => {
      const { sheet, sent } = await about(path({ block: "p2" }), []);
      expect(await sheet.findByText("Address the reader as you.")).toBeTruthy();
      const user = userEvent.setup();
      await user.click(sheet.getByRole("tab", { name: "This block" }));
      await user.type(sheet.getByRole("textbox", { name: "New note" }), "Is this so?{Enter}");
      await waitFor(() => expect(sent).toHaveLength(1));
      expect(sent[0].set.ops).toEqual([
        expect.objectContaining({
          op: "annotate",
          at: { doc: DOC, block: "p2" },
          value: { text: "Is this so?" },
        }),
      ]);
    });
  });

  describe("words of the original", () => {
    const translator: PermissionName[] = ["view_content", "translate"];
    /** Selects words the original says at the place, as a reader does. */
    function select(words: string) {
      const drawn = document.querySelector('[data-passage-place] [data-passage-side="source"]')!;
      const nodes = document.createTreeWalker(drawn, NodeFilter.SHOW_TEXT);
      for (let node = nodes.nextNode(); node; node = nodes.nextNode()) {
        const at = node.textContent!.indexOf(words);
        if (at >= 0) document.getSelection()!.setBaseAndExtent(node, at, node, at + words.length);
      }
      expect(String(document.getSelection())).toBe(words);
      act(() => void document.dispatchEvent(new Event("selectionchange")));
    }
    const add = () => screen.queryByRole("button", { name: "Add a term" });

    it("are added to the terms from the page, which reads its rules again", async () => {
      const { concepts, asked, urls } = open(path({ block: "p2", edition: "nb" }), {
        may: translator,
      });
      await waitFor(() => expect(place()).toContain("Ask before you order more."));
      await screen.findByRole("button", { name: "Edit" });
      expect(add()).toBeNull();
      select("order more");
      const reads = asked.length;
      fireEvent.click(add()!);
      const dialog = within(await screen.findByRole("dialog", { name: "Add a term" }));
      expect(dialog.getByRole<HTMLInputElement>("textbox", { name: /^Term/ }).value).toBe(
        "order more",
      );
      await userEvent.type(dialog.getByRole("textbox", { name: /^Translation/ }), "bestille mer");
      await userEvent.click(dialog.getByRole("button", { name: "Suggest" }));
      expect(await screen.findByText("Suggested. It waits for approval.")).toBeTruthy();
      expect(concepts).toMatchObject([
        { project_id: "p1", terms: [{ text: "order more" }, { text: "bestille mer" }] },
      ]);
      await waitFor(() => expect(asked.length).toBeGreaterThan(reads));
      await waitFor(() =>
        expect(document.activeElement?.hasAttribute("data-passage-place")).toBe(true),
      );
      for (const url of urls) expect(url).not.toMatch(/order more|bestille/);
    });

    it("are added while their translation is written, which stays as it is", async () => {
      open(path({ block: "p2", edition: "nb" }), { may: translator });
      fireEvent.click(await screen.findByRole("button", { name: "Edit" }));
      await waitFor(() => expect(editor()).not.toBeNull());
      rewrite("mer", "flere");
      select("order more");
      fireEvent.click(add()!);
      const dialog = within(await screen.findByRole("dialog", { name: "Add a term" }));
      await userEvent.click(dialog.getByRole("button", { name: "Suggest" }));
      await screen.findByText("Suggested. It waits for approval.");
      expect(editor().textContent).toBe("Spør før du bestiller flere.");
      await waitFor(() => expect(document.activeElement).toBe(editor()));
    });

    it("are offered to nobody who only reads", async () => {
      open(path({ block: "p2", edition: "nb" }));
      await waitFor(() => expect(place()).toContain("Ask before you order more."));
      await screen.findByRole("button", { name: "Copy link" });
      select("order more");
      expect(add()).toBeNull();
    });

    it("have a translation to insert while the reader writes", async () => {
      open(path({ block: "p2", edition: "nb" }), { may: translator });
      fireEvent.click(await screen.findByRole("button", { name: "Edit" }));
      fireEvent.click(screen.getByRole("button", { name: "About the text" }));
      fireEvent.click(await screen.findByRole("button", { name: "Insert “bestiller”" }));
      await waitFor(() => expect(editor().textContent).toContain("bestiller mer.bestiller"));
      expect(screen.queryByRole("dialog")).toBeNull();
    });
  });

  it("puts no words of the document in an address it asks for", async () => {
    const { urls, sent } = open(path({ block: "p2" }), { may: ["view_content", "edit_source"] });
    fireEvent.click(await screen.findByRole("button", { name: /^Fix: write/ }));
    await screen.findByText(/^Fixed/);
    expect(sent).toHaveLength(1);
    for (const url of urls) expect(url).not.toMatch(/Tell us|Ask|order/);
  });
});
