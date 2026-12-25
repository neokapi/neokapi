import { DECISION_REASONS, PERSON_REASONS } from "@neokapi/contract-types";
import { render, screen } from "@testing-library/react-native";

import { DecisionRow } from "../components/DecisionRow";
import { reasonLabel } from "../lib/labels";

describe("reasons", () => {
  it("has a phrase for every reason code a decision may carry", () => {
    for (const code of DECISION_REASONS) {
      expect(reasonLabel(code)).toBeTruthy();
      expect(reasonLabel(code)).not.toBe(code);
    }
  });

  it("offers every reason a person may give", () => {
    for (const code of PERSON_REASONS) expect(DECISION_REASONS).toContain(code);
  });

  it("shows a past decision's reasons as phrases, beside its note", async () => {
    await render(
      <DecisionRow
        testID="row"
        kind="reject"
        status="Sent"
        target={[{ text: "Mål" }]}
        source={[{ text: "Source" }]}
        onOpen={() => {}}
        reasons={["meaning", "tone"]}
        note="Says the opposite."
        canUndo={false}
        onUndo={() => {}}
      />,
    );
    expect(screen.getByText("Meaning")).toBeTruthy();
    expect(screen.getByText("Tone")).toBeTruthy();
    expect(screen.queryByText("meaning")).toBeNull();
    expect(screen.getByTestId("row-note").props.children).toBe("Says the opposite.");
  });
});
