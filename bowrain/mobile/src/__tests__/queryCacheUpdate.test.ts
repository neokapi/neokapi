import type { PersistedClient } from "@tanstack/react-query-persist-client";

import { answerShapes } from "../../answer-shapes.js";
import { CACHE_MAX_AGE, decisionsIn, recordOf, usableAnswers } from "../lib/queryClient";

const NOW = 100 * CACHE_MAX_AGE;

const query = (key: string, dataUpdatedAt = NOW) =>
  ({
    queryKey: [key],
    queryHash: key,
    state: { status: "success", data: [key], dataUpdatedAt },
  }) as never;

const client = (shapes?: string, queries?: never[]): PersistedClient & { shapes?: string } => ({
  timestamp: 1,
  buster: "1",
  shapes,
  clientState: {
    queries: queries ?? [query("review-home"), query("decision-log"), query("decision-notices")],
    mutations: [{ mutationKey: ["decision"], state: { variables: { id: "d1" } } } as never],
  },
});

const keys = (c: PersistedClient | undefined) =>
  c?.clientState.queries.map((q) => String((q.queryKey as unknown[])[0]));

describe("the answers on the device after an update", () => {
  it("stay while their shapes are the same", () => {
    const out = usableAnswers(client("s1"), "s1", NOW);
    expect(keys(out)).toEqual(["review-home"]);
    expect(out).not.toHaveProperty("shapes");
  });

  it("go when an update changes the shapes", () => {
    expect(keys(usableAnswers(client("s1"), "s2", NOW))).toEqual([]);
  });

  it("go when their shapes are not known", () => {
    expect(keys(usableAnswers(client(), "s1", NOW))).toEqual([]);
    expect(keys(usableAnswers(client(""), "", NOW))).toEqual([]);
  });

  // keptDecisions.test.tsx follows these to the device and to the server.
  it("hand over the decision log, notices and queue, whichever update wrote them", () => {
    const found = { log: ["decision-log"], notices: ["decision-notices"], queue: [{ send: "d1" }] };
    expect(decisionsIn(client("s1"))).toEqual(found);
    expect(decisionsIn(client())).toEqual(found);
    expect(decisionsIn(undefined)).toBeUndefined();
  });

  it("are none in an empty store", () => {
    expect(usableAnswers(undefined, "s1", NOW)).toBeUndefined();
  });
});

describe("how long and how many answers stay", () => {
  it("leaves out each answer that is older than a week", () => {
    const week = [query("new"), query("old", NOW - CACHE_MAX_AGE - 1)];
    expect(keys(usableAnswers(client("s1", week), "s1", NOW))).toEqual(["new"]);
  });

  it("writes the newest answers up to the limit", () => {
    const three = client("s1", [query("a", 1), query("b", 3), query("c", 2)]);
    const all = JSON.parse(recordOf(three, "s1")) as PersistedClient;
    expect(keys(all)).toEqual(["b", "c", "a"]);
    expect(all).toMatchObject({ timestamp: 1, buster: "1", shapes: "s1" });
    expect(all.clientState.mutations).toEqual([]);
    const two = 2 * JSON.stringify(query("b", 3)).length;
    expect(keys(JSON.parse(recordOf(three, "s1", two)))).toEqual(["b", "c"]);
    expect(keys(JSON.parse(recordOf(three, "s1", 0)))).toEqual([]);
  });
});

it("computes the shapes from the source", () => {
  expect(answerShapes()).toMatch(/^[0-9a-f]{16}$/);
  expect(answerShapes()).toBe(answerShapes());
});
