import { describe, expect, it } from "vite-plus/test";
import { feedCoordinates, feedSearch } from "./feed-address";

describe("what narrows the feed", () => {
  it("is a period and the places in it", () => {
    const search = feedSearch({
      since: "2026-12-01T00:00:00Z",
      until: "2026-12-08T00:00:00Z",
      at: ["brand:northsea", "channel:web:shop"],
      project: "p1",
    });
    expect(search).toEqual({
      since: "2026-12-01T00:00:00Z",
      until: "2026-12-08T00:00:00Z",
      at: ["brand:northsea", "channel:web:shop"],
    });
    expect(feedCoordinates(search)).toEqual({ brand: "northsea", channel: "web:shop" });
  });

  it("reads one place, which an address writes without a list", () => {
    expect(feedSearch({ at: "brand:northsea" })).toEqual({ at: ["brand:northsea"] });
  });

  it("leaves out what is no period and no place", () => {
    expect(feedSearch({ since: "", until: 7, at: ["", "brand:", ":x", 3] })).toEqual({});
  });
});
