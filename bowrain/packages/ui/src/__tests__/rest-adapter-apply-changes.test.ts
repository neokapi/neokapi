import { describe, it, expect, vi, afterEach } from "vite-plus/test";
import type { ChangeResult } from "@neokapi/contract-types";
import { contentChangeSet, decideTranslation } from "@neokapi/editor";
import { RestApiAdapter } from "../api/rest-adapter";
import type { BlockInfo } from "../types/api";

// RestApiAdapter.applyChanges: the transport that sends a change set to the
// stream's changes route. The operations it carries are tested in
// @neokapi/editor.

const block: BlockInfo = {
  id: "b1",
  source: "Read the guide",
  source_runs: [
    { text: "Read the " },
    { pcOpen: { id: "1", type: "link:hyperlink", data: '<a href="/g">', equiv: "a" } },
    { text: "guide" },
    { pcClose: { id: "1", type: "link:hyperlink", data: "</a>", equiv: "a" } },
  ],
  targets: { fr: { text: "Lire le guide", status: "translated" } },
  translatable: true,
  has_spans: true,
  properties: {},
  target_revisions: { fr: "r:00000000000000aa", de: "absent" },
};

describe("RestApiAdapter.applyChanges", () => {
  afterEach(() => vi.unstubAllGlobals());

  function answer(status: number, body: unknown) {
    const fetchMock = vi.fn().mockResolvedValue({
      ok: status >= 200 && status < 300,
      status,
      json: async () => body,
      text: async () => JSON.stringify(body),
      headers: { get: () => null },
    });
    vi.stubGlobal("fetch", fetchMock);
    return fetchMock;
  }

  const set = contentChangeSet([decideTranslation("guide.md", block, "fr", "establish")]);

  it("posts the change set to the stream's changes route", async () => {
    const fetchMock = answer(200, {
      schema: "kapi.change-result/v1",
      status: "applied",
      record: "c1",
      docs: [],
      ops: [],
    });
    const res = await new RestApiAdapter("http://server").applyChanges("acme", "p 1", set, "dev");
    expect(res.status).toBe("applied");
    const [url, init] = fetchMock.mock.calls[0];
    expect(url).toBe("http://server/api/v1/acme/projects/p%201/streams/dev/changes");
    expect(init.method).toBe("POST");
    expect(JSON.parse(init.body)).toEqual(set);
  });

  it("answers a refusal with its result rather than an error", async () => {
    const refusal = {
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
          current: { rev: "r:00000000000000bb", text: "Lisez le guide" },
        },
      ],
    };
    answer(409, refusal);
    const res = await new RestApiAdapter("http://server").applyChanges("acme", "p1", set);
    expect(res).toEqual(refusal);
  });

  it("rejects an answer that is no change result", async () => {
    answer(403, { error: "forbidden", message: "no access to the project" });
    await expect(
      new RestApiAdapter("http://server").applyChanges("acme", "p1", set),
    ).rejects.toThrow(/no access to the project/);
  });
});
