import { render, screen, within } from "./testUtils";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi } from "vite-plus/test";
import { ConvergeRunView } from "../components/ConvergeRunView";
import type { RunEvent } from "../context/JobFeedContext";
import type { ConvergeEvent } from "../types/api";

/** Wrap a typed convergence event as the RunEvent the job feed stores. */
function ce(event: ConvergeEvent): RunEvent {
  return { type: "converge_event", flow_id: "up", converge_event: event };
}

/** A live typed stream: two locales, one done, one mid-flight, pass settled. */
const liveEvents: RunEvent[] = [
  { type: "state", flow_id: "up", message: "running" },
  ce({ type: "pass_start", pass: 1, max_passes: 6, pending: ["fr-FR", "de-DE"] }),
  ce({ type: "locale_start", pass: 1, locale: "fr-FR", units: 20 }),
  ce({
    type: "locale_done",
    pass: 1,
    locale: "fr-FR",
    units: 20,
    done: 20,
    via_memory: 12,
    via_ai: 8,
  }),
  ce({ type: "locale_start", pass: 1, locale: "de-DE", units: 20 }),
  ce({ type: "unit_progress", pass: 1, locale: "de-DE", done: 9, via_memory: 4, via_ai: 5 }),
  ce({
    type: "pass_done",
    pass: 1,
    produced: 29,
    produced_delta: 29,
    failing_checks: 2,
    failing_by_locale: { "fr-FR": 2 },
    pending: ["de-DE"],
  }),
];

const completeEvent: RunEvent = {
  type: "complete",
  flow_id: "up",
  converge_result: {
    flow: "up",
    passes: 2,
    converged: false,
    locales: [
      { locale: "fr-FR", shippable: true },
      { locale: "de-DE", shippable: false, parked: true },
    ],
    parked_scopes: [{ locale: "de-DE", collection: "docs" }],
  },
};

describe("ConvergeRunView: one row per language", () => {
  const row = (locale: string) =>
    within(document.querySelector<HTMLElement>(`[data-locale="${locale}"]`)!);

  it("says how far each language is and where its translations came from", () => {
    render(<ConvergeRunView events={liveEvents} running />);
    expect(row("fr-FR").getByText("20 of 20 drafted")).toBeInTheDocument();
    expect(row("fr-FR").getByText("8 with AI, 12 recycled")).toBeInTheDocument();
    expect(row("de-DE").getByText("9 of 20 drafted")).toBeInTheDocument();
    // Raw flow logs are not rendered: the view speaks of languages.
    expect(screen.queryByText("running")).not.toBeInTheDocument();
  });

  it("opens Checks from the texts that fail one", async () => {
    const onOpenChecks = vi.fn();
    render(<ConvergeRunView events={liveEvents} onOpenChecks={onOpenChecks} />);
    await userEvent.click(row("fr-FR").getByRole("button", { name: "2 fail a check" }));
    expect(onOpenChecks).toHaveBeenCalledTimes(1);
  });

  it("says that it looks for work before the first pass arrives", () => {
    render(
      <ConvergeRunView events={[{ type: "state", flow_id: "up", message: "running" }]} running />,
    );
    expect(screen.getByText("Looking for what there is to draft…")).toBeInTheDocument();
  });

  it("deep-links a scope waiting for review to the Review page filtered to it", async () => {
    const onOpenReview = vi.fn();
    render(<ConvergeRunView events={[...liveEvents, completeEvent]} onOpenReview={onOpenReview} />);
    expect(screen.getByText("Waiting for review by a person")).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Review de-DE · docs" }));
    expect(onOpenReview).toHaveBeenCalledWith({ collection: "docs", locale: "de-DE" });
  });

  it("renders the converged outcome with materialized count", () => {
    const converged: RunEvent = {
      type: "complete",
      flow_id: "up",
      converge_result: {
        flow: "up",
        passes: 1,
        converged: true,
        locales: [{ locale: "fr-FR", shippable: true }],
        materialized_files: 4,
      },
    };
    render(<ConvergeRunView events={[...liveEvents, converged]} />);
    expect(screen.getByText("Up to date. Every language can ship.")).toBeInTheDocument();
    expect(screen.getByText("4 translated files written")).toBeInTheDocument();
  });

  it("renders the cancelled affordance", () => {
    render(<ConvergeRunView events={liveEvents} canceled />);
    expect(screen.getByText(/Cancelled\. What was drafted so far is kept/)).toBeInTheDocument();
  });
});
