import type { FeedEntry } from "@neokapi/bowrain-client";
import { render, screen } from "@testing-library/react-native";

import { Preview } from "../components/feed/Preview";
import { withTestProviders } from "./testProviders";

function run(stall_reason?: string): FeedEntry {
  return {
    id: "r1",
    kind: "convergence_activity",
    at: "2026-12-20T09:10:00Z",
    actor: { id: "", kind: "tool", name: "convergence" },
    state: "parked",
    stall_reason,
    counts: { produced: 3 },
    locales: ["fr"],
    standing: [{ locale: "fr", state: "parked", units: 4, produced: 3 }],
    link: { screen: "stream" },
  };
}

describe("run preview standing", () => {
  it("words a parked language from what its run waits on", async () => {
    const cases: [string | undefined, string][] = [
      [undefined, "3 translations · Ready for review"],
      ["needs_person", "3 translations · Needs a person"],
      ["ai_unavailable", "3 translations · Stopped"],
    ];
    for (const [reason, want] of cases) {
      const view = await render(withTestProviders(<Preview entry={run(reason)} />));
      expect(screen.getByText(want)).toBeTruthy();
      await view.unmount();
    }
  });
});

describe("the words of a context change", () => {
  it("strikes out a word to avoid, and no term or voice that was saved", async () => {
    const samples = [
      { kind: "term_rule", term: "utilize", replacement: "use" },
      { kind: "term", term: "invoice" },
      { kind: "voice_profile", term: "Plain English" },
    ];
    const entry: FeedEntry = { ...run(), kind: "context_change", counts: { term: 3 }, samples };
    await render(withTestProviders(<Preview entry={entry} />));
    const struck = (words: string) =>
      String(screen.getByText(words).props.className).includes("line-through");
    expect(["utilize", "use", "invoice", "Plain English"].map(struck)).toEqual([
      true,
      false,
      false,
      false,
    ]);
  });
});
