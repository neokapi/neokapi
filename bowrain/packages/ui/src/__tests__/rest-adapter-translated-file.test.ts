import { afterEach, describe, expect, it, vi } from "vite-plus/test";
import { RestApiAdapter } from "../api/rest-adapter";
import { ApiError } from "../errors/ApiError";

const original = new File(["# Bikes"], "guide.md", { type: "text/markdown" });
const request = { item: "docs/a guide.md", locale: "nb", stream: "draft/1" };
const path = "/api/v1/acme/p1/items/draft%2F1/translated?item=docs%2Fa%20guide.md&locale=nb";

function serve(...answers: Response[]) {
  const fetched = vi.fn(
    async (..._args: Parameters<typeof fetch>) => answers.shift() ?? new Response(null),
  );
  vi.stubGlobal("fetch", fetched);
  return fetched;
}

afterEach(() => vi.unstubAllGlobals());

describe("the translated copy of a file", () => {
  it("sends the file as it is and answers the bytes with their counts", async () => {
    const bytes = new Uint8Array([0x50, 0x4b, 0xff, 0x00, 0xfe]);
    const fetched = serve(
      new Response(bytes, { headers: { "X-Bowrain-Texts": "11", "X-Bowrain-Translated": "8" } }),
    );
    const got = await new RestApiAdapter("").translateFile("acme", "p1", request, original);

    const [url, init] = fetched.mock.calls[0];
    expect(url).toBe(path);
    expect(init?.method).toBe("POST");
    const sent = (init?.body as FormData).getAll("files") as File[];
    expect(sent.map((f) => f.name)).toEqual(["guide.md"]);
    expect(await sent[0].text()).toBe("# Bikes");
    expect(got).toMatchObject({ texts: 11, translated: 8 });
    expect(new Uint8Array(await got.content.arrayBuffer())).toEqual(bytes);
  });

  it("says that a person went on with a file that differs", async () => {
    const fetched = serve(new Response("x"));
    await new RestApiAdapter("").translateFile("acme", "p1", request, original, true);
    expect(fetched.mock.calls[0][0]).toBe(`${path}&partial=true`);
  });

  it("throws a refusal with its code and its counts", async () => {
    serve(
      Response.json(
        { error: "file_differs", message: "…", matched: 4, in_file: 5, in_document: 6 },
        { status: 409 },
      ),
    );
    const refused = await new RestApiAdapter("")
      .translateFile("acme", "p1", request, original)
      .catch((e: unknown) => e);
    expect(refused).toBeInstanceOf(ApiError);
    expect(refused).toMatchObject({
      code: "file_differs",
      details: { matched: 4, in_file: 5, in_document: 6 },
    });
  });

  it("renews an expired session once and sends the file again", async () => {
    const fetched = serve(
      new Response("", { status: 401 }),
      Response.json({ access_token: "new", refresh_token: "r" }),
      new Response("done"),
    );
    const got = await new RestApiAdapter("").translateFile("acme", "p1", request, original);
    expect(await got.content.text()).toBe("done");
    expect(fetched.mock.calls.map(([url]) => url)).toEqual([path, "/api/v1/auth/refresh", path]);
    expect((fetched.mock.calls[2][1]?.body as FormData).get("files")).toBeInstanceOf(File);
  });
});
