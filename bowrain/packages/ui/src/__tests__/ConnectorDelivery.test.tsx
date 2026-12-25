import { describe, it, expect } from "vite-plus/test";
import { render, screen } from "@testing-library/react";
import { ConnectorDelivery, type DeliveryConnectorStatus } from "../components/ConnectorDelivery";
import type { ConnectorLastDelivery } from "../types/api";

const show = (over: Partial<DeliveryConnectorStatus>) =>
  render(<ConnectorDelivery connector={{ id: "c", name: "docs-repo", ...over }} />);

describe("ConnectorDelivery", () => {
  it("says when a connector synced last", () => {
    show({ lastSync: "2026-07-17T09:12:00Z" });
    expect(screen.getByText("docs-repo")).toBeInTheDocument();
    expect(screen.getByText(/^Synced$/)).toBeInTheDocument();
  });

  it.each(["", "0001-01-01T00:00:00Z"])("says that one never synced (%j)", (lastSync) => {
    show({ lastSync });
    expect(screen.getByText("Never synced")).toBeInTheDocument();
  });

  it("says why the last sync failed", () => {
    show({ lastError: "push failed: remote rejected ref" });
    expect(screen.getByText("push failed: remote rejected ref")).toBeInTheDocument();
  });

  const at = "2026-07-17T09:12:00Z";
  it.each<[string, ConnectorLastDelivery, string]>([
    [
      "delivered",
      { at, outcome: "updated", files: 12, leftOut: 4, leftOutPaths: ["a.fr.md", "b.fr.md"] },
      "12 files delivered4 files left out:a.fr.md, b.fr.md",
    ],
    [
      "unchanged",
      { at, outcome: "unchanged", files: 0, leftOut: 1, leftOutPaths: ["fr.json"] },
      "Nothing new to deliver1 file left out:fr.json",
    ],
    [
      "failed",
      { at, outcome: "failed", files: 0, leftOut: 0, leftOutPaths: [] },
      "The last delivery failed",
    ],
  ])("says how the last delivery went: %s", (_, lastDelivery, said) => {
    show({ lastDelivery });
    expect(screen.getByTestId("last-delivery")).toHaveTextContent(said, {
      normalizeWhitespace: false,
    });
  });
});
