import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vite-plus/test";
import { TrialOffer, hasTrialOffer } from "../components/billing/TrialOffer";
import { plans, team, unsold } from "../stories/billing/billingFixtures";

describe("the offer of a trial", () => {
  it("has the days, the first payment with its day and price, and the way to a workspace of others", async () => {
    const onStart = vi.fn();
    const onOtherPlan = vi.fn();
    render(
      <TrialOffer
        plans={plans}
        suggested="team"
        onStart={onStart}
        onOtherPlan={onOtherPlan}
        now={new Date("2027-01-10T09:00:00Z")}
      />,
    );
    const offer = screen.getByTestId("trial-offer");
    expect(offer).toHaveTextContent("Today$0 14 days of Team, with 200K AI credits");
    expect(offer).toHaveTextContent(
      "From January 24, 2027$49 a month plus VAT · Everyone included",
    );
    expect(offer).toHaveTextContent(
      "Cancel before January 24, 2027, and you pay nothing. The trial credits need a card, and each card gives them once.",
    );
    expect(offer).toHaveTextContent("Were you invited to a workspace?");
    await userEvent.click(screen.getByRole("button", { name: "Start your trial" }));
    expect(onStart).toHaveBeenCalledExactlyOnceWith("team");
    await userEvent.click(screen.getByRole("button", { name: "Choose another plan" }));
    expect(onOtherPlan).toHaveBeenCalledOnce();
  });

  it("has no way to another plan when there is none", () => {
    render(
      <TrialOffer plans={{ ...plans, plans: [team] }} onStart={vi.fn()} onOtherPlan={vi.fn()} />,
    );
    expect(screen.getByTestId("trial-offer")).toHaveTextContent("14 days of Team");
    expect(screen.queryByRole("button", { name: "Choose another plan" })).toBeNull();
  });

  it("is not there on a server that sells nothing", () => {
    expect(hasTrialOffer(plans)).toBe(true);
    expect(hasTrialOffer(unsold)).toBe(false);
    expect(hasTrialOffer({ ...plans, trial: undefined })).toBe(false);
  });
});
