import { describe, it, expect, vi, beforeEach, afterEach } from "vite-plus/test";
import {
  keptRulesFixture,
  readerFileFixture,
  rulesDecideViewFixture,
} from "@neokapi/project-screens/fixtures.ts";
import { queueTotal } from "@neokapi/project-screens";
import { addNote, contentChangeSet } from "@neokapi/editor";
import { RestApiAdapter } from "../api/rest-adapter";
import { conflictRefusal } from "../hooks/useConflictsApi";

// The project screens' routes on the server (bowrain/server
// handlers_rules_decide.go and handlers_map_reader.go). The Overview, Reader,
// Decide and kept-rule bodies are the JSON host/screens marshals for each
// screen, pinned by its fixtures test, which the server answers with; the
// other bodies are the ones the handler tests decode.

function mockFetch(body: unknown, status = 200) {
  const fetchMock = vi.fn().mockResolvedValue({
    ok: status < 400,
    status,
    json: async () => body,
    text: async () => JSON.stringify(body),
    headers: { get: () => null },
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

/** The path, query and init of the first request the adapter made. */
function call(fetchMock: ReturnType<typeof mockFetch>, n = 0) {
  const [url, init] = fetchMock.mock.calls[n] as [string, RequestInit | undefined];
  const u = new URL(url);
  return {
    path: u.pathname,
    query: Object.fromEntries(u.searchParams),
    method: init?.method ?? "GET",
    body: init?.body ? JSON.parse(String(init.body)) : undefined,
  };
}

beforeEach(() => {
  vi.restoreAllMocks();
});

afterEach(() => {
  vi.unstubAllGlobals();
});

const api = () => new RestApiAdapter("http://server");

describe("the review queue", () => {
  it("leaves out the items and the counts of a kind this app does not know", async () => {
    const waits = (kind: string) => ({ id: kind, kind, line: kind });
    mockFetch({
      entries: [waits("change"), waits("riddle"), waits("translation")],
      counts: {
        kinds: [
          { kind: "change", waiting: 1 },
          { kind: "riddle", waiting: 7 },
        ],
        languages: [{ locale: "nb", waiting: 1 }],
      },
      next: "p2",
    });
    const page = await api().getReviewQueue("acme", { limit: 50 });
    expect(page.entries.map((e) => e.kind)).toEqual(["change", "translation"]);
    expect(queueTotal(page.counts)).toBe(1);
    expect(page.counts?.languages).toHaveLength(1);
    expect(page.next).toBe("p2");
  });

  it("settles a conflict for the texts that were shown", async () => {
    const answer = { answer: "text", runs: [{ text: "Pay by card." }], shown: "r:1+r:2" } as const;
    const fetchMock = mockFetch({ ok: true, run_started: true });
    await expect(
      api().decideConflict("acme", "proj 1", "cf/1", { ...answer, runs: [...answer.runs] }),
    ).resolves.toEqual({ ok: true, run_started: true });
    expect(call(fetchMock)).toEqual({
      path: "/api/v1/acme/proj%201/conflicts/cf%2F1/decide",
      query: {},
      method: "POST",
      body: answer,
    });
  });

  it("takes the texts as they are now out of a refused answer", async () => {
    const entry = { id: "cf-1", kind: "conflict", line: "Pay." };
    const refused = async (status: number, body: unknown) => {
      mockFetch(body, status);
      return conflictRefusal(
        await api()
          .decideConflict("acme", "p1", "cf-1", { answer: "server", shown: "r:1+r:2" })
          .catch((e: unknown) => e),
      );
    };
    expect(await refused(409, { code: "stale", error: "changed", entry })).toEqual({ now: entry });
    expect(await refused(404, { code: "conflict_ended", error: "ended" })).toEqual({ ended: true });
    expect(await refused(404, { error: "not found" })).toBeUndefined();
    expect(await refused(422, { error: "a code is missing" })).toBeUndefined();
  });
});

describe("the Reader and the check of the original texts", () => {
  it("reads one item for the Reader by its name, on main when no stream is named", async () => {
    const fetchMock = mockFetch(readerFileFixture);
    const out = await api().getReaderFile("acme", "p1", "docs/release notes.md");
    expect(call(fetchMock)).toMatchObject({
      path: "/api/v1/acme/p1/reader/main",
      query: { item: "docs/release notes.md" },
    });
    expect(out.blocks).toHaveLength(readerFileFixture.blocks.length);
    await api().getReaderFile("acme", "p1", "docs/faq.md", undefined, "fr-CA");
    expect(call(fetchMock, 1).query).toEqual({ item: "docs/faq.md", language: "fr-CA" });
  });

  it("starts the project-wide check and follows its job", async () => {
    const started = mockFetch({ job_id: "job-7" }, 202);
    await expect(api().runProjectChecks("acme", "p1")).resolves.toEqual({ job_id: "job-7" });
    expect(call(started)).toMatchObject({ path: "/api/v1/acme/p1/map/main/check", method: "POST" });

    vi.unstubAllGlobals();
    const job = mockFetch({ id: "job-7", status: "processing", progress: 40, total_blocks: 5 });
    await expect(api().getJob("acme", "job-7")).resolves.toMatchObject({
      status: "processing",
      progress: 40,
    });
    expect(call(job).path).toBe("/api/v1/acme/jobs/job-7");
  });
});

describe("Decide", () => {
  it("reads the questions", async () => {
    const fetchMock = mockFetch(rulesDecideViewFixture);
    const out = await api().getDecideView("acme", "p1", "main");
    expect(call(fetchMock).path).toBe("/api/v1/acme/p1/rules/main/decide");
    expect(out.decisions).toHaveLength(rulesDecideViewFixture.decisions.length);
  });

  it("reads the questions without their counts, and ends a read nobody waits for", async () => {
    const fetchMock = mockFetch(rulesDecideViewFixture);
    await api().getDecideView("acme", "p1", "main", { counts: false });
    expect(call(fetchMock)).toMatchObject({
      path: "/api/v1/acme/p1/rules/main/decide",
      query: { counts: "false" },
    });
    const { signal } = new AbortController();
    await api().getDecideView("acme", "p1", "main", { signal });
    const [url, init] = fetchMock.mock.calls[1] as [string, RequestInit];
    expect(new URL(url).search).toBe("");
    expect(init.signal).toBe(signal);
  });

  it("reads what keeping a typed form does", async () => {
    const answer = {
      consequence: "The other form becomes a finding in 3 blocks.",
      reported: { blocks: 3, places: [{ doc: "docs/a.md", block: "b1", words: "Sign In" }] },
    };
    const fetchMock = mockFetch(answer);
    const out = await api().getDecideConsequence("acme", "p1", { id: "s-1", form: "Sign-in" });
    expect(call(fetchMock)).toEqual({
      path: "/api/v1/acme/p1/rules/main/decide/consequence",
      query: {},
      method: "POST",
      body: { id: "s-1", form: "Sign-in" },
    });
    expect(out).toEqual(answer);
  });

  it("reads a place in its document, with its words in the body and not in the URL", async () => {
    const fetchMock = mockFetch({ schema: "kapi.passage/v1", units: [] });
    const request = {
      ref: { doc: "docs/a.md", block: "b1", words: "a secret launch" },
      marks: [],
    };
    await api().readPassage("acme", "proj 1", request, "release");
    expect(call(fetchMock)).toEqual({
      path: "/api/v1/acme/projects/proj%201/streams/release/passages/read",
      query: {},
      method: "POST",
      body: request,
    });
  });

  it("proposes a change set, with its words in the body and not in the URL", async () => {
    const answer = {
      proposals: [{ id: "sp-1", at: { doc: "docs/a.md", block: "b1" } }],
      refused: [],
    };
    const fetchMock = mockFetch(answer);
    const set = contentChangeSet([addNote("docs/a.md", "b1", "a secret launch")]);
    expect(await api().proposeChanges("acme", "proj 1", set, "release")).toEqual(answer);
    expect(call(fetchMock)).toEqual({
      path: "/api/v1/acme/projects/proj%201/streams/release/changes/propose",
      query: {},
      method: "POST",
      body: set,
    });
  });

  it("records an answer with the form a kept name writes", async () => {
    const fetchMock = mockFetch({ answer: "keep", kept: 1, dropped: 0, later: 0 });
    const out = await api().decideRule("acme", "p1", {
      id: "s-1",
      answer: "keep",
      form: "Sign-in",
    });
    expect(call(fetchMock)).toMatchObject({
      path: "/api/v1/acme/p1/rules/main/decide",
      method: "POST",
      body: { id: "s-1", answer: "keep", form: "Sign-in" },
    });
    expect(out.kept).toBe(1);
  });

  it("records the other forms of a rule's words that were left in", async () => {
    const guests = { word: "client", form: "clients", replacement: "guests" };
    const fetchMock = mockFetch({ consequence: "Two blocks." });
    await api().getDecideConsequence("acme", "p1", { id: "s-1", form: "", word_forms: [guests] });
    expect(call(fetchMock).body).toEqual({ id: "s-1", form: "", word_forms: [guests] });

    vi.unstubAllGlobals();
    const kept = mockFetch({ answer: "keep", kept: 1, dropped: 0, later: 0 });
    const answer = { word_forms: [guests], exact: true };
    await api().decideRule("acme", "p1", { id: "s-1", answer: "keep", ...answer });
    expect(call(kept).body).toEqual({ id: "s-1", answer: "keep", ...answer });
  });

  it("assigns a question, and assigns it to no one with null", async () => {
    const assigned = mockFetch({ id: "s-1", assignee: { kind: "person", name: "member-b" } });
    await api().assignSuggestion("acme", "p1", "s-1", "member-b");
    expect(call(assigned)).toMatchObject({
      path: "/api/v1/acme/p1/rules/main/assign",
      body: { id: "s-1", user_id: "member-b" },
    });

    vi.unstubAllGlobals();
    const cleared = mockFetch({ id: "s-1", assignee: null });
    await expect(api().assignSuggestion("acme", "p1", "s-1", null)).resolves.toEqual({
      id: "s-1",
      assignee: null,
    });
    expect(call(cleared).body).toEqual({ id: "s-1", user_id: null });
  });

  it("reads the rules in force", async () => {
    const fetchMock = mockFetch(keptRulesFixture);
    const out = await api().getKeptRules("acme", "p1");
    expect(call(fetchMock).path).toBe("/api/v1/acme/p1/rules/main/kept");
    expect(out).toEqual(keptRulesFixture);
  });

  it("reads the members who decide in the project", async () => {
    const members = [{ id: "u-ada", name: "Ada Lind", me: true }];
    const fetchMock = mockFetch(members);
    const out = await api().getRuleAssignees("acme", "p1", "main");
    expect(call(fetchMock).path).toBe("/api/v1/acme/p1/rules/main/assignees");
    expect(out).toEqual(members);
  });

  it("reports the server's refusal", async () => {
    mockFetch({ error: "no suggestion s-9 waits for a decision" }, 404);
    await expect(api().decideRule("acme", "p1", { id: "s-9", answer: "drop" })).rejects.toThrow(
      /no suggestion s-9/,
    );
  });
});
