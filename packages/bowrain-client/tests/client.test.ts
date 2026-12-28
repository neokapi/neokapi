import { afterEach, describe, expect, it, vi } from "vite-plus/test";

import type { ChangeResult } from "@neokapi/contract-types";
import type { Run } from "@neokapi/kapi-format";

import {
  ApiError,
  approveSet,
  createBowrainClient,
  feedQueryString,
  normalizeFeedEntry,
  diffRuns,
  placeholderForm,
  fixSet,
  isNetworkError,
  MODEL_READ_TIMEOUT_MS,
  NetworkError,
  READ_TIMEOUT_MS,
  readOutcome,
  refusalOf,
  RequestTimeoutError,
  sameContent,
  rejectSet,
  revisionsOf,
  withdrawSet,
  type DeckCard,
  type PendingReviewPage,
} from "../src/index.ts";

const ph: Run = { ph: { id: "1", type: "x-var", data: "{{name}}", equiv: "{{name}}" } };

const card: DeckCard = {
  key: "b1:nb",
  blockId: "b1",
  item: "i18n/en.json",
  locale: "nb",
  collectionId: "c1",
  source: [{ text: "Hello " }, ph],
  target: [{ text: "Hei " }, ph],
  targetRevision: "r:0123456789abcdef",
  sourceRevision: "r:aaaaaaaaaaaaaaaa",
  group: "fast",
  notes: [],
  findingsCount: 0,
  failingFindingsCount: 0,
  ownWork: false,
};

describe("change sets", () => {
  const copied: DeckCard = {
    ...card,
    copies: [
      {
        blockId: "b2",
        item: "web/en.json",
        collectionId: "c2",
        targetRevision: "r:2222222222222222",
        sourceRevision: "r:aaaaaaaaaaaaaaaa",
      },
    ],
  };

  it("decides each copy a card stands for in the same set", () => {
    const set = approveSet(copied);
    expect(set.ops.map((op) => ("at" in op ? op.at.block : ""))).toEqual(["b1", "b2"]);
    expect(set.ops[1]).toMatchObject({
      op: "decide",
      at: { doc: "web/en.json", block: "b2", edition: "nb" },
      if_match: "r:2222222222222222",
      outcome: "establish",
    });
    const fix = fixSet(copied, [{ text: "Hallo " }, ph], []);
    expect(fix.ops.map((op) => op.op)).toEqual(["set_content", "decide", "set_content", "decide"]);
    expect(rejectSet(copied, ["meaning"]).ops).toHaveLength(2);
  });

  it("withdraws each copy on the revision the decision left there", () => {
    const set = approveSet(copied);
    const result = {
      status: "applied",
      ops: [
        { i: 0, op: "decide", status: "applied", after: "r:a1" },
        { i: 1, op: "decide", status: "applied", after: "r:b2" },
      ],
    } as unknown as ChangeResult;
    expect(revisionsOf(set, result)).toEqual({ b1: "r:a1", b2: "r:b2" });
    const undo = withdrawSet(copied, "r:a1", { b2: "r:b2" });
    expect(undo.ops).toEqual([
      {
        op: "decide",
        at: { doc: "i18n/en.json", block: "b1", edition: "nb" },
        if_match: "r:a1",
        outcome: "withdraw",
      },
      {
        op: "decide",
        at: { doc: "web/en.json", block: "b2", edition: "nb" },
        if_match: "r:b2",
        outcome: "withdraw",
      },
    ]);
  });

  it("approves on the revision the card showed", () => {
    const set = approveSet(card);
    expect(set.ops).toEqual([
      {
        op: "decide",
        at: { doc: "i18n/en.json", block: "b1", edition: "nb" },
        if_match: "r:0123456789abcdef",
        basis: "r:aaaaaaaaaaaaaaaa",
        outcome: "establish",
      },
    ]);
    expect(set.require_basis).toBe(true);
  });

  it("corrects and approves in one set, codes without native data", () => {
    const set = fixSet(card, [{ text: "Hallo " }, ph], ["tone"]);
    expect(set.ops.map((o) => o.op)).toEqual(["set_content", "decide"]);
    const content = set.ops[0] as { runs: unknown[]; if_match: string };
    expect(content.if_match).toBe(card.targetRevision);
    expect(content.runs[1]).toEqual({ ph: { id: "1", type: "x-var", equiv: "{{name}}" } });
    expect((set.ops[1] as { reasons?: string[] }).reasons).toEqual(["tone"]);
  });

  it("reads a partial result as held for a second reviewer", () => {
    const result = {
      schema: "kapi.change-result/v1",
      status: "partial",
      record: "rec",
      docs: [],
      ops: [
        { i: 0, op: "set_content", status: "applied" },
        { i: 1, op: "decide", status: "refused", error: { code: "not_permitted", message: "sod" } },
      ],
    } as unknown as ChangeResult;
    expect(readOutcome(result).status).toBe("held");
  });

  it("reads an approval recorded as a self-review", () => {
    const result = {
      schema: "kapi.change-result/v1",
      status: "refused",
      record: null,
      docs: [],
      ops: [
        {
          i: 0,
          op: "decide",
          status: "refused",
          error: { code: "self_reviewed", message: "self" },
        },
        {
          i: 1,
          op: "decide",
          status: "refused",
          error: { code: "self_reviewed", message: "self" },
        },
      ],
    } as unknown as ChangeResult;
    expect(readOutcome(result).status).toBe("self_reviewed");
  });

  it("rejects with reasons and a note", () => {
    const set = rejectSet(card, ["meaning"], "Says the opposite");
    expect(set.note).toBe("Says the opposite");
    expect(set.ops[0]).toMatchObject({ outcome: "reject", reasons: ["meaning"] });
  });

  it("reads a stale refusal with the current edition", () => {
    const result = {
      schema: "kapi.change-result/v1",
      status: "refused",
      record: null,
      docs: [],
      ops: [
        {
          i: 0,
          op: "decide",
          status: "refused",
          error: { code: "stale", message: "moved" },
          current: { rev: "r:fedcba9876543210", text: "Hei der" },
        },
      ],
    } as unknown as ChangeResult;
    const outcome = readOutcome(result);
    expect(outcome.status).toBe("stale");
    if (outcome.status === "stale") expect(outcome.current?.rev).toBe("r:fedcba9876543210");
  });
});

describe("diffRuns", () => {
  it("marks changed words and keeps the placeholder", () => {
    const spans = diffRuns([{ text: "Hei " }, ph], [{ text: "Hallo " }, ph]);
    expect(spans.filter((s) => s.op !== "same").map((s) => s.op)).toEqual(["del", "add"]);
    expect(spans.at(-1)).toMatchObject({ op: "same", token: { kind: "code", id: "1" } });
  });

  it("reads neighbouring changed words as one change", () => {
    const said = (before: string, after: string) => {
      let line = "";
      let op = "same";
      for (const s of diffRuns([{ text: before }], [{ text: after }])) {
        if (s.op !== op) line += { same: "|", del: "-", add: "+" }[s.op];
        op = s.op;
        line += s.token.kind === "text" ? s.token.text : "";
      }
      return line;
    };
    expect(said("Leave on the first day of May", "Leave in the last week of May")).toBe(
      "Leave -on+in| the -first day+last week| of May",
    );
    expect(said("one two three", "one 2 3")).toBe("one -two three+2 3");
    expect(said("a b c", "a x c")).toBe("a -b+x| c");
    expect(said("a b", "a b c")).toBe("a b+ c");
    expect(said("a b c", "c")).toBe("-a b |c");
  });
});

describe("client", () => {
  it("falls back to the pending-review queue when the deck route is absent", async () => {
    const page: PendingReviewPage = {
      total: 1,
      limit: 200,
      offset: 0,
      entries: [
        {
          block_id: "b1",
          item_name: "i18n/en.json",
          locale: "nb",
          collection_id: "c1",
          block: {
            id: "b1",
            source: "Hello {{name}}",
            source_runs: [{ text: "Hello " }, ph],
            targets: { nb: { text: "Hei {{name}}", status: "translated" } },
            targets_runs: { nb: [{ text: "Hei " }, ph] },
            target_revisions: { nb: "r:0123456789abcdef" },
          },
        },
      ],
    };
    const calls: string[] = [];
    const client = createBowrainClient({
      baseUrl: "http://server/",
      getAccessToken: () => "t",
      fetch: (async (url: string) => {
        calls.push(url);
        if (url.includes("/review-deck/")) return new Response("{}", { status: 404 });
        return new Response(JSON.stringify(page), { status: 200 });
      }) as typeof fetch,
    });
    const deck = await client.deck({ workspace: "ws", project: "p" }, "nb");
    expect(deck.ordered).toBe(false);
    expect(deck.cards).toHaveLength(1);
    expect(deck.cards[0]).toMatchObject({ item: "i18n/en.json", group: "unsorted" });
    expect(calls[1]).toBe("http://server/api/v1/ws/p/pending-review/main?locales=nb&limit=200");
  });

  it("reads the server's deck page and its fix candidates", async () => {
    const deckBody = {
      locale: "nb",
      cards: [
        {
          block_id: "b1",
          item_name: "web/i18n/en.json",
          place: { title: "Rota", cell: "B4" },
          collection_id: "c1",
          locale: "nb",
          source_runs: [{ text: "Save " }, ph],
          target_runs: [{ text: "Lagre " }, ph],
          source_revision: "r:0a1b2c3d4e5f6a7b",
          target_revision: "r:74dbfac2ed1c9d6e",
          notes: [{ kind: "term", text: "a note" }],
          own_work: true,
          group: "fast",
          reason: "no findings, pre-review score 92",
        },
      ],
      counts: { fast: 1, closer: 0, desk: 0, total: 1 },
      next_cursor: "abc",
    };
    const fixesBody = {
      candidates: [
        { kind: "term", label: "Use x", runs: [{ text: "Lagre x" }], edit_text: "Lagre x" },
      ],
      dropped: [{ kind: "memory", why: "drops a placeholder" }],
      notes: ["no AI provider is configured"],
    };
    const urls: string[] = [];
    const client = createBowrainClient({
      baseUrl: "http://server",
      getAccessToken: () => "t",
      fetch: (async (url: string) => {
        urls.push(url);
        return new Response(JSON.stringify(url.includes("fix-candidates") ? fixesBody : deckBody), {
          status: 200,
        });
      }) as typeof fetch,
    });
    const deck = await client.deck({ workspace: "ws", project: "p" }, "nb", {
      limit: 50,
      cursor: "x",
    });
    expect(urls[0]).toBe("http://server/api/v1/ws/p/review-deck/main?locale=nb&limit=50&cursor=x");
    expect(deck).toMatchObject({ ordered: true, nextCursor: "abc", total: 1 });
    expect(deck.cards[0]).toMatchObject({
      key: "b1:nb",
      place: { title: "Rota", cell: "B4" },
      sourceRevision: "r:0a1b2c3d4e5f6a7b",
      targetRevision: "r:74dbfac2ed1c9d6e",
      ownWork: true,
      group: "fast",
    });
    const fixes = await client.fixCandidates({ workspace: "ws", project: "p" }, deck.cards[0], {
      reason: "wrong_term",
    });
    expect(urls[1]).toBe(
      "http://server/api/v1/ws/p/blocks/main/b1/fix-candidates?locale=nb&reason=wrong_term",
    );
    expect(fixes?.candidates.map((c) => c.kind)).toEqual(["term"]);
    expect(fixes?.dropped).toHaveLength(1);
  });

  it("asks for co-authored translations and maps who wrote a card", async () => {
    const urls: string[] = [];
    const client = createBowrainClient({
      baseUrl: "http://server",
      getAccessToken: () => "t",
      fetch: (async (url: string) => {
        urls.push(url);
        const card = {
          block_id: "b1",
          item_name: "app.json",
          locale: "nb",
          target_revision: "r:1",
          written_by: "Ada",
          co_authored: true,
          co_author: "Claude",
          mine: true,
        };
        return new Response(JSON.stringify({ locale: "nb", cards: [card] }), { status: 200 });
      }) as typeof fetch,
    });
    const deck = await client.deck({ workspace: "ws", project: "p" }, "nb", { coauthored: "mine" });
    expect(urls[0]).toBe("http://server/api/v1/ws/p/review-deck/main?locale=nb&coauthored=mine");
    expect(deck.cards[0]).toMatchObject({
      writtenBy: "Ada",
      coAuthored: true,
      coAuthor: "Claude",
      mine: true,
    });
  });

  it("narrows the deck to a collection and lists a language's collections", async () => {
    const collections = {
      locale: "nb",
      stream: "main",
      all: {
        collection_id: "",
        name: "",
        waiting: 3,
        fast: 2,
        closer: 1,
        desk: 0,
        unclassified: 0,
        translations: 5,
        decided: 2,
      },
      collections: [
        {
          collection_id: "c1",
          name: "web",
          waiting: 3,
          fast: 2,
          closer: 1,
          desk: 0,
          unclassified: 0,
          translations: 5,
          decided: 2,
        },
      ],
    };
    const urls: string[] = [];
    const client = createBowrainClient({
      baseUrl: "http://server",
      getAccessToken: () => "t",
      fetch: (async (url: string) => {
        urls.push(url);
        if (url.includes("/collections"))
          return new Response(JSON.stringify(collections), { status: 200 });
        return new Response(
          JSON.stringify({
            locale: "nb",
            cards: [],
            counts: { fast: 0, closer: 0, desk: 0, total: 0 },
          }),
          {
            status: 200,
          },
        );
      }) as typeof fetch,
    });
    const scope = { workspace: "ws", project: "p" };
    expect(await client.deckCollections(scope, "nb")).toEqual(collections);
    await client.deck(scope, "nb", { limit: 50, collection: "c1" });
    await client.deck(scope, "nb", { collection: "" });
    // A first page's cursor, read back from JSON.
    const [cursor] = JSON.parse(JSON.stringify([undefined])) as [undefined];
    await client.deck(scope, "nb", { cursor });
    expect(urls).toEqual([
      "http://server/api/v1/ws/p/review-deck/main/collections?locale=nb",
      "http://server/api/v1/ws/p/review-deck/main?locale=nb&limit=50&collection=c1",
      "http://server/api/v1/ws/p/review-deck/main?locale=nb&collection=",
      "http://server/api/v1/ws/p/review-deck/main?locale=nb",
    ]);
  });

  it("answers null for a language's collections from a server without the route", async () => {
    const client = createBowrainClient({
      baseUrl: "http://server",
      getAccessToken: () => "t",
      fetch: (async () => new Response("{}", { status: 404 })) as typeof fetch,
    });
    expect(await client.deckCollections({ workspace: "ws", project: "p" }, "nb")).toBeNull();
  });

  it("refreshes once on a 401", async () => {
    let token = "old";
    const client = createBowrainClient({
      baseUrl: "http://server",
      getAccessToken: () => token,
      onUnauthorized: async () => (token = "new"),
      fetch: (async (_url: string, init: RequestInit) => {
        const auth = (init.headers as Record<string, string>).Authorization;
        if (auth === "Bearer old") return new Response("{}", { status: 401 });
        return new Response(JSON.stringify([{ id: "w", name: "W", slug: "w" }]), { status: 200 });
      }) as typeof fetch,
    });
    expect(await client.workspaces()).toHaveLength(1);
  });

  it("signs out with the app's redirect and returns the provider's sign-out URL", async () => {
    const sent: { url: string; body?: string }[] = [];
    const client = createBowrainClient({
      baseUrl: "http://server",
      getAccessToken: () => "t",
      fetch: (async (url: string, init: RequestInit) => {
        sent.push({ url, body: init.body as string | undefined });
        return new Response(
          JSON.stringify({ status: "logged out", end_session_url: "http://idp/logout?x=1" }),
          { status: 200 },
        );
      }) as typeof fetch,
    });
    const res = await client.logout({ postLogoutRedirectUri: "bowrain://auth/signed-out" });
    expect(res.endSessionUrl).toBe("http://idp/logout?x=1");
    expect(sent[0].url).toBe("http://server/api/v1/auth/logout");
    expect(JSON.parse(sent[0].body ?? "")).toEqual({
      post_logout_redirect_uri: "bowrain://auth/signed-out",
    });
  });

  it("signs out without a body, and with no URL when the server refuses", async () => {
    const bodies: unknown[] = [];
    const client = createBowrainClient({
      baseUrl: "http://server",
      getAccessToken: () => "t",
      fetch: (async (_url: string, init: RequestInit) => {
        bodies.push(init.body);
        return new Response(JSON.stringify({ error: "bad" }), { status: 400 });
      }) as typeof fetch,
    });
    expect(await client.logout()).toEqual({});
    expect(bodies).toEqual([undefined]);
  });

  it("reads a feed page with its filters", async () => {
    const urls: string[] = [];
    const client = createBowrainClient({
      baseUrl: "http://server",
      getAccessToken: () => "t",
      fetch: (async (url: string) => {
        urls.push(url);
        return new Response(
          JSON.stringify({
            entries: [
              {
                id: "a1",
                kind: "push",
                at: "2026-11-14T09:10:00.000001Z",
                actor: { id: "u1", kind: "person", name: "Ada" },
                counts: { files: 3, blocks: 40 },
                link: { screen: "stream", stream: "main" },
              },
            ],
            next_cursor: "",
          }),
          { status: 200 },
        );
      }) as typeof fetch,
    });
    const page = await client.feed("ws", "p", {
      kinds: ["push", "context_change"],
      coordinates: { product: "kapi", channel: "web" },
      actorKind: "agent",
      limit: 20,
    });
    expect(urls[0]).toBe(
      "http://server/api/v1/ws/p/feed?kind=push%2Ccontext_change&coordinate=product%3Akapi&coordinate=channel%3Aweb&actor_kind=agent&limit=20&known=convergence_activity",
    );
    expect(page.entries[0].counts).toEqual({ files: 3, blocks: 40 });
    expect(page.next_cursor).toBeUndefined();
  });
  it("closes a feed period with until beside since", () => {
    expect(feedQueryString({ since: "2026-12-01T00:00:00Z", until: "2026-12-02T00:00:00Z" })).toBe(
      "?since=2026-12-01T00%3A00%3A00Z&until=2026-12-02T00%3A00%3A00Z&known=convergence_activity",
    );
  });
  it("filters stream activity under the kind every server knows", () => {
    expect(feedQueryString({ kinds: ["convergence_activity", "push"] })).toBe(
      "?kind=convergence_run%2Cpush&known=convergence_activity",
    );
  });
  it("reads a convergence_run entry from an older server as stream activity", () => {
    const e = {
      id: "e1",
      kind: "convergence_run",
      at: "2026-12-15T00:00:00Z",
      actor: { id: "x", kind: "tool" as const },
      counts: {},
      link: { screen: "run" as const },
    };
    expect(normalizeFeedEntry(e).kind).toBe("convergence_activity");
    expect(normalizeFeedEntry({ ...e, kind: "push" }).kind).toBe("push");
  });
  it("reads the review inbox, and null from a server without it", async () => {
    const language = {
      workspace: "ws",
      workspace_name: "WS",
      project: "p",
      project_name: "Site",
      stream: "main",
      locale: "nb",
      waiting: 12,
      fast: 8,
      closer: 2,
      desk: 1,
      unclassified: 1,
    };
    const urls: string[] = [];
    const answering = (status: number) =>
      createBowrainClient({
        baseUrl: "http://server",
        getAccessToken: () => "t",
        fetch: (async (url: string) => {
          urls.push(url);
          return new Response(JSON.stringify(status === 200 ? { languages: [language] } : {}), {
            status,
          });
        }) as typeof fetch,
      });
    expect(await answering(200).reviewInbox()).toEqual([language]);
    expect(urls[0]).toBe("http://server/api/v1/auth/me/review");
    expect(await answering(404).reviewInbox()).toBeNull();
    await expect(answering(500).reviewInbox()).rejects.toThrow();
  });

  it("reads the context waiting in the inbox, and an older server's answer as none", async () => {
    const entry = {
      workspace: "ws",
      workspace_name: "WS",
      project: "p",
      project_name: "Site",
      waiting: 3,
      by_kind: { term_rule: 2, note: 1 },
    };
    const answering = (body: object) =>
      createBowrainClient({
        baseUrl: "http://server",
        getAccessToken: () => "t",
        fetch: (async () => new Response(JSON.stringify(body), { status: 200 })) as typeof fetch,
      });
    expect(await answering({ context: [entry], languages: [] }).reviewHome()).toEqual({
      context: [entry],
      languages: [],
      sources: [],
      projects: [],
      readOnly: [],
    });
    expect(await answering({ languages: [] }).reviewHome()).toEqual({
      context: [],
      languages: [],
      sources: [],
      projects: [],
      readOnly: [],
    });
    const closed = {
      workspace: "ws",
      workspace_name: "WS",
      reason: "trial_ended",
      message: "The trial of this workspace has ended.",
    };
    expect((await answering({ read_only: [closed] }).reviewHome())?.readOnly).toEqual([closed]);
  });

  it("reads the source approvals waiting in the inbox, and an older server's answer as none", async () => {
    const source = {
      workspace: "ws",
      workspace_name: "WS",
      project: "p",
      project_name: "Site",
      stream: "main",
      locale: "en",
      proposals: 2,
    };
    const answering = (body: object) =>
      createBowrainClient({
        baseUrl: "http://server",
        getAccessToken: () => "t",
        fetch: (async () => new Response(JSON.stringify(body), { status: 200 })) as typeof fetch,
      });
    expect((await answering({ languages: [], sources: [source] }).reviewHome())?.sources).toEqual([
      source,
    ]);
    expect((await answering({ languages: [], sources: null }).reviewHome())?.sources).toEqual([]);
  });

  it("pages the context deck and sends a decision", async () => {
    const calls: { url: string; init?: RequestInit }[] = [];
    const client = createBowrainClient({
      baseUrl: "http://server",
      getAccessToken: () => "t",
      fetch: (async (url: string, init?: RequestInit) => {
        calls.push({ url, init });
        const body = url.endsWith("/decide")
          ? { outcome: "attested" }
          : {
              mode: "pending",
              bound: true,
              counts: { total: 0, by_kind: {}, agent: 0, person: 0 },
              cards: [],
              next_cursor: "",
            };
        return new Response(JSON.stringify(body), { status: 200 });
      }) as typeof fetch,
    });
    const deck = await client.contextDeck("ws", "p", { limit: 20, cursor: "40" });
    expect(calls[0]?.url).toBe(
      "http://server/api/v1/ws/p/context/deck?mode=pending&limit=20&cursor=40",
    );
    expect(deck.next_cursor).toBeUndefined();
    const result = await client.decideContext("ws", "p", {
      item: { kind: "op", id: "0abc" },
      revision: "0abc",
      action: "keep",
    });
    expect(result.outcome).toBe("attested");
    expect(calls[1]?.url).toBe("http://server/api/v1/ws/p/context/deck/decide");
    expect(calls[1]?.init?.method).toBe("POST");
  });

  it("drops a voice rule and takes that back", async () => {
    const calls: { url: string; init?: RequestInit }[] = [];
    const client = createBowrainClient({
      baseUrl: "http://server",
      getAccessToken: () => "t",
      fetch: (async (url: string, init?: RequestInit) => {
        calls.push({ url, init });
        const body = url.endsWith("/decide")
          ? { outcome: "dropped", undo: "op-1" }
          : { outcome: "restored" };
        return new Response(JSON.stringify(body), { status: 200 });
      }) as typeof fetch,
    });
    const item = { kind: "voice_rule", id: "v1", profile: "house" } as const;
    const dropped = await client.decideContext("ws", "p", {
      item,
      revision: "r1",
      action: "reject",
      note: "In use on purpose.",
    });
    expect(dropped).toEqual({ outcome: "dropped", undo: "op-1" });
    expect(await client.undoContext("ws", "p", { item, undo: "op-1" })).toEqual({
      outcome: "restored",
    });
    expect(calls[1]?.url).toBe("http://server/api/v1/ws/p/context/deck/undo");
    expect(calls[1]?.init?.method).toBe("POST");
    expect(JSON.parse(String(calls[1]?.init?.body))).toEqual({ item, undo: "op-1" });
  });

  it("asks the server for co-authored cards, on the deck and in a session", async () => {
    const calls: string[] = [];
    const client = createBowrainClient({
      baseUrl: "http://server",
      getAccessToken: () => "t",
      fetch: (async (input: RequestInfo | URL) => {
        const url = String(input);
        calls.push(url);
        const body = url.includes("/sessions")
          ? { session: { id: "s1" }, bound: true, cards: [] }
          : { mode: "pending", bound: true, counts: { total: 0, by_kind: {} }, cards: [] };
        return new Response(JSON.stringify(body), { status: 200 });
      }) as typeof fetch,
    });
    const deck = await client.contextDeck("ws", "p", { coauthored: "mine" });
    expect(calls[0]).toBe("http://server/api/v1/ws/p/context/deck?mode=pending&coauthored=mine");
    expect(deck.counts.mine).toBe(0);
    await client.startContextSession("ws", "p", { coauthored: "agent" });
    expect(calls[1]).toBe("http://server/api/v1/ws/p/context/sessions?coauthored=agent");
    await client.startContextSession("ws", "p");
    expect(calls[2]).toBe("http://server/api/v1/ws/p/context/sessions");
  });

  it("maps a candidate term's reach and fills what an older server leaves out", async () => {
    const card = (extra: object) => ({
      item: { kind: "concept", id: "c1" },
      kind: "concept",
      revision: "u1",
      where: { level: "project", coordinates: { product: "bowrain" } },
      author: { kind: "tool", name: "context-scan", agent_authored: true },
      own_work: false,
      actions: ["keep", "reject", "later"],
      ...extra,
    });
    const client = createBowrainClient({
      baseUrl: "http://server",
      getAccessToken: () => "t",
      fetch: (async () =>
        new Response(
          JSON.stringify({
            mode: "pending",
            bound: true,
            counts: { total: 3, by_kind: { concept: 3 }, agent: 3, person: 0 },
            cards: [
              card({
                proposed: true,
                reach: { blocks: 6, collections: [{ name: "bowrain-app", blocks: 6 }] },
              }),
              card({ proposed: true, reach: { blocks: 0 } }),
              card({}),
            ],
          }),
          { status: 200 },
        )) as typeof fetch,
    });
    const deck = await client.contextDeck("ws", "p");
    expect(deck.counts.proposed).toBe(0);
    expect(deck.cards[0]?.proposed).toBe(true);
    expect(deck.cards[0]?.reach).toEqual({
      blocks: 6,
      collections: [{ name: "bowrain-app", blocks: 6 }],
    });
    expect(deck.cards[0]?.where.coordinates).toEqual({ product: "bowrain" });
    expect(deck.cards[1]?.reach).toEqual({ blocks: 0, collections: [] });
    expect(deck.cards[2]?.proposed).toBe(false);
    expect(deck.cards[2]?.reach).toBeUndefined();
  });

  it("asks for proposed target terms and sends a reviewer's wording with a keep", async () => {
    const calls: { url: string; init?: RequestInit }[] = [];
    const client = createBowrainClient({
      baseUrl: "http://server",
      getAccessToken: () => "t",
      fetch: (async (url: string, init?: RequestInit) => {
        calls.push({ url, init });
        const body = url.endsWith("/term-proposals")
          ? { waiting: 3, job_id: "j1", status: "queued" }
          : { outcome: "kept" };
        return new Response(JSON.stringify(body), { status: url.endsWith("/decide") ? 200 : 202 });
      }) as typeof fetch,
    });
    expect(await client.proposeTermTranslations("ws", "p")).toEqual({
      waiting: 3,
      job_id: "j1",
      status: "queued",
    });
    expect(calls[0]?.url).toBe("http://server/api/v1/ws/p/context/term-proposals");
    expect(calls[0]?.init?.method).toBe("POST");
    await client.decideContext("ws", "p", {
      item: { kind: "term_proposal", id: "c1/nb" },
      revision: "p1",
      action: "keep",
      text: "arbeidsområde",
    });
    expect(JSON.parse(String(calls[1]?.init?.body))).toMatchObject({ text: "arbeidsområde" });
  });

  it("starts a context session, fills what the server leaves out, and ends it", async () => {
    const calls: { url: string; init?: RequestInit }[] = [];
    const client = createBowrainClient({
      baseUrl: "http://server",
      getAccessToken: () => "t",
      fetch: (async (url: string, init?: RequestInit) => {
        calls.push({ url, init });
        const body = url.endsWith("/end")
          ? {
              session: { id: "s1", started_at: "t0", expires_at: "t1", ended_at: "t2" },
              summary: { decided: 3, kept: 2, changed: 0, rejected: 1, blocks: 65, waiting: 4 },
            }
          : {
              session: { id: "s1", started_at: "t0", expires_at: "t1" },
              bound: true,
              cards: [
                {
                  item: { kind: "concept", id: "c1" },
                  kind: "concept",
                  revision: "u1",
                  where: { level: "project" },
                  author: { kind: "tool", agent_authored: true },
                  own_work: false,
                  actions: ["keep", "reject", "later"],
                  proposed: true,
                  reach: { blocks: 40 },
                  channels: ["cli"],
                },
              ],
              since: { at: "t-1", added_total: 1, added: [], grew_total: 0, decided_by_others: 2 },
            };
        return new Response(JSON.stringify(body), { status: 200 });
      }) as typeof fetch,
    });
    const session = await client.startContextSession("ws", "p");
    expect(calls[0]?.url).toBe("http://server/api/v1/ws/p/context/sessions");
    expect(calls[0]?.init?.method).toBe("POST");
    expect(session.cards[0]?.channels).toEqual(["cli"]);
    expect(session.cards[0]?.proposals).toEqual([]);
    expect(session.cards[0]?.reach).toEqual({ blocks: 40, collections: [] });
    expect(session.since?.grew).toEqual([]);
    expect(session.since?.decided_by_others).toBe(2);
    expect(session.waiting).toBe(0);
    expect(session.held_by_others).toBe(0);

    const end = await client.endContextSession("ws", "p", "s1");
    expect(calls[1]?.url).toBe("http://server/api/v1/ws/p/context/sessions/s1/end");
    expect(calls[1]?.init?.method).toBe("POST");
    expect(end.summary).toMatchObject({ kept: 2, rejected: 1, blocks: 65 });
  });
});

describe("deckPages", () => {
  it("reads the deck by page, and null from a server without the route", async () => {
    const calls: string[] = [];
    let present = true;
    const client = createBowrainClient({
      baseUrl: "http://server/",
      getAccessToken: () => "t",
      fetch: (async (url: string) => {
        calls.push(url);
        if (!present) return new Response("{}", { status: 404 });
        return new Response(
          JSON.stringify({
            locale: "nb",
            pages: [
              {
                kind: "component",
                title: "OfflineLaunch",
                item_name: "app.kbf.json",
                collection_id: "c1",
                component: "OfflineLaunch",
                waiting: 3,
                first_block_id: "b1",
              },
              {
                kind: "document",
                title: "guide.md",
                item_name: "docs/guide.md",
                waiting: 2,
                first_block_id: "b9",
              },
            ],
            waiting: 5,
            more: false,
          }),
          { status: 200 },
        );
      }) as typeof fetch,
    });
    const scope = { workspace: "ws", project: "p" };
    const got = await client.deckPages(scope, "nb", { collection: "c1" });
    expect(calls[0]).toBe(
      "http://server/api/v1/ws/p/review-deck/main/pages?locale=nb&collection=c1",
    );
    expect(got?.waiting).toBe(5);
    expect(got?.pages[0]).toEqual({
      kind: "component",
      title: "OfflineLaunch",
      item: "app.kbf.json",
      collectionId: "c1",
      component: "OfflineLaunch",
      waiting: 3,
      findings: 0,
      firstBlockId: "b1",
    });
    expect(got?.pages[1]).toMatchObject({
      kind: "document",
      collectionId: "",
      component: undefined,
    });
    present = false;
    expect(await client.deckPages(scope, "nb")).toBeNull();
  });
});

describe("updateMe", () => {
  it("patches the signed-in person's name", async () => {
    const calls: { url: string; init?: RequestInit }[] = [];
    const client = createBowrainClient({
      baseUrl: "http://server",
      getAccessToken: () => "t",
      fetch: (async (url: string, init?: RequestInit) => {
        calls.push({ url, init });
        return new Response(
          JSON.stringify({ id: "u1", email: "a@b.c", name: "Ada", shown_name: "Ada" }),
          {
            status: 200,
          },
        );
      }) as typeof fetch,
    });
    expect((await client.updateMe({ name: "Ada" })).shown_name).toBe("Ada");
    expect(calls[0].url).toBe("http://server/api/v1/auth/me");
    expect(calls[0].init?.method).toBe("PATCH");
    expect(JSON.parse(calls[0].init?.body as string)).toEqual({ name: "Ada" });
  });
});

describe("contextRuleExamples", () => {
  it("asks for a voice rule's examples by profile and id", async () => {
    const calls: string[] = [];
    const client = createBowrainClient({
      baseUrl: "http://server",
      getAccessToken: () => "t",
      fetch: (async (url: string) => {
        calls.push(url);
        return new Response(JSON.stringify({ examples: null, scanned: 12, complete: true }), {
          status: 200,
        });
      }) as typeof fetch,
    });
    const out = await client.contextRuleExamples("ws", "p", { profile: "docs", id: "ab12" });
    expect(calls[0]).toBe("http://server/api/v1/ws/p/context/deck/examples?profile=docs&id=ab12");
    expect(out).toEqual({ examples: [], scanned: 12, complete: true });
  });
});

describe("contextUses", () => {
  it("sends the words in the body and reads an answer without places", async () => {
    const calls: { url: string; init?: RequestInit }[] = [];
    const client = createBowrainClient({
      baseUrl: "http://server",
      getAccessToken: () => "t",
      fetch: (async (url: string, init?: RequestInit) => {
        calls.push({ url, init });
        return new Response(JSON.stringify({ blocks: 0, complete: true }), { status: 200 });
      }) as typeof fetch,
    });
    const out = await client.contextUses("ws", "p", ["sign in", "signs in"]);
    expect(calls[0].url).toBe("http://server/api/v1/ws/p/context/uses");
    expect(calls[0].init?.method).toBe("POST");
    expect(JSON.parse(calls[0].init?.body as string)).toEqual({ forms: ["sign in", "signs in"] });
    expect(out).toEqual({ blocks: 0, places: [], complete: true });
  });
});

describe("ruleConsequence", () => {
  it("asks what keeping a suggestion does, with its id in the body", async () => {
    const calls: { url: string; init?: RequestInit }[] = [];
    const answer = {
      consequence: "One block.",
      also: { forms: [{ word: "client", form: "clients" }], consequence: "Two blocks." },
    };
    const client = createBowrainClient({
      baseUrl: "http://server",
      getAccessToken: () => "t",
      fetch: (async (url: string, init?: RequestInit) => {
        calls.push({ url, init });
        return new Response(JSON.stringify(answer), { status: 200 });
      }) as typeof fetch,
    });
    expect(await client.ruleConsequence("ws", "p", "op-1")).toEqual(answer);
    expect(calls[0].url).toBe("http://server/api/v1/ws/p/rules/main/decide/consequence");
    expect(calls[0].init?.method).toBe("POST");
    expect(JSON.parse(calls[0].init?.body as string)).toEqual({ id: "op-1" });
  });
});

describe("feedDecisions", () => {
  it("reads a review entry's decisions as deck cards", async () => {
    const calls: string[] = [];
    const client = createBowrainClient({
      baseUrl: "http://server",
      getAccessToken: () => "t",
      fetch: (async (url: string) => {
        calls.push(url);
        return new Response(
          JSON.stringify({
            locale: "nb",
            bulk_approved: 0,
            decisions: [
              {
                card: {
                  block_id: "b1",
                  item_name: "i18n/en.json",
                  key: "greeting",
                  collection_id: "",
                  locale: "nb",
                  source_runs: [{ text: "Hello" }],
                  target_runs: [{ text: "Hei" }],
                  source_revision: "r:s",
                  target_revision: "r:t",
                  notes: [],
                  findings_count: 0,
                  failing_findings_count: 0,
                  own_work: false,
                  group: "fast",
                  reason: "",
                },
                decision: "approved",
                at: "2026-11-17T10:00:00Z",
                current: true,
                can_undo: true,
              },
            ],
          }),
          { status: 200 },
        );
      }) as typeof fetch,
    });
    const out = await client.feedDecisions("ws", "p", "rvw_1");
    expect(calls[0]).toBe("http://server/api/v1/ws/p/feed/rvw_1/decisions");
    expect(out.decisions[0]).toMatchObject({
      decision: "approved",
      canUndo: true,
      card: { blockId: "b1", targetRevision: "r:t", target: [{ text: "Hei" }] },
    });
  });
});

describe("a request that gets no answer", () => {
  it("is a network error whatever class the fetch rejects with", async () => {
    // Expo's fetch rejects a lost connection with a plain Error.
    const client = createBowrainClient({
      baseUrl: "http://server",
      getAccessToken: () => "t",
      fetch: (async () => {
        throw new Error("fetch failed: The network connection was lost.");
      }) as typeof fetch,
    });
    const err = await client
      .applyChanges({ workspace: "acme", project: "p1" }, approveSet(card))
      .catch((e: unknown) => e);
    expect(err).toBeInstanceOf(NetworkError);
    expect(isNetworkError(err)).toBe(true);
    expect((err as Error).message).toContain("network connection was lost");
  });

  it("is a network error for a token refresh too", async () => {
    const client = createBowrainClient({
      baseUrl: "http://server",
      getAccessToken: () => "t",
      fetch: (async () => {
        throw new Error("fetch failed: The Internet connection appears to be offline.");
      }) as typeof fetch,
    });
    const err = await client.refresh("r").catch((e: unknown) => e);
    expect(isNetworkError(err)).toBe(true);
  });

  // An answer whose connection drops while its body arrives: the status came,
  // the body did not.
  const cutMidBody = (async () =>
    new Response(
      new ReadableStream({
        start(c) {
          c.enqueue(new TextEncoder().encode('{"schema":"kapi.change-result/v1","sta'));
          c.error(new Error("terminated: other side closed"));
        },
      }),
      { status: 200, headers: { "Content-Type": "application/json" } },
    )) as typeof fetch;

  it("is a network error when the connection drops while a write's answer arrives", async () => {
    const client = createBowrainClient({
      baseUrl: "http://server",
      getAccessToken: () => "t",
      fetch: cutMidBody,
    });
    const err = await client
      .applyChanges({ workspace: "acme", project: "p1" }, approveSet(card))
      .catch((e: unknown) => e);
    expect(err).toBeInstanceOf(NetworkError);
    expect((err as Error).message).toContain("other side closed");
  });

  it("is a network error when the connection drops while a read's or a token's answer arrives", async () => {
    const client = createBowrainClient({
      baseUrl: "http://server",
      getAccessToken: () => "t",
      fetch: cutMidBody,
    });
    expect(await client.workspaces().catch((e: unknown) => e)).toBeInstanceOf(NetworkError);
    expect(await client.refresh("r").catch((e: unknown) => e)).toBeInstanceOf(NetworkError);
  });
});

describe("the same content", () => {
  const code = (id: string, type = "x-var"): Run =>
    ({ ph: { id, type, data: "{{n}}", equiv: "{{n}}" } }) as Run;
  const open = (id: string, type: string): Run => ({ pcOpen: { id, type, data: "<b>" } }) as Run;
  const close = (id: string): Run => ({ pcClose: { id, type: "fmt", data: "</b>" } }) as Run;
  const plural = (one: string): Run =>
    ({
      plural: { pivot: "n", forms: { one: [{ text: one }], other: [{ text: "files" }] } },
    }) as Run;

  it("is equal run for run", () => {
    expect(sameContent([{ text: "Hei " }, code("1")], [{ text: "Hei " }, code("1")])).toBe(true);
    expect(sameContent([plural("file")], [plural("file")])).toBe(true);
  });

  it("is not the same words with a placeholder that differs", () => {
    expect(sameContent([{ text: "Hei " }, code("1")], [{ text: "Hei " }, code("2")])).toBe(false);
    expect(
      sameContent([{ text: "Hei " }, code("1")], [{ text: "Hei " }, code("1", "x-date")]),
    ).toBe(false);
    expect(sameContent([{ text: "Hei " }, code("1")], [{ text: "Hei " }])).toBe(false);
  });

  it("is not the same words with a paired code that differs", () => {
    const a = [open("1", "fmt"), { text: "Lagre" }, close("1")];
    const b = [open("1", "link"), { text: "Lagre" }, close("1")];
    expect(sameContent(a, b)).toBe(false);
    expect(sameContent(a, [{ text: "Lagre" }])).toBe(false);
  });

  it("is not a plural whose forms differ", () => {
    expect(sameContent([plural("file")], [plural("fil")])).toBe(false);
  });

  it("writes inline codes as a read shows them", () => {
    expect(placeholderForm([{ text: "a" }, ph, { text: "b" }])).toBe('a<x id="1/"/>b');
  });
});

describe("read bounds", () => {
  type Seen = { url: string; signal?: AbortSignal | null };

  /** A fetch that never answers until its signal aborts. */
  function hanging(seen: Seen[]) {
    return ((url: string, init?: RequestInit) => {
      seen.push({ url, signal: init?.signal });
      return new Promise<Response>((_resolve, reject) => {
        init?.signal?.addEventListener("abort", () =>
          reject(new DOMException("aborted", "AbortError")),
        );
      });
    }) as typeof fetch;
  }

  it("ends a read that has no answer within its bound, as a timeout and not a network error", async () => {
    const client = createBowrainClient({
      baseUrl: "http://server",
      getAccessToken: () => "t",
      fetch: hanging([]),
      readTimeoutMs: 20,
    });
    const err = await client.reviewHome().catch((e: unknown) => e);
    expect(err).toBeInstanceOf(RequestTimeoutError);
    expect(isNetworkError(err)).toBe(false);
    expect((err as RequestTimeoutError).timeoutMs).toBe(20);
  });

  it("lets a slow answer arrive within the bound", async () => {
    const client = createBowrainClient({
      baseUrl: "http://server",
      getAccessToken: () => "t",
      fetch: (async () => {
        await new Promise((r) => setTimeout(r, 30));
        return new Response(JSON.stringify([]), { status: 200 });
      }) as typeof fetch,
      readTimeoutMs: 200,
    });
    await expect(client.workspaces()).resolves.toEqual([]);
  });

  it("ends a read whose body stalls halfway", async () => {
    const client = createBowrainClient({
      baseUrl: "http://server",
      getAccessToken: () => "t",
      fetch: (async (_url: string, init?: RequestInit) => {
        const body = new ReadableStream<Uint8Array>({
          start(controller) {
            controller.enqueue(new TextEncoder().encode("[1,"));
            init?.signal?.addEventListener("abort", () =>
              controller.error(new DOMException("aborted", "AbortError")),
            );
          },
        });
        return new Response(body, { status: 200 });
      }) as typeof fetch,
      readTimeoutMs: 30,
    });
    const err = await client.workspaces().catch((e: unknown) => e);
    expect(err).toBeInstanceOf(RequestTimeoutError);
  });

  it("cancels a read when the caller's signal aborts, without calling it a timeout", async () => {
    const seen: Seen[] = [];
    const client = createBowrainClient({
      baseUrl: "http://server",
      getAccessToken: () => "t",
      fetch: hanging(seen),
      readTimeoutMs: 5_000,
    });
    const abort = new AbortController();
    const pending = client
      .with({ signal: abort.signal })
      .workspaces()
      .catch((e: unknown) => e);
    await new Promise((r) => setTimeout(r, 5));
    abort.abort();
    const err = await pending;
    expect(err).not.toBeInstanceOf(RequestTimeoutError);
    expect(err).not.toBeInstanceOf(NetworkError);
    expect(seen[0].signal?.aborted).toBe(true);
  });

  it("sends a write without a bound", async () => {
    const seen: Seen[] = [];
    const client = createBowrainClient({
      baseUrl: "http://server",
      getAccessToken: () => "t",
      readTimeoutMs: 1,
      fetch: (async (url: string, init?: RequestInit) => {
        seen.push({ url, signal: init?.signal });
        await new Promise((r) => setTimeout(r, 20));
        return new Response("{}", { status: 200 });
      }) as typeof fetch,
    });
    const err = await client
      .applyChanges({ workspace: "acme", project: "p1" }, approveSet(card))
      .catch((e: unknown) => e);
    expect(err).not.toBeInstanceOf(RequestTimeoutError);
    expect(seen).toHaveLength(1);
  });
});

describe("a read that waits for a model", () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  const scope = { workspace: "ws", project: "p" };
  const fixCard = { blockId: "b1", locale: "nb" };

  /** A fetch that answers `body` after `ms`, or ends when its signal aborts. */
  function answersAfter(ms: number, seen: string[]) {
    return ((url: string, init?: RequestInit) => {
      seen.push(url);
      return new Promise<Response>((resolve, reject) => {
        const timer = setTimeout(
          () => resolve(new Response(JSON.stringify({ candidates: [] }), { status: 200 })),
          ms,
        );
        init?.signal?.addEventListener("abort", () => {
          clearTimeout(timer);
          reject(new DOMException("aborted", "AbortError"));
        });
      });
    }) as typeof fetch;
  }

  it("lets an AI fix suggestion answer after the read bound and before its own", async () => {
    vi.useFakeTimers();
    const seen: string[] = [];
    const client = createBowrainClient({
      baseUrl: "http://server",
      getAccessToken: () => "t",
      fetch: answersAfter(45_000, seen),
    });
    const pending = client.fixCandidates(scope, fixCard, { ai: true });
    await vi.advanceTimersByTimeAsync(45_000);
    await expect(pending).resolves.toMatchObject({ candidates: [] });
    expect(seen).toHaveLength(1);
    expect(seen[0]).toContain("ai=true");
    expect(READ_TIMEOUT_MS).toBeLessThan(45_000);
  });

  it("ends an AI fix suggestion at its own bound", async () => {
    vi.useFakeTimers();
    const client = createBowrainClient({
      baseUrl: "http://server",
      getAccessToken: () => "t",
      fetch: answersAfter(10 * 60_000, []),
    });
    const pending = client.fixCandidates(scope, fixCard, { ai: true }).catch((e: unknown) => e);
    await vi.advanceTimersByTimeAsync(MODEL_READ_TIMEOUT_MS);
    const err = await pending;
    expect(err).toBeInstanceOf(RequestTimeoutError);
    expect((err as RequestTimeoutError).timeoutMs).toBe(MODEL_READ_TIMEOUT_MS);
  });

  it("keeps the read bound for fix suggestions that call no model", async () => {
    vi.useFakeTimers();
    const client = createBowrainClient({
      baseUrl: "http://server",
      getAccessToken: () => "t",
      fetch: answersAfter(45_000, []),
    });
    const pending = client.fixCandidates(scope, fixCard).catch((e: unknown) => e);
    await vi.advanceTimersByTimeAsync(READ_TIMEOUT_MS);
    const err = await pending;
    expect(err).toBeInstanceOf(RequestTimeoutError);
    expect((err as RequestTimeoutError).timeoutMs).toBe(READ_TIMEOUT_MS);
  });
});

describe("documents", () => {
  const body = {
    item_stats: [
      {
        item_id: "i1",
        item_name: "docs/guide/billing.md",
        collection_id: "c1",
        block_count: 12,
        locales: [
          { locale: "nb", translated_blocks: 12 },
          { locale: "de", translated_blocks: 0 },
        ],
      },
      {
        item_id: "i2",
        item_name: "docs/App.kbf.json",
        source_path: "docs/App.tsx",
        block_count: 3,
        locales: null,
      },
    ],
    item_total: 5,
    item_base: "docs/",
    collection_stats: [
      { collection_id: "c1", collection_name: "Help Center", item_count: 4 },
      { collection_id: "c2", collection_name: "Empty", item_count: 0 },
      { collection_id: "", item_count: 1 },
    ],
  };
  const reading = (answer: unknown, urls: string[]) =>
    createBowrainClient({
      baseUrl: "http://server",
      getAccessToken: () => "t",
      fetch: (async (url: string) => {
        urls.push(url);
        return new Response(JSON.stringify(answer), { status: 200 });
      }) as typeof fetch,
    });
  const scope = { workspace: "acme", project: "p1" };

  it("reads a page of the project's files, with where the next one starts", async () => {
    const urls: string[] = [];
    const page = await reading(body, urls).documents(scope, { limit: 2 });
    expect(urls).toEqual([
      "http://server/api/v1/acme/p1/dashboard/main?sort=name&limit=2&offset=0",
    ]);
    expect(page).toEqual({
      documents: [
        {
          id: "i1",
          item: "docs/guide/billing.md",
          path: "docs/guide/billing.md",
          collection: "c1",
          locales: ["nb"],
        },
        {
          id: "i2",
          item: "docs/App.kbf.json",
          path: "docs/App.tsx",
          collection: undefined,
          locales: [],
        },
      ],
      total: 5,
      base: "docs/",
      collections: [
        { id: "c1", name: "Help Center", documents: 4 },
        { id: "", name: "", documents: 1 },
      ],
      nextOffset: 2,
    });
  });

  it("ends at the last file, and at a page that came back empty", async () => {
    const last = await reading(body, []).documents(scope, { limit: 2, offset: 3 });
    expect(last.nextOffset).toBeUndefined();
    const none = await reading({ item_stats: null, item_total: 5 }, []).documents(scope, {
      offset: 2,
    });
    expect(none.documents).toEqual([]);
    expect(none.nextOffset, "an empty page never asks for itself again").toBeUndefined();
  });

  it("narrows to one collection, and to the files in none", async () => {
    const urls: string[] = [];
    const client = reading(body, urls);
    await client.documents(scope, { collection: "c1", limit: 2 });
    await client.documents(scope, { collection: "", limit: 2 });
    expect(urls.map((u) => new URL(u).search)).toEqual([
      "?collection=c1&sort=name&limit=2&offset=0",
      "?ungrouped=1&sort=name&limit=2&offset=0",
    ]);
  });
});

describe("readPassage", () => {
  const request = {
    ref: { doc: "docs/a b.md", block: "h/p", edition: "nb" },
    extent: "document" as const,
    marks: [],
  };
  const answering = (status: number, body: unknown, calls: { url: string; init?: RequestInit }[]) =>
    createBowrainClient({
      baseUrl: "http://server",
      getAccessToken: () => "t",
      fetch: (async (url: string, init?: RequestInit) => {
        calls.push({ url, init });
        return new Response(JSON.stringify(body), { status });
      }) as typeof fetch,
    });
  const scope = { workspace: "acme", project: "p1", stream: "a b" };

  it("asks for a place in the stream it is in, and gives the answer as it is", async () => {
    const calls: { url: string; init?: RequestInit }[] = [];
    const passage = { schema: "kapi.passage/v1", units: [], marks: [] };
    expect(await answering(200, passage, calls).readPassage(scope, request)).toEqual(passage);
    expect(calls[0].url).toBe("http://server/api/v1/acme/projects/p1/streams/a%20b/passages/read");
    expect(calls[0].init?.method).toBe("POST");
    expect(JSON.parse(String(calls[0].init?.body))).toEqual(request);
  });

  it("says why the server refused a place, and nothing about another error", async () => {
    const refusal = { code: "not_found", field: "block", message: "no such text" };
    const refused = await answering(404, { error: "no such text", code: "not_found", refusal }, [])
      .readPassage(scope, request)
      .catch((e: unknown) => e);
    expect(refusalOf(refused)).toEqual(refusal);
    const failed = await answering(500, { error: "internal error" }, [])
      .readPassage(scope, request)
      .catch((e: unknown) => e);
    expect(failed).toBeInstanceOf(ApiError);
    expect(refusalOf(failed)).toBeUndefined();
    expect(refusalOf(new Error("offline"))).toBeUndefined();
  });
});

describe("change reads", () => {
  const calls: { url: string; init?: RequestInit }[] = [];
  const answering = (status: number, body: unknown) =>
    createBowrainClient({
      baseUrl: "http://server",
      getAccessToken: () => "t",
      fetch: (async (url: string, init?: RequestInit) => {
        calls.push({ url, init });
        return new Response(JSON.stringify(body), { status });
      }) as typeof fetch,
    });
  afterEach(() => {
    calls.length = 0;
  });
  const scope = { workspace: "acme", project: "p1" };

  it("posts read, describe and history beside the changes route", async () => {
    const page = {
      doc: "a.json",
      home: "stream:main",
      format: "json",
      head: "h",
      blocks: [],
      next: "c2",
    };
    const read = await answering(200, page).readChanges(scope, {
      doc: "a.json",
      limit: 50,
      cursor: "c1",
    });
    expect(read.next).toBe("c2");
    expect(calls[0]?.url).toBe("http://server/api/v1/acme/projects/p1/streams/main/changes/read");
    expect(calls[0]?.init?.method).toBe("POST");
    expect(JSON.parse(String(calls[0]?.init?.body))).toEqual({
      doc: "a.json",
      limit: 50,
      cursor: "c1",
    });

    await answering(200, {
      format: "json",
      editions: "in_file",
      ops: {},
      native: [],
    }).describeChanges({ ...scope, stream: "draft" }, { doc: "a.json" });
    expect(calls[1]?.url).toBe(
      "http://server/api/v1/acme/projects/p1/streams/draft/changes/describe",
    );

    const ref = { doc: "a.json", block: "b1", edition: "fr" };
    const hist = await answering(200, { ref, rev: "r", entries: [] }).changeHistory(scope, {
      ref,
      limit: 5,
    });
    expect(hist.rev).toBe("r");
    expect(calls[2]?.url).toBe(
      "http://server/api/v1/acme/projects/p1/streams/main/changes/history",
    );
  });

  it("throws a refused read with its code", async () => {
    const refusal = {
      code: "stale",
      field: "cursor",
      message: "a.json changed since the page the cursor came from",
    };
    const err = await answering(409, { error: refusal.message, code: "stale", refusal })
      .readChanges(scope, { doc: "a.json", cursor: "old" })
      .catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect((err as ApiError).status).toBe(409);
    expect((err as ApiError).message).toBe(refusal.message);
    expect(((err as ApiError).body as { code: string }).code).toBe("stale");
  });
});
