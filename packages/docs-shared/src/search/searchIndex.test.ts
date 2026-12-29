import { afterEach, expect, it, vi } from "vite-plus/test";
import { searchIndex } from "./searchIndex";

afterEach(() => vi.unstubAllGlobals());

it("loads the list of pages once, and again only after it failed", async () => {
  const answers = [
    new Response("", { status: 503 }),
    new Response('[{"id":"en_1","title":"Review","href":"/docs/review"}]'),
  ];
  const load = vi.fn(async () => answers.shift());
  vi.stubGlobal("fetch", load);
  const index = searchIndex({ directory: "pagefind/1.0.0", language: "en" }, "/docs/");

  await expect(index.pages()).rejects.toThrow("503");
  const [first, second] = await Promise.all([index.pages(), index.pages()]);
  expect(first).toEqual([{ id: "en_1", title: "Review", href: "/docs/review" }]);
  expect(second).toBe(first);
  expect(load.mock.calls).toEqual([
    ["/docs/pagefind/1.0.0/pages.json", { cache: "no-cache" }],
    ["/docs/pagefind/1.0.0/pages.json", { cache: "no-cache" }],
  ]);
});
