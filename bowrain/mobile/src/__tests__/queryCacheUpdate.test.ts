import type { PersistedClient } from "@tanstack/react-query-persist-client";

import { decisionsIn, forRunningUpdate } from "../lib/queryClient";

const query = (key: string) =>
  ({ queryKey: [key], queryHash: key, state: { status: "success", data: [key] } }) as never;

const client = (updateId?: string): PersistedClient & { updateId?: string } => ({
  timestamp: 1,
  buster: "1",
  updateId,
  clientState: {
    queries: [query("review-home"), query("decision-log"), query("decision-notices")],
    mutations: [{ mutationKey: ["decision"], state: { variables: { id: "d1" } } } as never],
  },
});

const keys = (c: PersistedClient | undefined) =>
  c?.clientState.queries.map((q) => String((q.queryKey as unknown[])[0]));

describe("persisted cache across updates", () => {
  it("keeps the server responses when the running update wrote them", () => {
    const out = forRunningUpdate(client("u1"), "u1");
    expect(keys(out)).toEqual(["review-home"]);
    expect(out).not.toHaveProperty("updateId");
  });

  it("drops the server responses after an update", () => {
    expect(keys(forRunningUpdate(client("u1"), "u2"))).toEqual([]);
  });

  it("treats a cache with no recorded update as written by another", () => {
    expect(keys(forRunningUpdate(client(), "embedded"))).toEqual([]);
  });

  // keptDecisions.test.tsx follows these to the device and to the server.
  it("hands over the decision log, notices and queue, whichever update wrote them", () => {
    const found = { log: ["decision-log"], notices: ["decision-notices"], queue: [{ send: "d1" }] };
    expect(decisionsIn(client("u1"))).toEqual(found);
    expect(decisionsIn(client())).toEqual(found);
    expect(decisionsIn(undefined)).toBeUndefined();
  });

  it("passes through an empty store", () => {
    expect(forRunningUpdate(undefined, "u1")).toBeUndefined();
  });
});
