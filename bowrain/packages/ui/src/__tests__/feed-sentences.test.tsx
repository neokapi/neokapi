import { describe, expect, it } from "vite-plus/test";
import { render } from "@testing-library/react";
import type { FeedEntry } from "@neokapi/bowrain-client";

import { entrySentence } from "../project-feed/labels";

function entry(over: Partial<FeedEntry>): FeedEntry {
  return {
    id: "a1",
    kind: "push",
    at: "2026-11-14T09:10:00Z",
    actor: { id: "u1", kind: "person", name: "Ada" },
    counts: {},
    link: { screen: "stream" },
    ...over,
  };
}

describe("feed sentences", () => {
  it("draws the actor node inside the sentence", () => {
    const { container } = render(
      <p>{entrySentence(entry({ counts: { blocks: 40 }, stream: "main" }), "en", <b>Ada</b>)}</p>,
    );
    expect(container.innerHTML).toBe("<p><b>Ada</b> pushed 40 blocks to main</p>");
  });

  it("draws a server-sent name as text, never as the actor's token", () => {
    const { container } = render(
      <p>
        {entrySentence(
          entry({ kind: "change_set", state: "merged", name: "{actor}" }),
          "en",
          <b>Ada</b>,
        )}
      </p>,
    );
    expect(container.innerHTML).toBe("<p><b>Ada</b> merged {actor}</p>");
    expect(container.querySelectorAll("b")).toHaveLength(1);
  });

  it("is a string when no actor node is given, for a label", () => {
    expect(
      entrySentence(
        entry({ kind: "review_summary", locales: ["nb"], counts: { rejected: 2 } }),
        "en",
      ),
    ).toBe("Ada rejected 2 translations in Norwegian Bokmål");
  });
});
