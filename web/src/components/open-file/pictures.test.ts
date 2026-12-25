import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import type { PictureResult } from "@neokapi/kapi-playground/runtime";
import { filePictures } from "./pictures";

const png: PictureResult = { ok: true, type: "image/png", data: new Uint8Array([137, 80]) };

let made: string[];
beforeEach(() => {
  made = [];
  vi.spyOn(URL, "createObjectURL").mockImplementation(() => {
    made.push(`blob:${made.length + 1}`);
    return made[made.length - 1];
  });
  vi.spyOn(URL, "revokeObjectURL").mockImplementation((url) => {
    made = made.filter((u) => u !== url);
  });
});
afterEach(() => vi.restoreAllMocks());

describe("the pictures of an opened file", () => {
  it("reads those asked for together with the file handed over once, each one once", async () => {
    let handed = 0;
    const read = vi.fn(() => Promise.resolve(png));
    const pictures = filePictures(async (use) => {
      handed += 1;
      await use(read);
    });
    const [a, b, again] = await Promise.all([
      pictures.load("f", "a"),
      pictures.load("f", "b"),
      pictures.load("f", "a"),
    ]);
    expect([a, b, again]).toEqual([{ url: "blob:1" }, { url: "blob:2" }, { url: "blob:1" }]);
    expect(handed).toBe(1);
    expect(read.mock.calls).toEqual([["a"], ["b"]]);
    expect(await pictures.load("f", "a")).toEqual({ url: "blob:1" });
    expect(read).toHaveBeenCalledTimes(2);
  });

  it("says why one is not shown", async () => {
    const pictures = filePictures((use) =>
      use((id) => {
        if (id === "broken") return Promise.reject(new Error("no answer"));
        return Promise.resolve({
          ok: false,
          error: "",
          ...(id === "none" ? {} : { code: id }),
        });
      }),
    );
    expect(await pictures.load("f", "unsupported")).toEqual({ withheld: "kind" });
    expect(await pictures.load("f", "budget_exceeded")).toEqual({ withheld: "size" });
    expect(await pictures.load("f", "none")).toEqual({ withheld: "failed" });
    expect(await pictures.load("f", "broken")).toEqual({ withheld: "failed" });
  });

  it("answers when the engine cannot start", async () => {
    const pictures = filePictures(() => Promise.reject(new Error("no engine")));
    expect(await pictures.load("f", "a")).toEqual({ withheld: "failed" });
  });

  it("lets go of the pictures when the file is closed, also of one still being read", async () => {
    let answer = (_: PictureResult) => {};
    const pictures = filePictures((use) =>
      use((id) => (id === "slow" ? new Promise((done) => (answer = done)) : Promise.resolve(png))),
    );
    await pictures.load("f", "a");
    expect(made).toEqual(["blob:1"]);
    const slow = pictures.load("f", "slow");
    await Promise.resolve();
    pictures.close();
    expect(made).toEqual([]);
    answer(png);
    expect(await slow).toEqual({ withheld: "failed" });
    expect(made).toEqual([]);
  });
});
