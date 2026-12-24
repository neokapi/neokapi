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
  PassageMark,
  PassageRequest,
  PassageUnit,
} from "@neokapi/contract-types";
import { passageLink } from "@neokapi/kapi-format";
import type { ReaderFile } from "@neokapi/project-screens";
import {
  ApiProvider,
  RestApiAdapter,
  WorkspaceProvider,
  type PermissionName,
  type ProposedChanges,
  type Workspace,
} from "@neokapi/ui";
import { passageHistory, passageSearch } from "../../passage-link";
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
  edition: said(edition, "r:2"),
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

const answer = ({ ref }: PassageRequest): Passage => ({
  schema: "kapi.passage/v1",
  ref,
  ...(ref.words ? { words: { found: false } } : {}),
  document: { doc: DOC, title: "Prices", language: "en" },
  container: { kind: "document", title: "Prices", more_before: false, more_after: false },
  units,
  rung: "laid_out",
  ladder: [{ rung: "laid_out", reached: true }],
  marks: ref.edition ? marks : marks.slice(0, 1),
});

afterEach(cleanup);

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
    }: { may?: PermissionName[]; result?: ChangeResult } = {},
  ) {
    const urls: string[] = [];
    const asked: PassageRequest[] = [];
    const sent: { to: string; set: ChangeSet }[] = [];
    const api = new RestApiAdapter("", null, async (url, init) => {
      urls.push(decodeURIComponent(url.replace(/\+/g, " ")));
      if (url.endsWith("/passages/read")) {
        asked.push(JSON.parse(String(init?.body)));
        return Response.json(answer(asked[asked.length - 1]));
      }
      if (url.endsWith("/permissions")) return Response.json({ permissions: may, languages: [] });
      if (url.includes("/reader/main?item=")) return Response.json(checked);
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
      validateSearch: passageSearch,
    });
    const history = passageHistory(createMemoryHistory({ initialEntries: ["/"] }));
    history.push(link);
    const router = createRouter({
      routeTree: root.addChildren([workspace.addChildren([page])]),
      history,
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
    return { asked, urls, history, sent };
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
        "Somebody changed this text. You now see it as it is.",
      );
    });
  });

  describe("the findings and the rules of the document", () => {
    async function panel() {
      fireEvent.click(await screen.findByRole("button", { name: "Findings and rules" }));
      const sheet = within(await screen.findByRole("dialog", { name: "Findings and rules" }));
      await sheet.findByText("Address the reader as you.");
      return sheet;
    }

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

  it("puts no words of the document in an address it asks for", async () => {
    const { urls, sent } = open(path({ block: "p2" }), { may: ["view_content", "edit_source"] });
    fireEvent.click(await screen.findByRole("button", { name: /^Fix: write/ }));
    await screen.findByText(/^Fixed/);
    expect(sent).toHaveLength(1);
    for (const url of urls) expect(url).not.toMatch(/Tell us|Ask|order/);
  });
});
