// A correction the server refuses keeps the person's words, through the real
// queue and the client's own request and answer code. Only fetch is a double:
// a server that holds one or more texts and refuses a set whose revision moved.
import { createBowrainClient, type DeckCard } from "@neokapi/bowrain-client";
import type { Run } from "@neokapi/kapi-format";
import { dehydrate, hydrate, onlineManager, type QueryClient } from "@tanstack/react-query";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react-native";
import { router } from "expo-router";

import { DecisionNotices } from "../components/DecisionNotices";
import {
  GRACE_MS,
  holdDecision,
  readNotices,
  readStanding,
  releaseDue,
  setDecisionClient,
  type DecisionVars,
} from "../lib/decisions";
import { discardedBySignOut } from "../lib/signOut";
import { createDecisionTestClient, withTestProviders } from "./testProviders";

jest.mock("expo-router", () => jest.requireActual("./routerMock").expoRouter);

const name: Run = { ph: { id: "1", type: "x-var", data: "{{name}}", equiv: "{{name}}" } };
const scope = { workspace: "ws", project: "p" };
const text = (s: string): Run[] => [{ text: s }, name];

const card: DeckCard = {
  key: "b1:nb",
  blockId: "b1",
  item: "i18n/en.json",
  locale: "nb",
  collectionId: "",
  source: text("Save the workspace for "),
  target: text("Lagre arbeidsrommet for "),
  targetRevision: "r:1",
  sourceRevision: "r:s1",
  group: "closer",
  notes: [],
  findingsCount: 0,
  failingFindingsCount: 0,
  ownWork: false,
};

interface Held {
  source: Run[];
  target: Run[];
  rev: number;
  sourceRev: string;
  waiting: boolean;
}

interface Sent {
  ops: { op: string; at: { block: string }; if_match: string; runs?: Run[] }[];
}

function project() {
  const texts: Record<string, Held> = {
    b1: { source: card.source, target: card.target, rev: 1, sourceRev: "r:s1", waiting: true },
  };
  const sent: Sent[] = [];
  const state = { down: false, refuse: "" };
  const answer = (status: number, body: unknown) => new Response(JSON.stringify(body), { status });
  const fetch = (async (url: string, init: RequestInit) => {
    const container = /\/blocks\/[^/]+\/([^/]+)\/container/.exec(url);
    if (container) {
      if (state.down) throw new Error("Network request failed");
      const held = texts[container[1]];
      if (!held) return answer(404, { error: "block not found" });
      return answer(200, {
        kind: "window",
        title: "i18n/en.json",
        item_name: "i18n/en.json",
        locale: "nb",
        focus: container[1],
        units: [
          {
            block_id: container[1],
            item_name: "i18n/en.json",
            key: container[1],
            role: "text",
            source_runs: held.source,
            target_runs: held.target,
            source_revision: held.sourceRev,
            target_revision: `r:${held.rev}`,
            waiting: held.waiting,
          },
        ],
      });
    }
    const set = JSON.parse(String(init.body)) as Sent;
    sent.push(set);
    const result = (status: string, ops: unknown[]) => ({
      schema: "kapi.change-result/v1",
      status,
      record: null,
      docs: [],
      ops,
    });
    if (state.refuse) {
      const error = { code: "not_permitted", message: state.refuse };
      return answer(
        403,
        result("refused", [{ i: 0, op: "set_content", status: "refused", error }]),
      );
    }
    const stale = set.ops.findIndex((op) => op.if_match !== `r:${texts[op.at.block].rev}`);
    if (stale >= 0) {
      const op = set.ops[stale];
      const error = { code: "stale", field: "if_match", message: "the translation moved" };
      return answer(409, result("refused", [{ i: stale, op: op.op, status: "refused", error }]));
    }
    for (const op of set.ops) if (op.runs) texts[op.at.block].target = op.runs;
    return answer(
      200,
      result(
        "applied",
        set.ops.map((op, i) => ({ i, op: op.op, status: "applied", after: "r:9" })),
      ),
    );
  }) as typeof globalThis.fetch;
  const client = createBowrainClient({
    baseUrl: "http://server",
    getAccessToken: () => "t",
    fetch,
  });
  /** Somebody else saves another translation. */
  const change = (id: string, target: Run[]) => {
    texts[id] = { ...texts[id], target, rev: texts[id].rev + 1 };
  };
  return { texts, sent, state, client, change };
}

let made = 0;
const correction = (words: string, c: DeckCard = card): DecisionVars => ({
  id: `d${++made}`,
  scope,
  card: c,
  kind: "fix",
  runs: text(words),
  reasons: ["wrong_term"],
  madeAt: Date.now(),
});

const clients: QueryClient[] = [];
function phone(): QueryClient {
  const qc = createDecisionTestClient();
  clients.push(qc);
  return qc;
}

/** Send what is held on the device now. */
async function send(qc: QueryClient) {
  await act(async () => {
    releaseDue(qc, Date.now() + 2 * GRACE_MS);
    await settle();
  });
}

function show(qc: QueryClient, s: ReturnType<typeof project>, at = scope) {
  return render(
    withTestProviders(
      <DecisionNotices
        scope={at}
        locale="nb"
        loadStanding={(v) => readStanding(s.client, v)}
        onSave={(c, runs, reasons) =>
          holdDecision(qc, { ...correction("", c), scope: at, runs, reasons })
        }
      />,
      qc,
    ),
  );
}

const settle = () => new Promise((r) => setTimeout(r, 20));
const press = (el: Parameters<typeof fireEvent.press>[0]) =>
  act(async () => {
    await fireEvent.press(el);
    await settle();
  });
const type = (el: Parameters<typeof fireEvent.press>[0], words: string) =>
  act(async () => {
    await fireEvent.changeText(el, words);
    await settle();
  });
const typed = () => screen.getByTestId("editor-field-0").props.value as string;

describe("a correction the server refuses", () => {
  afterEach(() => {
    for (const qc of clients.splice(0)) qc.clear();
    onlineManager.setOnline(true);
    setDecisionClient(null);
  });

  it("shows the current text beside the person's words, and saves theirs over it", async () => {
    const s = project();
    setDecisionClient(s.client);
    const qc = phone();
    s.change("b1", text("Lagre området for "));
    holdDecision(qc, correction("Lagre arbeidsområdet for "));
    await send(qc);
    await show(qc, s);

    expect(await screen.findByText(/Your words are kept/)).toBeTruthy();
    expect(screen.queryByText("Dismiss")).toBeNull();
    await press(screen.getByTestId("notice-open-words"));
    const current = await screen.findByTestId("kept-current");
    expect(within(current).getByText(/Lagre området for/)).toBeTruthy();
    expect(typed()).toBe("Lagre arbeidsområdet for ");
    expect(screen.getByText(/Someone changed this translation/)).toBeTruthy();

    await type(screen.getByTestId("editor-field-0"), "Lagre hele arbeidsområdet for ");
    // The text opens in its document, and the typed words are there afterwards.
    await press(current);
    expect(router.push).toHaveBeenLastCalledWith({
      pathname: "/[ws]/[project]/document",
      params: expect.objectContaining({ item: "i18n/en.json", unit: "b1", locale: "nb" }),
    });
    expect(screen.queryByTestId("kept-save")).toBeNull();
    await press(screen.getByTestId("notice-open-words"));
    expect(typed()).toBe("Lagre hele arbeidsområdet for ");
    await press(await screen.findByTestId("kept-save"));
    await waitFor(() => expect(screen.queryByTestId("notice-stale")).toBeNull());
    await send(qc);
    expect(s.sent).toHaveLength(2);
    expect(s.sent[1].ops.map((op) => [op.op, op.if_match])).toEqual([
      ["set_content", "r:2"],
      ["decide", "r:2"],
    ]);
    expect(s.sent[1].ops[0].runs).toMatchObject([
      { text: "Lagre hele arbeidsområdet for " },
      { ph: { id: "1" } },
    ]);
    expect(readNotices(qc)).toEqual([]);
  });

  it("is named before signing out discards it", async () => {
    const s = project();
    setDecisionClient(s.client);
    const qc = phone();
    expect(discardedBySignOut(qc)).toBeUndefined();
    s.change("b1", text("Lagre området for "));
    holdDecision(qc, correction("Lagre arbeidsområdet for "));
    expect(discardedBySignOut(qc)).toEqual({
      title: "Decisions not sent",
      message: "1 decision has not reached the server. Signing out discards it.",
    });
    await send(qc);
    expect(discardedBySignOut(qc)).toEqual({
      title: "Corrections not saved",
      message: "1 correction was not saved. Signing out discards your words.",
    });
    holdDecision(qc, correction("Lagre rommet for "));
    expect(discardedBySignOut(qc)?.message).toBe(
      "1 decision has not reached the server. Signing out discards it.\n\n" +
        "1 correction was not saved. Signing out discards your words.",
    );
  });

  it("keeps the words again when the text changed once more", async () => {
    const s = project();
    setDecisionClient(s.client);
    const qc = phone();
    s.change("b1", text("Lagre området for "));
    holdDecision(qc, correction("Lagre arbeidsområdet for "));
    await send(qc);
    await show(qc, s);
    await press(await screen.findByTestId("notice-open-words"));
    await screen.findByTestId("kept-current");
    await type(screen.getByTestId("editor-field-0"), "Lagre alt for ");
    await press(screen.getByTestId("kept-save"));

    s.change("b1", text("Lagre stedet for "));
    await send(qc);
    expect(s.texts.b1.target).toEqual(text("Lagre stedet for "));
    await press(await screen.findByTestId("notice-open-words"));
    const current = await screen.findByTestId("kept-current");
    expect(within(current).getByText(/Lagre stedet for/)).toBeTruthy();
    expect(typed()).toBe("Lagre alt for ");
    expect(readNotices(qc)).toHaveLength(1);
  });

  it("keeps the words, and what is typed on, when the app is closed", async () => {
    const s = project();
    setDecisionClient(s.client);
    const before = phone();
    s.change("b1", text("Lagre området for "));
    holdDecision(before, correction("Lagre arbeidsområdet for "));
    await send(before);
    const view = await show(before, s);
    s.state.down = true;
    await press(await screen.findByTestId("notice-open-words"));
    expect(await screen.findByTestId("kept-retry")).toBeTruthy();
    expect(screen.queryByTestId("kept-save")).toBeNull();
    await type(screen.getByTestId("editor-field-0"), "Lagre alt for ");
    const persisted = JSON.parse(JSON.stringify(dehydrate(before)));
    await view.unmount();

    const after = phone();
    hydrate(after, persisted);
    s.state.down = false;
    await show(after, s);
    await press(await screen.findByTestId("notice-open-words"));
    expect(await screen.findByTestId("kept-save")).toBeTruthy();
    expect(typed()).toBe("Lagre alt for ");
  });

  it("reads the current text again each time it opens", async () => {
    const s = project();
    setDecisionClient(s.client);
    const qc = phone();
    s.change("b1", text("Lagre området for "));
    holdDecision(qc, correction("Lagre arbeidsområdet for "));
    await send(qc);
    await show(qc, s);
    await press(await screen.findByTestId("notice-open-words"));
    await screen.findByTestId("kept-current");
    await press(screen.getByTestId("kept-close"));
    s.change("b1", text("Lagre stedet for "));
    await press(screen.getByTestId("notice-open-words"));
    const current = await screen.findByTestId("kept-current");
    expect(within(current).getByText(/Lagre stedet for/)).toBeTruthy();
  });

  it("sends nothing when the person keeps the current text", async () => {
    const s = project();
    setDecisionClient(s.client);
    const qc = phone();
    s.change("b1", text("Lagre området for "));
    s.texts.b1.waiting = false;
    holdDecision(qc, correction("Lagre arbeidsområdet for "));
    await send(qc);
    await show(qc, s);
    await press(await screen.findByTestId("notice-open-words"));
    expect(await screen.findByText("Already approved")).toBeTruthy();
    await press(screen.getByTestId("kept-discard"));
    await send(qc);
    expect(s.sent).toHaveLength(1);
    expect(readNotices(qc)).toEqual([]);
  });

  it("says why the server refused it, and keeps the words", async () => {
    const s = project();
    setDecisionClient(s.client);
    s.state.refuse = "you may not change this translation";
    const qc = phone();
    holdDecision(qc, correction("Lagre arbeidsområdet for "));
    await send(qc);
    await show(qc, s);
    expect(await screen.findByText(/did not accept your correction/)).toBeTruthy();
    expect(screen.getByText("you may not change this translation")).toBeTruthy();
    await press(screen.getByTestId("notice-open-words"));
    await waitFor(() => expect(typed()).toBe("Lagre arbeidsområdet for "));
  });

  it("says when the text is gone, and still shows the words", async () => {
    const s = project();
    setDecisionClient(s.client);
    s.change("b1", text("Lagre området for "));
    const qc = phone();
    holdDecision(qc, correction("Lagre arbeidsområdet for "));
    await send(qc);
    delete s.texts.b1;
    await show(qc, s);
    await press(await screen.findByTestId("notice-open-words"));
    expect(await screen.findByTestId("kept-gone")).toBeTruthy();
    expect(typed()).toBe("Lagre arbeidsområdet for ");
    expect(screen.queryByTestId("kept-save")).toBeNull();
    await press(screen.getByText("Delete my version"));
    expect(readNotices(qc)).toEqual([]);
  });

  it("shows no notice of another project", async () => {
    const s = project();
    setDecisionClient(s.client);
    s.change("b1", text("Lagre området for "));
    const qc = phone();
    holdDecision(qc, correction("Lagre arbeidsområdet for "));
    await send(qc);
    expect(readNotices(qc)).toHaveLength(1);
    await show(qc, s, { workspace: "ws", project: "another" });
    expect(screen.queryByTestId("notice-stale")).toBeNull();
  });

  it("reads every copy again, and leaves out one that is another text now", async () => {
    const s = project();
    const copy = (id: string) => ({
      blockId: id,
      item: `i18n/${id}.json`,
      collectionId: "",
      targetRevision: "r:1",
      sourceRevision: "r:s1",
    });
    const held = s.texts.b1;
    Object.assign(s.texts, {
      same: { ...held },
      changed: { ...held, target: text("Lagre stedet for "), rev: 3 },
      other: { ...held, source: text("Open the workspace for "), sourceRev: "r:s2" },
    });
    const copies = ["same", "changed", "other", "gone"].map(copy);
    const standing = await readStanding(
      s.client,
      correction("Lagre arbeidsområdet for ", { ...card, copies }),
    );
    expect(standing.card.copies?.map((c) => [c.blockId, c.targetRevision])).toEqual([
      ["same", "r:1"],
      ["changed", "r:3"],
    ]);
    expect(standing.texts.map((x) => [x.blockId, x.target])).toEqual([
      ["b1", card.target],
      ["changed", text("Lagre stedet for ")],
    ]);
    expect([standing.changed, standing.originalChanged]).toEqual([true, false]);
  });

  it("shows the note of a rejection that was not recorded", async () => {
    const s = project();
    setDecisionClient(s.client);
    s.change("b1", text("Lagre området for "));
    const qc = phone();
    holdDecision(qc, { ...correction(""), kind: "reject", runs: undefined, note: "Bruk område." });
    await send(qc);
    await show(qc, s);
    expect(await screen.findByText("Your note: Bruk område.")).toBeTruthy();
    expect(screen.queryByTestId("notice-open-words")).toBeNull();
    await press(screen.getByText("Dismiss"));
    expect(readNotices(qc)).toEqual([]);
  });
});
