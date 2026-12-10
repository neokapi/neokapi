// The deck's co-authorship filter: every card, the cards an agent
// co-authored, or those of them the reader directed. "All" sends no filter.
import type { CoAuthored } from "@neokapi/bowrain-client";
import { fireEvent, render, screen } from "@testing-library/react-native";
import { useState } from "react";

import "../lib/i18n";
import { CoAuthoredToggle } from "../components/CoAuthoredToggle";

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
