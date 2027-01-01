import { describe, it, expect, vi } from "vite-plus/test";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { PaymentOutcome, WithdrawalStatus } from "@neokapi/bowrain-client";
import {
  BillingView,
  type BillingActions,
  type BillingViewProps,
} from "../components/billing/BillingView";
import type { PaymentFormProps } from "../components/billing/PaymentSteps";
import { ApiError } from "../errors";
import type { BillingOverview } from "../types/api";
import {
  PERIOD_END,
  account,
  invoices,
  offered,
  overview,
  paid,
  planPreview,
  plans,
  purchases,
  readOnly,
  trialPreview,
  trialPurchase,
  trialWithCard,
  trialWithKnownCard,
  unsold,
} from "../stories/billing/billingFixtures";

const done = async (): Promise<PaymentOutcome> => ({ status: "done" });

function actionsWith(more: Partial<BillingActions> = {}) {
  return {
    preview: vi.fn(planPreview),
    cancel: vi.fn(done),
    keep: vi.fn(done),
    pay: vi.fn(done),
    withdraw: vi.fn(async (): Promise<WithdrawalStatus> => "done"),
    buy: vi.fn(),
    openCardForm: vi.fn(async () => ({ id: "cs_1", clientSecret: "cs_1_secret" })),
    finishForm: vi.fn(done),
    confirmWithBank: vi.fn(async () => {}),
    refresh: vi.fn(async () => true),
    openStripe: vi.fn(async () => {}),
    openInBrowser: vi.fn(async () => {}),
    ...more,
  };
}

/** A form with one button in place of Stripe's fields. */
function OneButtonForm({ clientSecret, onPaid }: PaymentFormProps) {
  return (
    <button type="button" onClick={onPaid}>
      Pay with {clientSecret}
    </button>
  );
}

/** Asks for an immediate start, without which nothing is for sale. */
async function askToStart(user: ReturnType<typeof userEvent.setup>) {
  const box = await screen.findByRole("checkbox", { name: /^Start right away/ });
  expect(box).not.toBeChecked();
  await user.click(box);
}

const inTrial = overview("team", { status: "trialing", trialEndsAt: "2027-01-24T09:00:00Z" });

function show(props: Partial<BillingViewProps> = {}, actions = actionsWith()) {
  const user = userEvent.setup();
  const { container, unmount } = render(
    <BillingView
      overview={inTrial}
      plans={plans}
      mode="page"
      account={account()}
      actions={actions}
      PaymentForm={OneButtonForm}
      {...props}
    />,
  );
  return { user, actions, container, unmount };
}

/** The props and the actions of a workspace that pays for `subscription`. */
function paying(subscription: ReturnType<typeof paid>) {
  return {
    overview: overview("team", { status: subscription.status }),
    account: account(subscription),
  };
}

const refusal = (status: number, body: { error: string; message?: string }) =>
  new ApiError({
    message: body.error,
    status,
    code: body.error,
    body,
    bodyText: JSON.stringify(body),
  });

describe("the plan of a workspace", () => {
  it("shows the price for everyone, the next payment and the card", () => {
    show(paying(paid()));
    expect(screen.getByText("Price").nextElementSibling).toHaveTextContent(
      "$49 a month plus VATEveryone in the workspace is included.",
    );
    expect(screen.getByText("$61.25 in total on February 1, 2027")).toBeInTheDocument();
    expect(screen.getByText("4242")).toBeInTheDocument();
  });

  it("shows the end of the trial and what follows it", () => {
    show();
    const end = screen.getByText("Trial ends").nextElementSibling;
    expect(end).toHaveTextContent("January 24, 2027");
    expect(end).toHaveTextContent("the workspace is read-only until you subscribe");
    expect(screen.queryByText(/Payment is not open yet/)).toBeNull();
  });

  it("shows the days that are left of a trial", () => {
    vi.useFakeTimers({ now: new Date("2027-01-15T10:00:00Z"), toFake: ["Date"] });
    try {
      const { unmount } = show({ overview: inTrial });
      expect(screen.getByTestId("plan-summary")).toHaveTextContent("TeamTrial9 days left");
      unmount();
      vi.setSystemTime(new Date("2027-01-24T08:00:00Z"));
      const last = show({ overview: inTrial });
      expect(screen.getByTestId("plan-summary")).toHaveTextContent("1 day left");
      last.unmount();
      vi.setSystemTime(new Date("2027-01-24T10:00:00Z"));
      show({ overview: inTrial });
      expect(screen.getByTestId("plan-summary")).toHaveTextContent("Ends today");
    } finally {
      vi.useRealTimers();
    }
  });

  it("shows a workspace that pays with test cards", () => {
    const { unmount } = show({ overview: { ...inTrial, testMode: true } });
    expect(screen.getByTestId("billing-test-mode")).toHaveTextContent("4242 4242 4242 4242");
    unmount();
    show({ overview: inTrial });
    expect(screen.queryByTestId("billing-test-mode")).toBeNull();
  });

  it("shows a trial without an end while payment is closed", () => {
    show({
      overview: { ...overview("team", { status: "trialing" }), paymentOpen: false },
      plans: unsold,
      mode: "unsold",
      account: undefined,
    });
    expect(
      screen.getByText("Payment is not open yet. Until then, your trial does not end."),
    ).toBeInTheDocument();
    expect(screen.queryByText("Trial ends")).toBeNull();
    expect(screen.queryByText("This server sells no plans")).toBeNull();
    expect(screen.queryByRole("button", { name: "Buy credits" })).toBeNull();
  });

  // The strip above the pages of a read-only workspace has the reason.
  it.each(["trial_ended", "no_subscription"] as const)(
    "starts with what the owner can subscribe to: %s",
    (reason) => {
      show({ overview: { ...readOnly(reason), spendableCredits: 0 } });
      expect(screen.getAllByRole("region").map((r) => r.getAttribute("aria-labelledby"))).toEqual([
        screen.getByText("Subscribe to Team").id,
      ]);
      expect(screen.queryByText("No plan")).toBeNull();
      expect(screen.queryByRole("button", { name: "Buy credits" })).toBeNull();
    },
  );

  it("shows a member that the workspace has no plan", () => {
    show({ overview: readOnly("no_subscription"), mode: "member", account: undefined });
    expect(screen.getByTestId("plan-summary")).toHaveTextContent("No plan");
    expect(screen.getByText("The workspace owner manages the plan")).toBeInTheDocument();
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("offers nothing before the account is read", () => {
    show({ overview: readOnly("trial_ended"), account: undefined });
    expect(screen.queryByText("No plan")).toBeNull();
    expect(screen.queryByText("Subscribe to Team")).toBeNull();
  });

  it("keeps the last plan of a read-only workspace while its owner can withdraw", () => {
    show({ overview: readOnly("subscription_ended"), purchases: [purchases[1]] });
    const plan = within(screen.getByRole("region", { name: "Your plan" }));
    expect(plan.getByText("Withdraw from contract")).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Subscribe to Team" })).toBeInTheDocument();
  });

  it("shows a plan of a name that is not sold any more", () => {
    const old = overview("team");
    show({ overview: { ...old, subscription: { ...old.subscription, plan: "pro" as "team" } } });
    expect(screen.getByText("pro")).toBeInTheDocument();
  });

  it("lists the invoices with their page at Stripe", () => {
    show({ ...paying(paid()), invoices });
    expect(screen.getByRole("link", { name: "Open invoice BWR-0002" })).toHaveAttribute(
      "href",
      "https://invoice.stripe.com/i/in_2",
    );
    expect(screen.getByText("$18.75")).toBeInTheDocument();
  });
});

describe("the first payment", () => {
  it("shows the plan with its price, for everyone in the workspace", async () => {
    const { actions } = show();
    const section = within(screen.getByRole("region", { name: "Subscribe to Team" }));
    expect(section.getByText("$49")).toBeInTheDocument();
    expect(
      section.getByText("a month for the whole workspace, plus VAT where it applies"),
    ).toBeInTheDocument();
    expect(
      section.getByText(/^Everyone in the workspace is included · 2M AI credits each month/),
    ).toBeInTheDocument();
    const first = await section.findByTestId("plan-first-payment");
    expect(first).toHaveTextContent("TodayEach month");
    expect(first).toHaveTextContent("Price$49.00 plus VAT$49.00 plus VATAI credits2M2M");
    expect(actions.preview).toHaveBeenCalledExactlyOnceWith("team");
  });

  it("shows why the price could not be read, and reads it again", async () => {
    const preview = vi
      .fn<BillingActions["preview"]>()
      .mockRejectedValueOnce(new Error("Bad gateway"))
      .mockImplementationOnce(planPreview);
    const { user } = show({}, actionsWith({ preview }));
    expect(await screen.findByRole("alert")).toHaveTextContent("The price could not be read");
    await user.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByTestId("plan-first-payment")).toBeInTheDocument();
  });

  it("opens the payment page", async () => {
    const { user, actions } = show();
    await user.click(await screen.findByRole("button", { name: "Continue to payment" }));
    expect(actions.buy).toHaveBeenCalledWith({ kind: "plan", plan: "team" });
    await user.click(screen.getByRole("button", { name: "Buy credits" }));
    expect(actions.buy).toHaveBeenLastCalledWith({ kind: "credit_pack" });
  });
});

describe("a trial with a card", () => {
  it("shows the first payment with its day, and leads to the card", async () => {
    const actions = actionsWith({ preview: vi.fn(trialPreview) });
    const { user } = show({ overview: offered() }, actions);
    expect(screen.getByRole("region")).toHaveAccessibleName("Start your trial");
    const first = await screen.findByTestId("plan-first-payment");
    expect(first).toHaveTextContent("Each month from January 24, 2027");
    expect(first).toHaveTextContent("Price$0.00$49.00 plus VAT");
    expect(first).toHaveTextContent("AI credits200K2M");
    expect(first).toHaveTextContent(
      "Cancel before January 24, 2027, and you pay nothing. The trial credits need a card, and each card gives them once.",
    );

    await user.click(screen.getByRole("button", { name: "Continue to your card" }));
    expect(actions.buy).toHaveBeenCalledWith({ kind: "plan", plan: "team" });
  });

  it("shows the days on a server that uses the pages of Stripe", async () => {
    const { user, actions } = show({ overview: offered(), mode: "stripe" });
    expect(
      screen.getByText("You pay nothing today. The first payment is in 14 days."),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Enter your card at Stripe" })).toBeDisabled();
    await askToStart(user);
    await user.click(screen.getByRole("button", { name: "Enter your card at Stripe" }));
    expect(actions.openStripe).toHaveBeenCalledWith("team", true);
  });

  it("shows the first payment with what it takes to pay nothing", () => {
    show(trialWithCard());
    expect(screen.queryByText("Trial ends")).toBeNull();
    expect(screen.getByText("First payment").nextElementSibling).toHaveTextContent(
      "$61.25 in total on January 24, 2027When the trial ends. Cancel before that, and you pay nothing.",
    );
  });

  it("explains why a trial has no credits", () => {
    const reason = "The trial credits need a card that has started no other trial.";
    const { unmount } = show(trialWithKnownCard());
    expect(screen.getByText("Credits left").nextElementSibling).toHaveTextContent(
      `0${reason} Next credits on January 24, 2027`,
    );
    unmount();
    const other = show(trialWithCard());
    expect(screen.queryByText(new RegExp(reason))).toBeNull();
    other.unmount();
    // A trial without a card can have no credits for another reason.
    show({ overview: { ...inTrial, spendableCredits: 0, trialCredits: 0 } });
    expect(screen.queryByText(new RegExp(reason))).toBeNull();
  });

  it("can be cancelled without a payment, and goes on to its last day", async () => {
    const { user, actions, unmount } = show(trialWithCard());
    await user.click(screen.getByRole("button", { name: "Cancel trial" }));
    const dialog = screen.getByRole("dialog", { name: "Cancel your trial?" });
    expect(dialog).toHaveTextContent(
      "It ends on January 24, 2027. You keep your trial until then, and you pay nothing.",
    );
    await user.click(within(dialog).getByRole("button", { name: "Cancel trial" }));
    expect(await screen.findByText("Your trial is cancelled")).toBeInTheDocument();
    expect(actions.cancel).toHaveBeenCalledOnce();
    unmount();
    show(trialWithCard({ cancelAt: "2027-01-24T09:00:00Z" }));
    expect(screen.getByText("Trial ends").nextElementSibling).toHaveTextContent(
      "the workspace is read-only until you subscribe",
    );
    expect(screen.queryByText("Ends")).toBeNull();
    expect(screen.queryByText("First payment")).toBeNull();
    expect(screen.getByRole("button", { name: "Keep Team" })).toBeInTheDocument();
  });
});

describe("after a payment", () => {
  it.each([
    ["trial", "Your trial has started"],
    ["plan", "Paid. You are on Team"],
    ["credit_pack", "Paid. The credits are in your workspace"],
  ] as const)("confirms the %s when no payment is open", async (bought, text) => {
    const { actions } = show({ bought });
    expect(await screen.findByText(text)).toBeInTheDocument();
    expect(actions.refresh).toHaveBeenCalledExactlyOnceWith({ settled: true });
    expect(actions.finishForm).not.toHaveBeenCalled();
    expect(screen.getByTestId("billing-status")).toHaveFocus();
  });

  it("says that the money is on its way", async () => {
    show({ bought: "credit_pack" }, actionsWith({ refresh: vi.fn(async () => false) }));
    expect(await screen.findByText(/The payment is not complete yet/)).toBeInTheDocument();
  });

  it("finishes the form that a bank sent the owner back from, once", async () => {
    const { actions } = show({ returnedForm: { id: "cs_9", card: false } });
    expect(await screen.findByText("Your purchase is complete")).toBeInTheDocument();
    expect(actions.finishForm).toHaveBeenCalledOnce();
    expect(actions.finishForm).toHaveBeenCalledWith("cs_9");
  });

  it("finishes the form for a new card after the page of a bank", async () => {
    const { actions } = show({ ...paying(paid()), returnedForm: { id: "cs_9", card: true } });
    expect(await screen.findByText("Your new card is saved")).toBeInTheDocument();
    expect(actions.finishForm).toHaveBeenCalledWith("cs_9");
  });
});

describe("the end of a plan", () => {
  it("is confirmed in a dialog with its date", async () => {
    const { user, actions } = show(paying(paid()));
    await user.click(screen.getByRole("button", { name: "Cancel plan" }));
    const dialog = await screen.findByRole("dialog", { name: "Cancel Team?" });
    expect(dialog).toHaveTextContent(
      "It ends on February 1, 2027. You keep Team until then, and no payment follows.",
    );
    expect(dialog).toHaveTextContent("the workspace is read-only until you subscribe");
    expect(actions.cancel).not.toHaveBeenCalled();
    await user.click(within(dialog).getByRole("button", { name: "Cancel plan" }));
    expect(await screen.findByText("Your plan is cancelled")).toBeInTheDocument();
    expect(actions.cancel).toHaveBeenCalledOnce();
  });

  it("is the last day, or now with the money back, while the owner can withdraw", async () => {
    const { user, actions } = show({ ...paying(paid()), purchases });
    await user.click(screen.getByRole("button", { name: "Cancel plan" }));
    const dialog = within(await screen.findByRole("dialog", { name: "Cancel Team?" }));
    expect(dialog.getByRole("radio", { name: "On February 1, 2027" })).toBeChecked();
    expect(dialog.queryByText("You get back")).toBeNull();
    await user.click(dialog.getByRole("radio", { name: "Now, with $49.00 back" }));
    expect(dialog.getByText("You get back").nextElementSibling).toHaveTextContent("$49.00");
    expect(dialog.queryByRole("button", { name: "Cancel plan" })).toBeNull();
    await user.click(dialog.getByRole("button", { name: "Confirm withdrawal" }));
    expect(actions.withdraw).toHaveBeenCalledWith("in_2");
    expect(actions.cancel).not.toHaveBeenCalled();
  });

  it("goes back to the last day when the dialog opens again", async () => {
    const { user, actions } = show({ ...trialWithCard(), purchases: [trialPurchase] });
    await user.click(screen.getByRole("button", { name: "Cancel trial" }));
    await user.click(await screen.findByRole("radio", { name: "Now" }));
    await user.click(screen.getByRole("button", { name: "Keep Team" }));
    await user.click(screen.getByRole("button", { name: "Cancel trial" }));
    expect(await screen.findByRole("radio", { name: "On January 24, 2027" })).toBeChecked();
    const dialog = within(screen.getByRole("dialog"));
    await user.click(dialog.getByRole("button", { name: "Cancel trial" }));
    expect(actions.cancel).toHaveBeenCalledOnce();
    expect(actions.withdraw).not.toHaveBeenCalled();
  });

  // The plan ends at once then, and only a withdrawal pays back.
  it("is a withdrawal when a payment is open and the owner can withdraw", async () => {
    const late = paid({ status: "past_due", openInvoice: { amount: 6125 } });
    const { user, actions, unmount } = show({ ...paying(late), purchases });
    await user.click(screen.getByRole("button", { name: "Cancel plan" }));
    await user.click(await screen.findByRole("button", { name: "Confirm withdrawal" }));
    expect(actions.withdraw).toHaveBeenCalledWith("in_2");
    unmount();
    const other = show(paying(late));
    await user.click(screen.getByRole("button", { name: "Cancel plan" }));
    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent("It ends now.");
    await user.click(within(dialog).getByRole("button", { name: "Cancel plan" }));
    expect(other.actions.cancel).toHaveBeenCalledOnce();
  });

  it("can be undone", async () => {
    const { user, actions } = show(paying(paid({ cancelAt: PERIOD_END, nextPayment: undefined })));
    expect(screen.queryByText("Next payment")).toBeNull();
    expect(screen.queryByRole("button", { name: "Cancel plan" })).toBeNull();
    await user.click(screen.getByRole("button", { name: "Keep Team" }));
    await waitFor(() => expect(actions.keep).toHaveBeenCalledOnce());
  });
});

describe("the card", () => {
  it("is changed in a dialog above the page", async () => {
    const { user, actions, container } = show(paying(paid()));
    await user.click(screen.getByRole("button", { name: "Change card" }));
    const dialog = await screen.findByRole("dialog", { name: "New card" });
    expect(dialog).toHaveTextContent("You pay nothing now");
    expect(within(dialog).queryByTestId("seller-note")).toBeNull();
    expect(dialog).toHaveFocus();
    expect(actions.openCardForm).toHaveBeenCalledWith({ background: undefined, language: "en" });
    expect(container).toHaveProperty("inert", true);

    await user.click(await screen.findByRole("button", { name: "Pay with cs_1_secret" }));
    expect(await screen.findByText("Your new card is saved")).toBeInTheDocument();
    expect(actions.finishForm).toHaveBeenCalledWith("cs_1");
    expect(actions.refresh).toHaveBeenCalled();
    expect(container).toHaveProperty("inert", false);
  });

  it("keeps the form open for a click beside it and for the window of a bank", async () => {
    const { user } = show(paying(paid()));
    await user.click(screen.getByRole("button", { name: "Change card" }));
    await screen.findByRole("button", { name: "Pay with cs_1_secret" });
    await user.click(screen.getByTestId("card-dialog-backdrop"));
    expect(screen.getByTestId("card-dialog")).toBeInTheDocument();

    // Stripe adds the window to the document, outside the dialog.
    const bank = document.body.appendChild(document.createElement("button"));
    bank.textContent = "Complete";
    await user.click(bank);
    expect(bank).toHaveFocus();
    expect(screen.getByTestId("card-dialog")).toBeInTheDocument();
    bank.remove();
  });

  it("stays the same when the form is closed", async () => {
    const { user, actions } = show(paying(paid()));
    await user.click(screen.getByRole("button", { name: "Change card" }));
    await screen.findByRole("dialog", { name: "New card" });
    await user.keyboard("{Escape}");
    expect(screen.queryByTestId("card-dialog")).toBeNull();
    expect(screen.getByRole("button", { name: "Change card" })).toHaveFocus();
    expect(actions.finishForm).not.toHaveBeenCalled();
  });

  it("can be stored again when the server did not answer", async () => {
    const finishForm = vi
      .fn<BillingActions["finishForm"]>()
      .mockRejectedValueOnce(new Error("Bad gateway"))
      .mockResolvedValueOnce({ status: "done" });
    const { user } = show(paying(paid()), actionsWith({ finishForm }));
    await user.click(screen.getByRole("button", { name: "Change card" }));
    await user.click(await screen.findByRole("button", { name: "Pay with cs_1_secret" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Your new card is not in use yet");
    await user.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByText("Your new card is saved")).toBeInTheDocument();
  });

  it("can be changed when Stripe shares none of its details", async () => {
    show({ ...paying(paid()), account: { subscription: paid() } });
    expect(screen.getByText("Stored at Stripe")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Change card" })).toBeEnabled();
  });
});

describe("a failed payment", () => {
  const late = () => paying(paid({ status: "past_due", openInvoice: { amount: 6125 } }));

  it("can be paid again or with another card", async () => {
    const { user, actions } = show(late());
    const alert = screen.getByTestId("payment-failed");
    expect(alert).toHaveTextContent("The payment of $61.25 failed");
    expect(alert).toHaveTextContent("New monthly credits are added after the payment.");
    await user.click(within(alert).getByRole("button", { name: "Use another card" }));
    const dialog = await screen.findByRole("dialog", { name: "New card" });
    expect(dialog).toHaveTextContent("It pays the open $61.25 at once");
    expect(actions.openCardForm).toHaveBeenCalledOnce();
    await user.click(within(dialog).getByRole("button", { name: "Close" }));
    await user.click(within(alert).getByRole("button", { name: "Pay $61.25" }));
    await waitFor(() => expect(actions.pay).toHaveBeenCalledOnce());
  });

  it("opens the bank's confirmation when the payment waits for it", async () => {
    const pay = vi.fn(async () => ({ status: "confirm", clientSecret: "pi_1_secret" }) as const);
    const { user, actions } = show(
      paying(paid({ status: "past_due", openInvoice: { amount: 6125, confirm: true } })),
      actionsWith({ pay }),
    );
    const alert = screen.getByTestId("payment-failed");
    expect(alert).toHaveTextContent("The payment of $61.25 needs a confirmation");
    expect(within(alert).getByRole("button", { name: "Use another card" })).toBeEnabled();
    await user.click(within(alert).getByRole("button", { name: "Confirm the payment" }));
    await waitFor(() => expect(actions.confirmWithBank).toHaveBeenCalledWith("pi_1_secret"));
    await waitFor(() => expect(screen.getByTestId("billing-status")).toHaveTextContent("Paid"));
  });

  it("is still open when the bank refuses the confirmation", async () => {
    const pay = vi.fn(async () => ({ status: "confirm", clientSecret: "pi_1_secret" }) as const);
    const confirmWithBank = vi.fn(async () => {
      throw new Error("The bank could not confirm the payment.");
    });
    const { user, actions } = show(late(), actionsWith({ pay, confirmWithBank }));
    await user.click(screen.getByRole("button", { name: "Pay $61.25" }));
    const status = screen.getByTestId("billing-status");
    await waitFor(() => expect(status).toHaveTextContent("The payment did not go through"));
    expect(status).toHaveTextContent("The bank could not confirm the payment");
    expect(actions.refresh).toHaveBeenCalledExactlyOnceWith();
  });

  it("shows why the card was declined again", async () => {
    const pay = vi.fn(async () => {
      throw refusal(402, { error: "card_declined", message: "Your card has insufficient funds." });
    });
    const { user } = show(late(), actionsWith({ pay }));
    await user.click(screen.getByRole("button", { name: "Pay $61.25" }));
    const status = screen.getByTestId("billing-status");
    await waitFor(() => expect(status).toHaveTextContent("The payment did not go through"));
    expect(status).toHaveTextContent("Your card has insufficient funds.");
  });

  it("is not successful while its payment is open", async () => {
    const pay = vi.fn(async () => ({ status: "processing" }) as const);
    const refresh = vi.fn(async () => false);
    const { user } = show(late(), actionsWith({ pay, refresh }));
    await user.click(screen.getByRole("button", { name: "Pay $61.25" }));
    expect(await screen.findByText(/The payment is not complete yet/)).toBeInTheDocument();
    expect(refresh).toHaveBeenCalledWith({ settled: true });
    expect(screen.queryByText("Paid")).toBeNull();
  });

  it("shows that the bank of the new card declined it too", async () => {
    const finishForm = vi.fn(async () => {
      throw refusal(402, {
        error: "card_declined",
        message: "Your card has insufficient funds.",
      });
    });
    const { user, actions } = show(late(), actionsWith({ finishForm }));
    await user.click(screen.getByRole("button", { name: "Use another card" }));
    await user.click(await screen.findByRole("button", { name: "Pay with cs_1_secret" }));
    const status = screen.getByTestId("billing-status");
    await waitFor(() =>
      expect(status).toHaveTextContent("Your new card is saved, and its bank declined the payment"),
    );
    expect(status).toHaveTextContent("Your card has insufficient funds.");
    expect(screen.queryByTestId("card-dialog")).toBeNull();
    expect(actions.refresh).toHaveBeenCalled();
  });

  it("is shown to a member without a button", () => {
    show({ overview: late().overview, account: undefined, mode: "member" });
    const alert = screen.getByTestId("payment-failed");
    expect(alert).toHaveTextContent("The last payment failed");
    expect(within(alert).queryByRole("button")).toBeNull();
  });
});

describe("who can change the plan", () => {
  it("a member reads the plan and has no button", () => {
    show({ overview: overview("team"), account: undefined, mode: "member" });
    expect(screen.getByText("The workspace owner manages the plan")).toBeInTheDocument();
    expect(screen.queryAllByRole("button")).toEqual([]);
  });

  it("the desktop app opens the browser", async () => {
    const { user, actions } = show({ ...paying(paid()), mode: "browser" });
    expect(screen.queryByRole("button", { name: "Cancel plan" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Buy credits" })).toBeNull();
    await user.click(screen.getByRole("button", { name: "Change in the browser" }));
    expect(actions.openInBrowser).toHaveBeenCalledOnce();
  });

  it("a server without the key of the form uses the pages of Stripe", async () => {
    const { user, actions } = show({ mode: "stripe" });
    expect(screen.getByTestId("seller-note")).toBeInTheDocument();
    await askToStart(user);
    await user.click(screen.getByRole("button", { name: "Pay at Stripe" }));
    expect(actions.openStripe).toHaveBeenCalledWith("team", true);
    expect(actions.preview).not.toHaveBeenCalled();
    expect(actions.buy).not.toHaveBeenCalled();
  });

  it("a server without the key of the form sells credits on the page of Stripe", async () => {
    const { user, actions } = show({ mode: "stripe", ...paying(paid()) });
    await user.click(screen.getByRole("button", { name: "Buy credits" }));
    expect(screen.getByRole("button", { name: "Pay at Stripe" })).toBeDisabled();
    await askToStart(user);
    await user.click(screen.getByRole("button", { name: "Pay at Stripe" }));
    expect(actions.openStripe).toHaveBeenCalledWith("credits", true);
  });

  it("a server that sells no plans offers none", () => {
    show({ mode: "unsold", account: undefined });
    expect(screen.getByText("This server sells no plans")).toBeInTheDocument();
    expect(screen.queryAllByRole("button")).toEqual([]);
  });

  it("a plan without limits shows the credits used, and no allowance", () => {
    const own = overview("enterprise");
    const total = 2 ** 62;
    show({
      overview: {
        ...own,
        credits: { ...own.credits, creditsTotal: total, creditsUsed: 1_250_000 },
      },
      mode: "unsold",
      account: undefined,
    });
    expect(screen.getByText("1.3M credits used")).toBeInTheDocument();
    expect(screen.getByText("Unlimited")).toBeInTheDocument();
    expect(screen.queryByText(/461168/)).toBeNull();
  });

  it("has the day of the next credits, and of the end after a cancellation", () => {
    const own = overview("team");
    const { credits, subscription } = own;
    const cases: [BillingOverview, string | null][] = [
      [own, "Next credits on February 1, 2027"],
      [
        { ...own, credits: { ...credits, nextAt: undefined, until: PERIOD_END } },
        "Credits until February 1, 2027",
      ],
      [
        {
          ...own,
          credits: { ...credits, nextAt: undefined },
          subscription: { ...subscription, status: "past_due" },
        },
        "Next credits after the payment",
      ],
      [
        { ...own, credits: { ...credits, creditsTotal: 0, creditsUsed: 0 } },
        "Next credits on February 1, 2027",
      ],
      [overview("team", { status: "trialing" }), null],
    ];
    for (const [shown, note] of cases) {
      const { unmount } = show({ ...paying(paid()), overview: shown });
      const notes = screen.queryAllByText(/^(Next credits|Credits until)/);
      expect(notes.map((n) => n.textContent)).toEqual(note === null ? [] : [note]);
      unmount();
    }
  });

  it("does not load Stripe before a payment form opens", () => {
    show(paying(paid()));
    expect(document.querySelector('script[src*="stripe.com"]')).toBeNull();
  });
});

describe("a withdrawal", () => {
  const mika = { name: "Mika Aaltonen", email: "mika@acme.example" };

  const region = (name: string) => within(screen.getByRole("region", { name }));

  it("is offered beside each purchase until its last day", () => {
    show({ ...paying(paid()), purchases, user: mika });
    const plan = region("Your plan");
    expect(plan.getByText("You can withdraw until January 18, 2027 · $49.00 back")).toBeVisible();
    expect(plan.getByText("Withdraw from contract")).toBeVisible();
    const credits = region("AI credits");
    expect(credits.getByText(/^1M credits, bought on January 12, 2027/)).toBeVisible();
    expect(
      credits.getByText("You can withdraw until January 26, 2027 · $18.75 back"),
    ).toBeVisible();
    expect(credits.getByText("Withdraw from purchase")).toBeVisible();
  });

  it("shows the money and the address, and needs a confirmation", async () => {
    const { user, actions } = show({ ...paying(paid()), purchases, user: mika });
    await user.click(screen.getByRole("button", { name: "Withdraw from contract: Team" }));
    const dialog = within(
      await screen.findByRole("dialog", { name: "Withdraw from the contract?" }),
    );
    const row = (name: string) => dialog.getByText(name).nextElementSibling;
    expect(row("You paid")).toHaveTextContent("$61.25");
    expect(row("Used credits")).toHaveTextContent("-$12.25400K credits of this purchase");
    expect(row("You get back")).toHaveTextContent("$49.00");
    expect(dialog.getByText("Mika Aaltonen")).toBeInTheDocument();
    expect(dialog.getByText("mika@acme.example")).toBeInTheDocument();
    expect(dialog.getByText(/the workspace is read-only until you subscribe/)).toBeVisible();
    // The person has chosen already, so nothing leads them to another end.
    expect(dialog.queryByRole("radio")).toBeNull();
    expect(actions.withdraw).not.toHaveBeenCalled();

    await user.click(dialog.getByRole("button", { name: "Confirm withdrawal" }));
    expect(actions.withdraw).toHaveBeenCalledWith("in_2");
    expect(await screen.findByRole("status")).toHaveTextContent(
      "You have withdrawn. You get an email that confirms it.",
    );
    expect(actions.refresh).toHaveBeenCalled();
  });

  it("shows one amount when no credits are used", async () => {
    const { user } = show({ ...paying(paid()), purchases, user: mika });
    await user.click(screen.getByRole("button", { name: /1M credits/ }));
    const dialog = within(await screen.findByRole("dialog"));
    expect(dialog.getByText("$18.75")).toBeInTheDocument();
    expect(dialog.queryByText("Used credits")).toBeNull();
  });

  it("says when the money follows later", async () => {
    const actions = actionsWith({ withdraw: vi.fn(async () => "received" as const) });
    const { user } = show({ ...paying(paid()), purchases: [purchases[0]], user: mika }, actions);
    await user.click(screen.getByRole("button", { name: /1M credits/ }));
    await user.click(await screen.findByRole("button", { name: "Confirm withdrawal" }));
    expect(await screen.findByRole("status")).toHaveTextContent(
      "The rest of your money follows later",
    );
  });

  it("shows no amount for a trial without a payment", async () => {
    const { user } = show({ ...trialWithCard(), purchases: [trialPurchase], user: mika });
    await user.click(screen.getByRole("button", { name: /Trial of Team/ }));
    const dialog = within(await screen.findByRole("dialog"));
    expect(dialog.getByText(/The trial and its credits end at once/)).toBeVisible();
    expect(dialog.queryByText("You get back")).toBeNull();
  });

  it("shows the money back for a trial that was paid", async () => {
    const paidTrial = { ...trialPurchase, paid: 6125, amount: 6125 };
    const { user } = show({ ...paying(paid()), purchases: [paidTrial], user: mika });
    expect(screen.getByText("You can withdraw until January 18, 2027 · $61.25 back")).toBeVisible();
    await user.click(screen.getByRole("button", { name: "Withdraw from contract: Team" }));
    const dialog = within(await screen.findByRole("dialog"));
    expect(dialog.getByText("You get back").nextElementSibling).toHaveTextContent("$61.25");
    expect(dialog.getByText(/The plan and its credits end at once/)).toBeVisible();
  });

  it("is offered once for a trial and the first payment after it", () => {
    show({ ...paying(paid()), purchases: [purchases[1], trialPurchase] });
    expect(screen.getAllByText("Withdraw from contract")).toHaveLength(1);
    expect(
      screen.getByRole("button", { name: "Withdraw from contract: Team" }),
    ).toBeInTheDocument();
  });

  it.each(["stripe", "browser"] as const)("is there in the mode %s", (mode) => {
    show({ ...paying(paid()), purchases, mode });
    expect(screen.getByText("Withdraw from contract")).toBeInTheDocument();
    expect(screen.getAllByText("Withdraw from purchase")).toHaveLength(1);
  });

  it("is not there without a purchase", () => {
    show({ ...paying(paid()), purchases: [] });
    expect(screen.queryByText(/withdraw/i)).toBeNull();
  });

  it("is not there for a member", () => {
    show({ overview: overview("team"), account: undefined, mode: "member", purchases });
    expect(screen.queryByText(/withdraw/i)).toBeNull();
  });
});

describe("the usage of credits", () => {
  it("opens on request, below the credits", async () => {
    const { user } = show({ ...paying(paid()), children: <p>Translation 1.1M</p> });
    expect(screen.getByText("Translation 1.1M")).not.toBeVisible();
    const toggle = screen.getByRole("button", { name: "Show usage" });
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    await user.click(toggle);
    expect(screen.getByText("Translation 1.1M")).toBeVisible();
    await user.click(screen.getByRole("button", { name: "Hide usage" }));
    expect(screen.getByText("Translation 1.1M")).not.toBeVisible();
  });

  it("has no button before the first transaction", () => {
    show(paying(paid()));
    expect(screen.queryByRole("button", { name: "Show usage" })).toBeNull();
  });
});
