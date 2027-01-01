import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vite-plus/test";
import { TrialOffer, hasTrialOffer } from "../components/billing/TrialOffer";
import { plans, unsold } from "../stories/billing/billingFixtures";

describe("the offer of a trial", () => {
  it("has the days, the first payment with its day and price, and the way to a workspace of others", async () => {
    const onStart = vi.fn();
    render(<TrialOffer plans={plans} onStart={onStart} now={new Date("2027-01-10T09:00:00Z")} />);
    const offer = screen.getByTestId("trial-offer");
    expect(offer).toHaveTextContent("Today$0 14 days of Team, with 200K AI credits");
    expect(offer).toHaveTextContent(
      "From January 24, 2027$49 a month for the whole workspace, plus VAT where it applies",
    );
    expect(offer).toHaveTextContent(
      "Cancel before January 24, 2027, and you pay nothing. The trial credits need a card, and each card gives them once.",
    );
    expect(offer).toHaveTextContent("Were you invited to a workspace?");
    await userEvent.click(screen.getByRole("button", { name: "Start your trial" }));
    expect(onStart).toHaveBeenCalledOnce();
  });

  it("is not there on a server that sells nothing", () => {
    expect(hasTrialOffer(plans)).toBe(true);
    expect(hasTrialOffer(unsold)).toBe(false);
    expect(hasTrialOffer({ ...plans, trial: undefined })).toBe(false);
  });
});
