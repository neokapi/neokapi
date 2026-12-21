import { describe, it, expect, vi } from "vite-plus/test";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ConvergenceRunContext, OlderPromptBanner } from "../components/ConvergenceRunContext";
import type { ConvergenceRun } from "../types/api";

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

function makeRun(overrides: Partial<ConvergenceRun> = {}): ConvergenceRun {
  return {
    id: "run-1",
    project_id: "proj-1",
    trigger: "push",
    state: "converged",
    passes: 1,
    locales: [
      { locale: "fr-FR", state: "shippable", units: 12, produced: 12, via_memory: 4, via_ai: 8 },
      { locale: "de-DE", state: "shippable", units: 8, produced: 8, via_memory: 0, via_ai: 8 },
    ],
    created_at: "2026-07-18T10:00:00Z",
    finished_at: "2026-07-18T10:01:00Z",
    ...overrides,
  };
}

// ---------------------------------------------------------------------------
// Awaiting-review completion element (governed review default-on)
// ---------------------------------------------------------------------------

describe("ConvergenceRunContext awaiting review", () => {
  it("shows the awaiting-review count with per-locale breakdown on a converged run", () => {
    render(<ConvergenceRunContext run={makeRun()} />);

    expect(screen.getByText("20 blocks awaiting review")).toBeInTheDocument();
    expect(screen.getByText(/fr-FR 12 · de-DE 8/)).toBeInTheDocument();
  });

  it("deep-links into the review surface via onOpenReviewSurface", async () => {
    const onOpenReviewSurface = vi.fn();
    const onOpenReview = vi.fn();
    render(
      <ConvergenceRunContext
        run={makeRun()}
        onOpenReview={onOpenReview}
        onOpenReviewSurface={onOpenReviewSurface}
      />,
    );

    await userEvent.click(screen.getByRole("button", { name: "Open review" }));
    expect(onOpenReviewSurface).toHaveBeenCalledTimes(1);
    expect(onOpenReview).not.toHaveBeenCalled();
  });

  it("falls back to onOpenReview when no surface callback is wired", async () => {
    const onOpenReview = vi.fn();
    render(<ConvergenceRunContext run={makeRun()} onOpenReview={onOpenReview} />);

    await userEvent.click(screen.getByRole("button", { name: "Open review" }));
    expect(onOpenReview).toHaveBeenCalledTimes(1);
  });

  it("uses the singular form for a single block", () => {
    const run = makeRun({
      locales: [{ locale: "fr-FR", state: "shippable", units: 1, produced: 1, via_ai: 1 }],
    });
    render(<ConvergenceRunContext run={run} />);

    expect(screen.getByText("1 block awaiting review")).toBeInTheDocument();
  });

  it("renders nothing extra when the run produced no translations", () => {
    const run = makeRun({
      locales: [{ locale: "fr-FR", state: "shippable", units: 0, produced: 0 }],
    });
    render(<ConvergenceRunContext run={run} />);

    expect(screen.queryByText(/awaiting review/)).not.toBeInTheDocument();
  });

  it("suppresses the element when the project opted out of review", () => {
    render(<ConvergenceRunContext run={makeRun()} reviewEnabled={false} />);

    expect(screen.queryByText(/awaiting review/)).not.toBeInTheDocument();
  });

  it("does not render the element while the run is still running", () => {
    render(<ConvergenceRunContext run={makeRun({ state: "running" })} />);

    expect(screen.queryByText(/awaiting review/)).not.toBeInTheDocument();
  });

  it("folds the count into the waiting-for-review banner instead of a second element", () => {
    render(<ConvergenceRunContext run={makeRun({ state: "parked" })} />);

    expect(screen.getByText("Waiting for review")).toBeInTheDocument();
    expect(
      screen.getByText(/20 blocks awaiting review \(fr-FR 12 · de-DE 8\)/),
    ).toBeInTheDocument();
    // No standalone converged-style element alongside the waiting-for-review banner.
    expect(screen.queryByText("20 blocks awaiting review")).not.toBeInTheDocument();
  });
});

// ---------------------------------------------------------------------------
// No-target-locales configuration hold (never a silent "Up to date")
// ---------------------------------------------------------------------------

describe("ConvergenceRunContext no target languages", () => {
  it("labels a no_target_locales hold with the configuration banner", () => {
    const run = makeRun({
      state: "parked",
      stall_reason: "no_target_locales",
      passes: 0,
      locales: [],
    });
    render(<ConvergenceRunContext run={run} />);

    expect(screen.getByText("No target languages configured")).toBeInTheDocument();
    expect(screen.getByText(/nothing to converge toward/)).toBeInTheDocument();
    // Not the generic waiting-for-review banner: the next action is configuration.
    expect(screen.queryByText("Waiting for review")).not.toBeInTheDocument();
  });
});

describe("ConvergenceRunContext AI outage", () => {
  it("says a run held on the AI service starts again on its own", () => {
    render(
      <ConvergenceRunContext
        run={makeRun({
          state: "parked",
          stall_reason: "ai_unavailable",
          error: "The AI service is unavailable on our side.",
        })}
      />,
    );

    expect(screen.getByText("Waiting for the AI service")).toBeInTheDocument();
    expect(
      screen.getByText(/starts again on its own when the service is back/),
    ).toBeInTheDocument();
    expect(screen.queryByText("Waiting for review")).not.toBeInTheDocument();
    expect(screen.queryByText("Run failed")).not.toBeInTheDocument();
    expect(screen.queryByText(/awaiting review/)).not.toBeInTheDocument();
  });
});

describe("ConvergenceRunContext held on the workspace's own AI provider", () => {
  it("says the provider's quota is used up and what releases the work", () => {
    render(
      <ConvergenceRunContext run={makeRun({ state: "parked", stall_reason: "provider_quota" })} />,
    );

    expect(screen.getByText("AI provider quota used up")).toBeInTheDocument();
    expect(screen.getByText(/AI provider settings change/)).toBeInTheDocument();
    expect(screen.queryByText("Waiting for review")).not.toBeInTheDocument();
  });

  it("says a refused key is checked in the workspace's AI settings", () => {
    render(
      <ConvergenceRunContext run={makeRun({ state: "parked", stall_reason: "needs_ai_key" })} />,
    );

    expect(screen.getByText("AI provider refused")).toBeInTheDocument();
    expect(screen.getByText(/Check its key and model/)).toBeInTheDocument();
  });
});

describe("ConvergenceRunContext preview with drafting off", () => {
  it("says the held work waits for main or for drafting to be turned on", () => {
    render(
      <ConvergenceRunContext run={makeRun({ state: "parked", stall_reason: "drafting_off" })} />,
    );

    expect(screen.getByText("Drafting is off")).toBeInTheDocument();
    expect(screen.getByText(/once the change reaches main/)).toBeInTheDocument();
    expect(screen.queryByText("Waiting for review")).not.toBeInTheDocument();
  });
});

describe("ConvergenceRunContext — needs a person", () => {
  const parked = () => makeRun({ state: "parked", stall_reason: "needs_person" });

  it("offers Try again to a member who may manage the project", async () => {
    const onTryAgain = vi.fn();
    render(<ConvergenceRunContext run={parked()} onTryAgain={onTryAgain} />);

    expect(screen.getByText("Needs a person")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(onTryAgain).toHaveBeenCalledTimes(1);
  });

  it("offers no action without the callback", () => {
    render(<ConvergenceRunContext run={parked()} />);

    expect(screen.getByText("Needs a person")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Try again" })).not.toBeInTheDocument();
  });

  it("disables Try again while a request is in flight", () => {
    render(<ConvergenceRunContext run={parked()} onTryAgain={vi.fn()} tryingAgain />);

    expect(screen.getByRole("button", { name: "Try again" })).toBeDisabled();
  });

  it("offers Recheck beside Try again", async () => {
    const onRecheck = vi.fn();
    render(<ConvergenceRunContext run={parked()} onTryAgain={vi.fn()} onRecheck={onRecheck} />);

    expect(screen.getByRole("button", { name: "Try again" })).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Recheck" }));
    expect(onRecheck).toHaveBeenCalledTimes(1);
  });
});

describe("ConvergenceRunContext — recheck", () => {
  const parked = () => makeRun({ state: "parked", stall_reason: "checks_failing" });

  it("offers Recheck beside Open review on a parked run", async () => {
    const onRecheck = vi.fn();
    render(<ConvergenceRunContext run={parked()} onOpenReview={vi.fn()} onRecheck={onRecheck} />);

    expect(screen.getByRole("button", { name: "Open review" })).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Recheck" }));
    expect(onRecheck).toHaveBeenCalledTimes(1);
  });

  it("offers no Recheck without the callback", () => {
    render(<ConvergenceRunContext run={parked()} onOpenReview={vi.fn()} />);

    expect(screen.queryByRole("button", { name: "Recheck" })).not.toBeInTheDocument();
  });

  it("disables Recheck while a request is in flight", () => {
    render(<ConvergenceRunContext run={parked()} onRecheck={vi.fn()} rechecking />);

    expect(screen.getByRole("button", { name: "Recheck" })).toBeDisabled();
  });
});

describe("OlderPromptBanner", () => {
  it("states the count and cost, and offers both decisions to a manager", async () => {
    const onRetranslate = vi.fn();
    const onKeep = vi.fn();
    render(
      <OlderPromptBanner count={3} credits={1200} onRetranslate={onRetranslate} onKeep={onKeep} />,
    );

    expect(screen.getByText("3 AI translations made with an older prompt")).toBeInTheDocument();
    expect(screen.getByText(/about 1,200 credits/)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Translate again" }));
    await userEvent.click(screen.getByRole("button", { name: "Keep" }));
    expect(onRetranslate).toHaveBeenCalledTimes(1);
    expect(onKeep).toHaveBeenCalledTimes(1);
  });

  it("offers no decision to a member who may not manage the project", () => {
    render(<OlderPromptBanner count={1} credits={10} />);

    expect(screen.getByText("1 AI translation made with an older prompt")).toBeInTheDocument();
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });

  it("renders nothing when every AI translation is current", () => {
    const { container } = render(<OlderPromptBanner count={0} credits={0} onKeep={vi.fn()} />);

    expect(container).toBeEmptyDOMElement();
  });
});
