import { describe, it, expect, vi } from "vite-plus/test";
import { fireEvent, render, screen } from "@testing-library/react";
import { DriftAlert } from "../voice/DriftAlert";
import type { DriftResult } from "../voice/types";

describe("DriftAlert", () => {
  it("renders a warning when drifted", () => {
    const drift: DriftResult = {
      drifted: true,
      recent_avg: 71.2,
      baseline_avg: 95,
      drop: 23.8,
      recent_days: 7,
      recent_count: 30,
      reason: "recent average dropped from baseline",
    };
    render(<DriftAlert drift={drift} />);
    expect(screen.getByRole("alert")).toBeInTheDocument();
    expect(screen.getByText(/drifting/i)).toBeInTheDocument();
  });

  it("renders nothing when stable by default", () => {
    const drift: DriftResult = {
      drifted: false,
      recent_avg: 92,
      baseline_avg: 91,
      drop: -1,
      recent_days: 7,
      recent_count: 30,
    };
    const { container } = render(<DriftAlert drift={drift} />);
    expect(container).toBeEmptyDOMElement();
  });

  it("can show a stable confirmation", () => {
    const drift: DriftResult = {
      drifted: false,
      recent_avg: 92,
      baseline_avg: 91,
      drop: -1,
      recent_days: 7,
      recent_count: 30,
    };
    render(<DriftAlert drift={drift} showStable />);
    expect(screen.getByText(/stable/i)).toBeInTheDocument();
  });
});
