// Controls in a column beside a page. The column can be narrower than a phone,
// and it ends in the middle of the window.
import { mapFromServer } from "@neokapi/bowrain-client";
import { render, screen } from "@testing-library/react-native";

import { ActionBar, buttonGap } from "../components/ActionBar";
import { ProjectMap } from "../components/explore/ProjectMap";
import { ListPane, Pane } from "../components/Pane";
import { deckColumn } from "../lib/wide";
import { withTestProviders } from "./testProviders";
import { IPAD, PHONE, resizeTo } from "./window";

jest.mock("expo-router", () => ({
  ...jest.requireActual("./routerMock").expoRouter,
  useGlobalSearchParams: () => ({}),
}));

const mockMap = mapFromServer({ by: "point", blocks: 0, tiles: [], unavailable: [], notes: [] });
jest.mock("../lib/auth", () => ({
  useAuth: () => {
    const client = {
      contextMap: async () => mockMap,
      with: () => client,
    };
    return { client };
  },
}));

/** The five buttons of the deck and the padding on both sides, in points. */
const BUTTONS = 300;
const PADDING = 32;

describe("the buttons of the deck", () => {
  it("fit in every column the deck has beside a document", () => {
    for (let window = 700; window <= 1400; window += 10) {
      const column = deckColumn(window);
      expect(PADDING + BUTTONS + 4 * buttonGap(column)).toBeLessThanOrEqual(column);
    }
  });

  it("fit on a phone, with more space where there is room", () => {
    expect(buttonGap(PHONE.width)).toBe(14);
    expect(buttonGap(430)).toBe(16);
  });

  it("measure the column and not the window", async () => {
    await resizeTo(IPAD);
    const bar = (
      <ActionBar onAction={() => undefined} onUndo={() => undefined} canUndo canApprove />
    );
    await render(withTestProviders(<Pane width={375}>{bar}</Pane>));
    expect(screen.getByTestId("action-bar")).toHaveStyle({ gap: buttonGap(375) });
  });
});

describe("the lenses of the map", () => {
  const map = <ProjectMap recent={{ ws: "ws", project: "p", name: "Compass" }} />;

  it("wrap in the list beside a page, so every one is in view", async () => {
    await render(
      withTestProviders(
        <ListPane width={380} hasPage={false} setPart={() => undefined}>
          {map}
        </ListPane>,
      ),
    );
    expect(screen.getByTestId("explore-lenses").props.className).toContain("flex-wrap");
  });

  it("scroll past the edge of a phone", async () => {
    await render(withTestProviders(map));
    expect(screen.getByTestId("explore-lenses").props.horizontal).toBe(true);
  });
});
