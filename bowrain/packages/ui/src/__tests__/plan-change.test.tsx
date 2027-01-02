import { describe, it, expect, vi } from "vite-plus/test";
import { screen, waitFor, within } from "@testing-library/react";
import type { BillingActions } from "../components/billing/BillingView";
import {
  PERIOD_END,
  changePreview,
  invoices,
  paid,
  plans,
  pro,
  team,
  trialPreview,
  trialWithCard,
} from "../stories/billing/billingFixtures";
import { actionsWith, askToStart, paying, refusal, show } from "./billingPage";

const onPro = () => paying(paid({ plan: "pro" }));
const onTeam = () => paying(paid());

const dialog = () => screen.getByRole("dialog", { name: "Change plan" });
const facts = () => screen.findByTestId("plan-change-facts");
const status = () => screen.getByTestId("billing-status");

async function open(page = onPro(), actions = actionsWith()) {
  const shown = show(page, actions);
  await shown.user.click(screen.getByRole("button", { name: "Change plan" }));
  return shown;
}

/** Opens the dialog and asks for Team, which costs more than Pro. */
async function upgrade(actions = actionsWith()) {
  const shown = await open(onPro(), actions);
  await shown.user.click(screen.getByRole("radio", { name: "Team" }));
  await askToStart(shown.user);
  return {
    ...shown,
    confirm: () => shown.user.click(screen.getByRole("button", { name: /^Change and pay/ })),
  };
}

describe("the dialog that changes the plan", () => {
  it("has the plans that the owner can buy, with the present one marked", async () => {
    const { actions } = await open();
    const plansShown = within(dialog()).getAllByRole("radio");
    expect(plansShown.map((r) => r.closest("label")?.textContent)).toEqual([
      "ProYour plan$9 a month300K AI credits each month · 1 person",
      "Team$49 a month2M AI credits each month · Everyone included",
    ]);
    expect(plansShown[0]).toBeDisabled();
    expect(plansShown[1]).not.toBeChecked();
    expect(screen.queryByTestId("plan-change-facts")).toBeNull();
    expect(within(dialog()).getByRole("button", { name: "Change plan" })).toBeDisabled();
    expect(actions.preview).not.toHaveBeenCalled();
  });

  it("shows what a higher plan costs today, and changes by that preview", async () => {
    const { user, actions, confirm } = await upgrade();
    expect(actions.preview).toHaveBeenCalledExactlyOnceWith("team");
    const shown = await facts();
    expect(shown).toHaveTextContent("Due today$55.63incl. VAT");
    expect(shown).toHaveTextContent("Back for the rest of this month$5.62, already taken off");
    expect(shown).toHaveTextContent("Each month$49.00 plus VAT");
    expect(shown).toHaveTextContent("AI credits each month2M");
    expect(shown).toHaveTextContent("StartsToday");
    expect(shown).toHaveTextContent("4242");
    // Nothing is sold without the request for an immediate start.
    await user.click(screen.getByRole("checkbox", { name: /^Start right away/ }));
    expect(screen.getByRole("button", { name: "Change and pay $55.63" })).toBeDisabled();
    await askToStart(user);
    await confirm();
    expect(actions.change).toHaveBeenCalledExactlyOnceWith(await changePreview("team"), true);
    await waitFor(() => expect(status()).toHaveTextContent("Paid. You are on Team"));
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("shows when a lower plan starts, with nothing due", async () => {
    const { user, actions } = await open(onTeam());
    await user.click(screen.getByRole("radio", { name: "Pro" }));
    const shown = await facts();
    expect(shown).toHaveTextContent("Due today$0.00Each month$9.00 plus VAT");
    expect(shown).toHaveTextContent("StartsFebruary 1, 2027");
    expect(shown).not.toHaveTextContent("Back for");
    expect(shown).not.toHaveTextContent("4242");
    expect(screen.queryByRole("checkbox")).toBeNull();
    await user.click(screen.getByRole("button", { name: "Change on February 1, 2027" }));
    expect(actions.change).toHaveBeenCalledExactlyOnceWith(await changePreview("pro"), false);
    await waitFor(() =>
      expect(status()).toHaveTextContent("Your plan changes to Pro on February 1, 2027"),
    );
  });

  it("changes a trial at once and for nothing", async () => {
    const actions = actionsWith({ preview: vi.fn(trialPreview) });
    const { user } = await open(trialWithCard(), actions);
    await user.click(screen.getByRole("radio", { name: "Pro" }));
    const shown = await facts();
    expect(shown).toHaveTextContent("Due today$0.00");
    expect(shown).toHaveTextContent("StartsTodayFirst paymentJanuary 24, 2027");
    expect(screen.queryByRole("checkbox")).toBeNull();
    await user.click(screen.getByRole("button", { name: "Change to Pro" }));
    expect(actions.change).toHaveBeenCalledExactlyOnceWith(await trialPreview("pro"), false);
    await waitFor(() => expect(status()).toHaveTextContent("You are on Pro"));
  });

  it("reads the price again when it failed", async () => {
    const preview = vi
      .fn<BillingActions["preview"]>()
      .mockRejectedValueOnce(new Error("Bad gateway"))
      .mockImplementationOnce(changePreview);
    const { user } = await open(onPro(), actionsWith({ preview }));
    await user.click(screen.getByRole("radio", { name: "Team" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("The price could not be read");
    await user.click(screen.getByRole("button", { name: "Try again" }));
    expect(await facts()).toHaveTextContent("Due today$55.63");
  });

  it("shows the present price of the plan that was chosen last", async () => {
    const answers: Record<string, () => void> = {};
    const studio = { ...team, id: "studio", name: "Studio" };
    const preview = vi.fn(async (plan: string) => {
      await new Promise<void>((resolve) => (answers[plan] = resolve));
      return { ...(await changePreview(plan)), dueNow: plan === "studio" ? 2000 : 4000 };
    });
    const { user } = await open(
      { ...onPro(), plans: { ...plans, plans: [pro, studio, team] } } as ReturnType<typeof onPro>,
      actionsWith({ preview }),
    );
    await user.click(screen.getByRole("radio", { name: "Studio" }));
    await user.click(screen.getByRole("radio", { name: "Team" }));
    answers.team();
    expect(await facts()).toHaveTextContent("Due today$40.00");
    answers.studio();
    await new Promise((resolve) => setTimeout(resolve));
    expect(await facts()).toHaveTextContent("Due today$40.00");
  });

  it("asks for the request again after another choice", async () => {
    const studio = { ...team, id: "studio", name: "Studio" };
    const { user } = await open({
      ...onPro(),
      plans: { ...plans, plans: [pro, studio, team] },
    } as ReturnType<typeof onPro>);
    await user.click(screen.getByRole("radio", { name: "Studio" }));
    await askToStart(user);
    await user.click(screen.getByRole("radio", { name: "Team" }));
    expect(await screen.findByRole("checkbox", { name: /^Start right away/ })).not.toBeChecked();
  });

  it("shows the new amount when the confirmed one is outdated, and needs a new confirmation", async () => {
    const change = vi
      .fn<BillingActions["change"]>()
      .mockRejectedValueOnce(
        refusal(409, { error: "preview_outdated", message: "The amount has changed." }),
      )
      .mockResolvedValueOnce({ status: "done" });
    const preview = vi
      .fn<BillingActions["preview"]>()
      .mockImplementationOnce(changePreview)
      .mockImplementationOnce(async (plan) => ({ ...(await changePreview(plan)), dueNow: 5600 }));
    const { user, confirm } = await upgrade(actionsWith({ change, preview }));
    await confirm();
    expect(await screen.findByText("The amount has changed. Look at it again.")).toBeVisible();
    expect(await facts()).toHaveTextContent("Due today$56.00");
    expect(change).toHaveBeenCalledOnce();
    await user.click(screen.getByRole("button", { name: "Change and pay $56.00" }));
    expect(change).toHaveBeenLastCalledWith(expect.objectContaining({ dueNow: 5600 }), true);
    await waitFor(() => expect(status()).toHaveTextContent("Paid. You are on Team"));
  });

  it("is out of the way while the bank asks for a confirmation", async () => {
    let confirmed = () => {};
    const confirmWithBank = vi.fn(() => new Promise<void>((resolve) => (confirmed = resolve)));
    const { actions, confirm } = await upgrade(
      actionsWith({
        change: vi.fn(async () => ({ status: "confirm" as const, clientSecret: "pi_1_secret" })),
        confirmWithBank,
      }),
    );
    await confirm();
    await waitFor(() => expect(confirmWithBank).toHaveBeenCalledExactlyOnceWith("pi_1_secret"));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(status()).toBeEmptyDOMElement();
    confirmed();
    await waitFor(() => expect(status()).toHaveTextContent("Paid. You are on Team"));
    expect(actions.refresh).toHaveBeenCalledWith({ settled: true });
  });

  it("shows on the page that the bank refused the confirmation", async () => {
    const { confirm } = await upgrade(
      actionsWith({
        change: vi.fn(async () => ({ status: "confirm" as const, clientSecret: "pi_1_secret" })),
        confirmWithBank: vi.fn(async () => {
          throw new Error("We could not authenticate your payment method");
        }),
      }),
    );
    await confirm();
    await waitFor(() => expect(status()).toHaveTextContent("The payment did not go through"));
    expect(status()).toHaveTextContent("We could not authenticate your payment method");
    expect(status()).not.toHaveTextContent("You are on Team");
  });

  it("is not complete while the payment is on its way", async () => {
    const { confirm } = await upgrade(
      actionsWith({
        change: vi.fn(async () => ({ status: "processing" as const })),
        refresh: vi.fn(async () => false),
      }),
    );
    await confirm();
    await waitFor(() => expect(status()).toHaveTextContent("The payment is not complete yet"));
  });

  it("stays open for a declined card, and leads to another one", async () => {
    const { user, actions, confirm } = await upgrade(
      actionsWith({
        change: vi.fn(async () => {
          throw refusal(402, {
            error: "card_declined",
            message: "Your card has insufficient funds.",
          });
        }),
      }),
    );
    await confirm();
    const alert = await within(dialog()).findByRole("alert");
    expect(alert).toHaveTextContent("The plan did not change");
    expect(alert).toHaveTextContent("Your card has insufficient funds.");
    expect(actions.refresh).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Use another card" }));
    expect(await screen.findByRole("dialog", { name: "New card" })).toBeVisible();
    expect(screen.queryByRole("dialog", { name: "Change plan" })).toBeNull();
  });

  it("shows that the workspace has more members than the plan is for", async () => {
    const sentence = "Pro is for one person, and this workspace has 3 members.";
    const { user, actions } = await open(
      onTeam(),
      actionsWith({
        preview: vi.fn(async () => {
          throw refusal(409, {
            error: sentence,
            message: sentence,
            code: "member_limit",
            plan: "Pro",
            max_members: 1,
            members: 3,
            choosing: true,
          });
        }),
      }),
    );
    await user.click(screen.getByRole("radio", { name: "Pro" }));
    const alert = await within(dialog()).findByRole("alert");
    expect(alert).toHaveTextContent("Pro is for one person");
    expect(alert).toHaveTextContent("This workspace has 3 members. Remove members first.");
    expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
    expect(within(dialog()).getByRole("button", { name: "Change plan" })).toBeDisabled();
    await user.click(screen.getByRole("button", { name: "Open People" }));
    expect(actions.openPeople).toHaveBeenCalledOnce();
  });
});

describe("a change that has not started", () => {
  it("shows a planned one with its day, and can be undone", async () => {
    const { user, actions } = show({
      ...paying(paid({ scheduled: { plan: "pro", at: PERIOD_END, amount: 900, currency: "usd" } })),
      invoices,
    });
    expect(screen.getByText("Changes to Pro on February 1, 2027")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Change plan" })).toBeNull();
    await user.click(screen.getByRole("button", { name: "Keep Team" }));
    await waitFor(() => expect(actions.keep).toHaveBeenCalledOnce());
    await waitFor(() => expect(status()).toHaveTextContent("Your plan stays as it is"));
  });

  const waiting = (confirm: boolean) =>
    paying(
      paid({
        plan: "pro",
        waiting: { plan: "team", due: 5563, confirm, expiresAt: "2027-01-17T08:00:00Z" },
      }),
    );

  it("shows what a waiting one costs and until when, and pays it", async () => {
    const { user, actions } = show(waiting(false));
    const row = screen.getByText("Change to Team").nextElementSibling;
    expect(row).toHaveTextContent(/^\$55\.63 to pay until January 17, 2027 at /);
    expect(screen.queryByTestId("payment-failed")).toBeNull();
    expect(screen.queryByRole("button", { name: "Change plan" })).toBeNull();
    await user.click(screen.getByRole("button", { name: "Pay $55.63" }));
    expect(actions.pay).toHaveBeenCalledOnce();
    await waitFor(() => expect(status()).toHaveTextContent("Paid. You are on Team"));
  });

  it("opens the confirmation of the bank for one that waits for it, or keeps the plan", async () => {
    const actions = actionsWith({
      pay: vi.fn(async () => ({ status: "confirm" as const, clientSecret: "pi_2_secret" })),
    });
    const { user } = show(waiting(true), actions);
    await user.click(screen.getByRole("button", { name: "Confirm payment" }));
    await waitFor(() => expect(actions.confirmWithBank).toHaveBeenCalledWith("pi_2_secret"));
    await waitFor(() => expect(status()).toHaveTextContent("Paid. You are on Team"));
    await user.click(screen.getByRole("button", { name: "Keep Pro" }));
    await waitFor(() => expect(actions.keep).toHaveBeenCalledOnce());
  });
});

describe("who can change to another plan", () => {
  const change = () => screen.queryByRole("button", { name: "Change plan" });

  it.each([
    ["a cancelled plan", paying(paid({ cancelAt: PERIOD_END, nextPayment: undefined }))],
    ["an open invoice", paying(paid({ status: "past_due", openInvoice: { amount: 6125 } }))],
    ["a plan that is not for sale", paying(paid({ plan: "enterprise" }))],
    ["one plan for sale", { ...onTeam(), plans: { ...plans, plans: [team] } }],
    ["a member", { ...onTeam(), account: undefined, mode: "member" as const }],
    ["the desktop app", { ...onTeam(), mode: "browser" as const }],
  ])("nobody with %s", (_, page) => {
    show(page);
    expect(change()).toBeNull();
  });

  it("an owner who pays for a plan, beside its cancellation", () => {
    show(onTeam());
    expect(change()?.previousElementSibling).toHaveTextContent("Cancel plan");
  });
});
