// The deck's co-authorship filter: every card, the cards an agent
// co-authored, or those of them the reader directed. "All" sends no filter.
import type { CoAuthored, DeckCard } from "@neokapi/bowrain-client";
import { fireEvent, render, screen } from "@testing-library/react-native";
import { useState } from "react";

import "../lib/i18n";
import { CoAuthoredToggle } from "../components/CoAuthoredToggle";
import { ReviewCard } from "../components/ReviewCard";

jest.mock("../lib/auth", () => ({ useSignedInUserId: () => "u1" }));

const card: DeckCard = {
  key: "b1:nb",
  blockId: "b1",
  item: "app.json",
  locale: "nb",
  collectionId: "c1",
  source: [{ text: "Hello" }],
  target: [{ text: "Hei" }],
  targetRevision: "r1",
  group: "fast",
  notes: [],
  findingsCount: 0,
  failingFindingsCount: 0,
  ownWork: false,
};

function Harness({ onChange }: { onChange: (v: CoAuthored | undefined) => void }) {
  const [value, setValue] = useState<CoAuthored | undefined>(undefined);
  return (
    <CoAuthoredToggle
      value={value}
      onChange={(next) => {
        setValue(next);
        onChange(next);
      }}
    />
  );
}

describe("CoAuthoredToggle", () => {
  it("offers all, co-authored and mine, and sends no filter for all", async () => {
    const seen: (CoAuthored | undefined)[] = [];
    await render(<Harness onChange={(v) => seen.push(v)} />);
    expect(screen.getByTestId("coauthored-all")).toHaveTextContent("All");
    expect(screen.getByTestId("coauthored-agent")).toHaveTextContent("Co-authored");
    expect(screen.getByTestId("coauthored-mine")).toHaveTextContent("Mine");
    expect(screen.getByTestId("coauthored-all").props.accessibilityState).toEqual({
      selected: true,
    });

    await fireEvent.press(screen.getByTestId("coauthored-mine"));
    expect(screen.getByTestId("coauthored-mine").props.accessibilityState).toEqual({
      selected: true,
    });
    await fireEvent.press(screen.getByTestId("coauthored-agent"));
    await fireEvent.press(screen.getByTestId("coauthored-all"));
    expect(seen).toEqual(["mine", "agent", undefined]);
  });
});

describe("ReviewCard authorship", () => {
  it("names the member as author and the agent as co-author", async () => {
    await render(
      <ReviewCard
        card={{ ...card, coAuthored: true, writtenBy: "Ada", coAuthor: "Claude" }}
        sourceLanguage="en"
        reading="both"
      />,
    );
    expect(screen.getByTestId("card-author")).toHaveTextContent(
      "Written by Ada · Co-authored by Claude",
    );
  });

  it("says an agent co-authored a translation whose origin names none", async () => {
    await render(
      <ReviewCard card={{ ...card, coAuthored: true }} sourceLanguage="en" reading="both" />,
    );
    expect(screen.getByTestId("card-author")).toHaveTextContent("Co-authored by an agent");
  });

  it("shows no author line on a person's translation", async () => {
    await render(<ReviewCard card={card} sourceLanguage="en" reading="both" />);
    expect(screen.queryByTestId("card-author")).toBeNull();
  });
});

describe("the co-authorship toggle with counts", () => {
  it("names how many cards each choice holds", async () => {
    await render(
      <CoAuthoredToggle value="mine" onChange={() => {}} counts={{ all: 4, agent: 2, mine: 1 }} />,
    );
    expect(screen.getByText("All (4)")).toBeTruthy();
    expect(screen.getByText("Co-authored (2)")).toBeTruthy();
    expect(screen.getByText("Mine (1)")).toBeTruthy();
  });
});
