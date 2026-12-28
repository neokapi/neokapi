import type { FeedEntry } from "@neokapi/bowrain-client";
import { fireEvent, render, screen, within } from "@testing-library/react-native";

import { FeedCardItem } from "../components/feed/FeedCard";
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

describe("a card about several changes", () => {
  it("offers the earlier changes, which its terms already include", async () => {
    const added = (id: string, term: string): FeedEntry => ({
      ...run(),
      id,
      kind: "context_change",
      actor: { id: "u2", kind: "person", name: "Maria" },
      counts: { term: 1, add: 1 },
      samples: [{ kind: "term", operation: "add", term }],
    });
    const entries = [added("e1", "berth"), added("e2", "draught"), added("e3", "tide")];
    await render(
      withTestProviders(
        <FeedCardItem
          card={{ key: "e1", entries }}
          onOpen={() => undefined}
          onOpenLanguage={() => undefined}
        />,
      ),
    );
    for (const term of ["berth", "draught", "tide"]) expect(screen.getByText(term)).toBeTruthy();
    expect(screen.queryByText(/more/)).toBeNull();
    await fireEvent.press(screen.getByText("2 earlier"));
    expect(screen.getByText("Show less")).toBeTruthy();
  });
});

describe("the preview of a context change", () => {
  it("has its terms next to each other, and a note on a line of its own", async () => {
    const samples = [
      { kind: "term", term: "berth" },
      { kind: "note", text: "Write to the harbour master." },
      { kind: "term", term: "draught" },
    ];
    const entry: FeedEntry = { ...run(), kind: "context_change", counts: { term: 2 }, samples };
    await render(withTestProviders(<Preview entry={entry} />));
    const row = screen.getByTestId("context-samples");
    expect(row.props.className).toContain("flex-wrap");
    expect(within(row).getByText("berth")).toBeTruthy();
    expect(within(row).getByText("draught")).toBeTruthy();
    expect(within(row).queryByText("Write to the harbour master.")).toBeNull();
    expect(screen.getByText("Write to the harbour master.")).toBeTruthy();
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
