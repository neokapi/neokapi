// The review card's reading: the source above the translation by default,
// either side alone on request, the translation in its own ink and face with
// its language beside it, and the choice remembered per person.
import type { DeckCard } from "@neokapi/bowrain-client";
import { act, fireEvent, render, renderHook, screen, waitFor } from "@testing-library/react-native";
import Storage from "expo-sqlite/kv-store";
import { useState } from "react";

import "../lib/i18n";
import { ReadingToggle } from "../components/ReadingToggle";
import { ReviewCard } from "../components/ReviewCard";
import { readingKey, resetReadings, useReading, type Reading } from "../lib/reading";

let mockUser: string | undefined = "u1";
jest.mock("../lib/auth", () => ({ useSignedInUserId: () => mockUser }));

const card: DeckCard = {
  key: "b1:nb",
  blockId: "b1",
  item: "app.json",
  locale: "nb",
  collectionId: "c1",
  source: [
    { text: "Hello, " },
    { ph: { id: "1", type: "var", data: "{name}", equiv: "", disp: "name" } },
  ],
  target: [
    { text: "Hei, " },
    { ph: { id: "1", type: "var", data: "{name}", equiv: "", disp: "name" } },
  ],
  targetRevision: "r1",
  group: "fast",
  notes: [],
  findingsCount: 0,
  failingFindingsCount: 0,
  ownWork: false,
};

function Harness() {
  const [reading, setReading] = useState<Reading>("both");
  return (
    <>
      <ReadingToggle value={reading} onChange={setReading} />
      <ReviewCard card={card} sourceLanguage="en" reading={reading} />
    </>
  );
}

beforeEach(() => {
  mockUser = "u1";
  resetReadings();
});

describe("the review card's reading", () => {
  it("shows the source above the translation, each with its language", async () => {
    await render(<Harness />);
    const source = screen.getByTestId("card-source");
    const target = screen.getByTestId("card-target");
    expect(source).toHaveTextContent(/Hello/);
    expect(target).toHaveTextContent(/Hei/);
    // Placeholders stay chips on both sides.
    expect(screen.getAllByTestId("run-chip")).toHaveLength(2);
    expect(screen.getByTestId("card-source-locale")).toHaveTextContent("en");
    expect(screen.getByTestId("card-target-locale")).toHaveTextContent("nb");
    // The source is muted; the translation reads in its own ink and serif.
    expect(source.props.className).toContain("text-muted-foreground");
    expect(target.props.className).toContain("text-translation");
    expect(target.props.style).toEqual({ fontFamily: expect.any(String) });
    expect(source.props.style).toBeUndefined();
  });

  it("shows one side alone when asked", async () => {
    await render(<Harness />);
    await fireEvent.press(screen.getByTestId("reading-translation"));
    expect(screen.queryByTestId("card-source")).toBeNull();
    expect(screen.getByTestId("card-target")).toBeTruthy();
    await fireEvent.press(screen.getByTestId("reading-source"));
    expect(screen.getByTestId("card-source")).toBeTruthy();
    expect(screen.queryByTestId("card-target")).toBeNull();
    expect(screen.getByTestId("reading-source").props.accessibilityState.selected).toBe(true);
  });
});

describe("the remembered reading", () => {
  it("falls back to the surface's default, and keeps each person's choice", async () => {
    const { result } = await renderHook(() => useReading("both"));
    expect(result.current[0]).toBe("both");
    await act(async () => result.current[1]("translation"));
    expect(result.current[0]).toBe("translation");
    await waitFor(async () => expect(await Storage.getItem(readingKey("u1"))).toBe("translation"));

    // Another person on the same device starts from the default.
    mockUser = "u2";
    const other = await renderHook(() => useReading("both"));
    expect(other.result.current[0]).toBe("both");
  });

  it("reads a stored choice back after a restart", async () => {
    await Storage.setItem(readingKey("u3"), "source");
    mockUser = "u3";
    const { result } = await renderHook(() => useReading("both"));
    await waitFor(() => expect(result.current[0]).toBe("source"));
  });
});
