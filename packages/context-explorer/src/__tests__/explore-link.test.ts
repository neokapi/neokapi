import { describe, expect, it } from "vite-plus/test";
import { exploreLink, parseExploreLink } from "../explore/link";

describe("exploreLink", () => {
  it("writes the web explorer's Focus URL for a node", () => {
    expect(
      exploreLink("https://app.bowrain.cloud/", {
        workspace: "acme",
        project: "p-1",
        node: { kind: "block", id: "k1_abc" },
      }),
    ).toBe(
      "https://app.bowrain.cloud/acme/context/explorer?project=p-1&view=focus&node=block%3Ak1_abc",
    );
  });

  it("opens the project's map when no node is named", () => {
    expect(exploreLink("http://localhost:8080", { workspace: "acme", project: "p-1" })).toBe(
      "http://localhost:8080/acme/context/explorer?project=p-1",
    );
  });

  it("reads back every kind it writes, the project default point included", () => {
    for (const node of [
      { kind: "block", id: "k1_abc" },
      { kind: "concept", id: "c 1/2" },
      { kind: "point", id: "" },
      { kind: "document", id: "docs/a b.md" },
      { kind: "voice", id: "v" },
      { kind: "person", id: "u-1" },
      { kind: "decision", id: "d/1#x" },
    ] as const) {
      const url = exploreLink("https://app.bowrain.cloud", {
        workspace: "a b",
        project: "p",
        node,
      });
      expect(parseExploreLink(url)).toEqual({ workspace: "a b", project: "p", node });
    }
  });
});

describe("parseExploreLink", () => {
  it("reads a path with its query, as a universal link arrives", () => {
    expect(parseExploreLink("/acme/context/explorer?project=p&view=focus&node=term:c1")).toEqual({
      workspace: "acme",
      project: "p",
      node: { kind: "concept", id: "c1" },
    });
  });

  it("keeps the project when the node is not a Focus node", () => {
    expect(parseExploreLink("/acme/context/explorer?project=p&view=map&zoom=x")).toEqual({
      workspace: "acme",
      project: "p",
      node: undefined,
    });
    expect(parseExploreLink("/acme/context/explorer?project=p&view=focus&node=nope:1")).toEqual({
      workspace: "acme",
      project: "p",
      node: undefined,
    });
  });

  it("refuses other paths and links with no project", () => {
    expect(parseExploreLink("/auth/callback?code=x&state=y")).toBeUndefined();
    expect(parseExploreLink("/acme/context/concepts")).toBeUndefined();
    expect(parseExploreLink("/acme/context/explorer")).toBeUndefined();
  });
});
