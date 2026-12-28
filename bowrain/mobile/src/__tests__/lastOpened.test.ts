// What was opened last in Content and Context, as the device keeps it.
import Storage from "expo-sqlite/kv-store";

import {
  forgetOpened,
  lastOpened,
  loadLastOpened,
  parseLastOpened,
  rememberOpened,
} from "../lib/lastOpened";

const document = { ws: "acme", project: "p1", item: "docs/a.md", locales: ["nb"] };
const page = { ws: "acme", project: "p1", ref: "concept:c1", label: "berth" };
const KEY = "bowrain.last-opened";

beforeEach(forgetOpened);

describe("what was opened last", () => {
  it("reads only a well-formed stored value", () => {
    expect(parseLastOpened(null)).toEqual({});
    expect(parseLastOpened("not json")).toEqual({});
    expect(parseLastOpened("null")).toEqual({});
    expect(parseLastOpened(JSON.stringify({ content: { ...document, locales: "nb" } }))).toEqual(
      {},
    );
    // One bad place does not cost the other.
    expect(parseLastOpened(JSON.stringify({ content: document, context: { ws: 1 } }))).toEqual({
      content: document,
    });
  });

  it("is kept per tab across a start, for its own project", () => {
    rememberOpened("content", document);
    rememberOpened("context", page);
    loadLastOpened();
    expect(lastOpened("content", document)).toEqual(document);
    expect(lastOpened("context", page)).toEqual(page);
    expect(lastOpened("content", { ws: "acme", project: "p2" })).toBeUndefined();
  });

  it("is forgotten at sign-out", async () => {
    rememberOpened("content", document);
    forgetOpened();
    await Promise.resolve();
    expect(Storage.getItemSync(KEY)).toBeNull();
    loadLastOpened();
    expect(lastOpened("content", document)).toBeUndefined();
  });
});
