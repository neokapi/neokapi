import { describe, it, expect, vi } from "vite-plus/test";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { PaymentOutcome, WithdrawalStatus } from "@neokapi/bowrain-client";
import {
  BillingView,
  type BillingActions,
  type BillingViewProps,
} from "../components/billing/BillingView";
import type { PaymentFormProps } from "../components/billing/PaymentPanel";
import { ApiError } from "../errors";
import type { BillingOverview } from "../types/api";
import {
  PERIOD_END,
  account,
  editorSeats,
  invoices,
  offered,
  overview,
  paid,
  plans,
  previewOf,
  purchases,
  readOnly,
  tooManyEditors,
  trialPreview,
  trialPurchase,
  trialWithCard,
  trialWithKnownCard,
  unsold,
} from "../stories/billing/billingFixtures";

const done = async (): Promise<PaymentOutcome> => ({ status: "done" });

function actionsWith(more: Partial<BillingActions> = {}) {
  return {
    preview: vi.fn(previewOf()),
    change: vi.fn(done),
    cancel: vi.fn(done),
    keep: vi.fn(done),
    pay: vi.fn(done),
    withdraw: vi.fn(async (): Promise<WithdrawalStatus> => "done"),
    openForm: vi.fn(async () => ({ id: "cs_1", clientSecret: "cs_1_secret" })),
    finishForm: vi.fn(done),
    confirmWithBank: vi.fn(async () => {}),
    refresh: vi.fn(async () => true),
    openStripe: vi.fn(async () => {}),
    openInBrowser: vi.fn(async () => {}),
    openPeople: vi.fn(),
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
  const { unmount } = render(
    <BillingView
      overview={inTrial}
      plans={plans}
      mode="page"
      account={account(undefined, 1)}
      actions={actions}
      PaymentForm={OneButtonForm}
      {...props}
    />,
  );
  return { user, actions, unmount };
}

/** The props and the actions of a workspace that pays for `subscription`. */
function paying(subscription: ReturnType<typeof paid>, editors = 1) {
  return {
    overview: overview("team", { status: subscription.status }),
    account: account(subscription, editors),
    seats: editorSeats(editors, { paidSeats: subscription.seats }),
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
  it("shows the price, the seats, the next payment and the card", () => {
    show(paying(paid({ seats: 3 }), 2));
    expect(screen.getByText("$60 a month plus VAT")).toBeInTheDocument();
    expect(screen.getByText("2 of 3 taken")).toBeInTheDocument();
    expect(screen.getByText("$75.00 in total on February 1, 2027")).toBeInTheDocument();
    expect(screen.getByText("4242")).toBeInTheDocument();
  });

  it("shows the end of the trial and what follows it", () => {
    show();
    const end = screen.getByText("Trial ends").nextElementSibling;
    expect(end).toHaveTextContent("January 24, 2027");
    expect(end).toHaveTextContent("the workspace is read-only until you subscribe");
    expect(screen.queryByText(/Payment is not open yet/)).toBeNull();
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

  it.each([
    ["trial_ended", "page", "read-only until you subscribe."],
    ["no_subscription", "member", "read-only until the owner subscribes."],
    ["payment_failed", "page", "read-only until the open invoice is paid."],
  ] as const)("shows what a read-only workspace needs: %s, %s", (reason, mode, text) => {
    show({ overview: readOnly(reason), mode });
    const plan = screen.getByText("Plan").nextElementSibling;
    expect(plan).toHaveTextContent("No plan");
    expect(plan).toHaveTextContent(text);
    expect(plan).toHaveTextContent("Nothing is deleted.");
    expect(screen.queryByRole("button", { name: "Buy credits" })).toBeNull();
  });

  it("leads a workspace with too many editors to the seats that it needs", async () => {
    const sub = paid({ seats: 1 });
    const { user } = show(
      { ...paying(sub, 3), overview: tooManyEditors(3, 1) },
      actionsWith({ preview: vi.fn(previewOf(sub)) }),
    );
    const plan = screen.getByText("Plan").nextElementSibling;
    expect(plan).toHaveTextContent(
      "The workspace is read-only until each editor has a seat. Nothing is deleted.",
    );
    expect(screen.getByRole("spinbutton", { name: "Editor seats" })).toHaveValue(1);
    await user.click(screen.getByRole("button", { name: "One seat more" }));
    expect(screen.getByRole("spinbutton", { name: "Editor seats" })).toHaveValue(3);
    await askToStart(user);
    expect(await screen.findByRole("button", { name: /^Change and pay/ })).toBeEnabled();
    expect(screen.queryByRole("button", { name: "Buy credits" })).toBeNull();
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
    expect(screen.getByText("$12.40")).toBeInTheDocument();
  });
});

describe("the editors of a workspace", () => {
  const reasons = () =>
    within(screen.getByTestId("editor-list"))
      .getAllByRole("listitem")
      .map((row) => row.textContent);

  it("are listed by name, each with the role that makes them one", () => {
    show(paying(paid({ seats: 4 }), 4));
    expect(reasons()).toEqual([
      expect.stringContaining("Mika AaltonenOwner"),
      expect.stringContaining("Tove LundProject Admin in Website"),
      expect.stringContaining("Ada OkaforWorkspace admin"),
      expect.stringContaining(
        "Jonas WeberProject Admin in Website, from the team Brand · Project Admin in Help centre, from the team Brand",
      ),
    ]);
  });

  it("are listed in a read-only workspace too, because each takes a seat of a subscription", () => {
    show({ overview: readOnly("trial_ended"), seats: editorSeats(2) });
    expect(reasons()).toEqual([
      expect.stringMatching(/Mika AaltonenOwner$/),
      expect.stringMatching(/Tove LundProject Admin in Website$/),
    ]);
  });

  it("show no project that the reader may not open", () => {
    const seats = editorSeats(2, { paidSeats: 2 });
    seats.editors[1] = { userId: "u-2", name: "Tove Lund", projects: [] };
    show({ overview: overview("team"), account: undefined, mode: "member", seats });
    expect(reasons()[1]).toContain("A role in a project you cannot open");
  });
});

describe("a change of the seats", () => {
  const team = () => paid({ seats: 2 });

  it("shows its price and its credits before the owner confirms, and changes by that preview", async () => {
    const actions = actionsWith({ preview: vi.fn(previewOf(team())) });
    const { user } = show(paying(team()), actions);
    expect(screen.queryByTestId("plan-change-effect")).toBeNull();

    await user.click(screen.getByRole("button", { name: "One seat more" }));
    const confirm = await screen.findByRole("button", { name: "Change and pay $12.50" });
    const effect = screen.getByTestId("plan-change-effect");
    expect(effect).toHaveTextContent("TodayEach month");
    expect(effect).toHaveTextContent("Price$12.50$60.00 plus VAT");
    expect(effect).toHaveTextContent("AI credits1.5M9M");
    expect(effect).toHaveTextContent("with VAT where it applies");
    expect(screen.getByTestId("seller-note")).toHaveTextContent("Sold through Link");
    expect(confirm).toBeDisabled();
    expect(actions.change).not.toHaveBeenCalled();

    await askToStart(user);
    await user.click(confirm);
    expect(actions.change).toHaveBeenCalledWith(
      expect.objectContaining({
        plan: "team",
        seats: 3,
        dueNow: 1250,
        prorationDate: 1_800_000_000,
      }),
      true,
    );
    expect(await screen.findByText("You have 3 seats now")).toBeInTheDocument();
    expect(screen.getByTestId("billing-status")).toHaveFocus();
  });

  it("starts fewer seats at the end of the paid period, without a payment", async () => {
    const { user } = show(paying(team()), actionsWith({ preview: vi.fn(previewOf(team())) }));
    await user.click(screen.getByRole("button", { name: "One seat less" }));
    expect(await screen.findByRole("button", { name: "Change on February 1, 2027" })).toBeEnabled();
    const effect = screen.getByTestId("plan-change-effect");
    expect(effect).toHaveTextContent("Each month from February 1, 2027");
    expect(effect).toHaveTextContent("Price$20.00 plus VATAI credits3M");
    expect(effect).not.toHaveTextContent("Today");
    expect(screen.queryByTestId("seller-note")).toBeNull();
    expect(screen.queryByTestId("start-now")).toBeNull();
  });

  it("does not go below the number of editors, and leads to their roles", async () => {
    const { user, actions } = show(paying(paid({ seats: 4 }), 3));
    expect(screen.getByText("3 editors now · at least 3 seats")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "One seat less" }));
    expect(screen.getByRole("button", { name: "One seat less" })).toBeDisabled();
    const field = screen.getByRole("spinbutton", { name: "Editor seats" });
    await user.clear(field);
    await user.type(field, "1");
    await user.tab();
    expect(field).toHaveValue(3);
    await user.click(screen.getByRole("button", { name: "Open People" }));
    expect(actions.openPeople).toHaveBeenCalledOnce();
  });

  // The seats were reduced at Stripe, on a page that does not have the editors.
  it("keeps fewer seats than editors until the owner changes them", async () => {
    const { user } = show(paying(team(), 3), actionsWith({ preview: vi.fn(previewOf(team())) }));
    const field = screen.getByRole("spinbutton", { name: "Editor seats" });
    expect(field).toHaveValue(2);
    expect(screen.getByText(/You have more editors than seats/)).toBeInTheDocument();
    await user.click(field);
    await user.tab();
    expect(field).toHaveValue(2);
    expect(screen.queryByTestId("plan-change-effect")).toBeNull();
    await user.click(screen.getByRole("button", { name: "One seat more" }));
    expect(field).toHaveValue(3);
    expect(screen.queryByText(/You have more editors than seats/)).toBeNull();
  });

  it("shows the part that a credit pays", async () => {
    const preview = vi.fn(async (choice: Parameters<BillingActions["preview"]>[0]) => ({
      ...(await previewOf(team())(choice)),
      creditUsed: 250,
      dueNow: 1000,
    }));
    const { user } = show(paying(team()), actionsWith({ preview }));
    await user.click(screen.getByRole("button", { name: "One seat more" }));
    await screen.findByRole("button", { name: "Change and pay $10.00" });
    expect(screen.getByTestId("plan-change-effect")).toHaveTextContent(
      "$2.50 is taken from your credit",
    );
  });

  it("has no largest number of seats", async () => {
    const { user } = show(paying(paid({ seats: 5 })));
    expect(screen.getByRole("button", { name: "One seat more" })).toBeEnabled();
    const field = screen.getByRole("spinbutton", { name: "Editor seats" });
    await user.clear(field);
    await user.type(field, "120");
    await user.tab();
    expect(field).toHaveValue(120);
  });

  it("opens the confirmation of the bank, and waits for the payment after it", async () => {
    const actions = actionsWith({
      preview: vi.fn(previewOf(team())),
      change: vi.fn(async () => ({ status: "confirm" as const, clientSecret: "pi_1_secret" })),
    });
    const { user } = show(paying(team()), actions);
    await user.click(screen.getByRole("button", { name: "One seat more" }));
    await askToStart(user);
    await user.click(await screen.findByRole("button", { name: /Change and pay/ }));
    await screen.findByText("You have 3 seats now");
    expect(actions.confirmWithBank).toHaveBeenCalledWith("pi_1_secret");
    expect(actions.refresh).toHaveBeenCalledWith({ settled: true });
    expect(actions.keep).not.toHaveBeenCalled();
  });

  it("undoes the change when the bank refuses it", async () => {
    const actions = actionsWith({
      preview: vi.fn(previewOf(team())),
      change: vi.fn(async () => ({ status: "confirm" as const, clientSecret: "pi_1_secret" })),
      confirmWithBank: vi.fn(async () => {
        throw new Error("The bank could not confirm the payment.");
      }),
    });
    const { user } = show(paying(team()), actions);
    await user.click(screen.getByRole("button", { name: "One seat more" }));
    await askToStart(user);
    await user.click(await screen.findByRole("button", { name: /Change and pay/ }));
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("The plan did not change");
    expect(alert).toHaveTextContent("The bank could not confirm the payment");
    expect(actions.keep).toHaveBeenCalledOnce();
  });

  it("shows why a card was declined", async () => {
    const actions = actionsWith({
      preview: vi.fn(previewOf(team())),
      change: vi.fn(async () => {
        throw refusal(402, {
          error: "card_declined",
          message: "Your card has insufficient funds.",
        });
      }),
    });
    const { user } = show(paying(team()), actions);
    await user.click(screen.getByRole("button", { name: "One seat more" }));
    await askToStart(user);
    await user.click(await screen.findByRole("button", { name: /Change and pay/ }));
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("The plan did not change");
    expect(alert).toHaveTextContent("Your card has insufficient funds.");
  });

  it("reads the price again when it is out of date", async () => {
    const actions = actionsWith({
      preview: vi.fn(previewOf(team())),
      change: vi.fn(async () => {
        throw refusal(409, { error: "preview_outdated" });
      }),
    });
    const { user } = show(paying(team()), actions);
    await user.click(screen.getByRole("button", { name: "One seat more" }));
    await askToStart(user);
    await user.click(await screen.findByRole("button", { name: /Change and pay/ }));
    expect(await screen.findByRole("alert")).toHaveTextContent("The amount has changed");
    await waitFor(() => expect(actions.preview).toHaveBeenCalledTimes(2));
  });

  it("is not successful while its payment is open", async () => {
    const actions = actionsWith({
      preview: vi.fn(previewOf(team())),
      change: vi.fn(async () => ({ status: "processing" as const })),
      refresh: vi.fn(async () => false),
    });
    const { user } = show(paying(team()), actions);
    await user.click(screen.getByRole("button", { name: "One seat more" }));
    await askToStart(user);
    await user.click(await screen.findByRole("button", { name: /Change and pay/ }));
    expect(await screen.findByText(/The payment is not complete yet/)).toBeInTheDocument();
    expect(screen.queryByText("You have 3 seats now")).toBeNull();
  });
});

describe("the first payment", () => {
  it("shows the plan with its price, for the seats that the editors need", async () => {
    const { user, actions } = show({ account: account(undefined, 3) });
    const section = within(screen.getByRole("region", { name: "Subscribe to Team" }));
    expect(section.getByText("$20")).toBeInTheDocument();
    expect(section.getByText("per seat per month, plus VAT where it applies")).toBeInTheDocument();
    expect(
      section.getByText(/3M AI credits per seat each month, shared by the workspace/),
    ).toBeInTheDocument();
    expect(section.getByRole("spinbutton", { name: "Editor seats" })).toHaveValue(3);
    expect(section.getByRole("button", { name: "One seat less" })).toBeDisabled();
    await user.click(section.getByRole("button", { name: "One seat more" }));
    await waitFor(() => expect(actions.preview).toHaveBeenCalledWith({ plan: "team", seats: 4 }));
    await waitFor(() =>
      expect(screen.getByTestId("plan-change-effect")).toHaveTextContent(
        "Price$80.00 plus VAT$80.00 plus VATAI credits12M12M",
      ),
    );
  });

  it("starts with the smallest number of seats that the server sells", async () => {
    const fromTwo = plans.plans.map((p) => (p.per_seat ? { ...p, min_seats: 2 } : p));
    const { actions } = show({ plans: { ...plans, plans: fromTwo } });
    expect(screen.getByRole("button", { name: "One seat less" })).toBeDisabled();
    expect(screen.getByText(/at least 2/)).toBeInTheDocument();
    await waitFor(() => expect(actions.preview).toHaveBeenCalledWith({ plan: "team", seats: 2 }));
  });

  it("opens the form with the seller, and moves the focus into it and back", async () => {
    const { user, actions } = show();
    await user.click(await screen.findByRole("button", { name: "Continue to payment" }));

    const panel = await screen.findByRole("region", { name: "Pay for Team" });
    expect(panel).toHaveFocus();
    expect(panel).toHaveTextContent("1 seat · $20.00 a month plus VAT");
    expect(panel).toHaveTextContent("Sold through Link");
    expect(panel).toHaveTextContent("Stripe's form can show the price in your currency.");
    expect(actions.openForm).not.toHaveBeenCalled();
    await askToStart(user);
    expect(actions.openForm).toHaveBeenCalledWith({ kind: "plan", plan: "team", seats: 1 }, true);
    expect(await screen.findByRole("button", { name: "Pay with cs_1_secret" })).toBeVisible();

    await user.keyboard("{Escape}");
    expect(screen.queryByRole("region", { name: "Pay for Team" })).toBeNull();
    expect(screen.getByRole("button", { name: "Continue to payment" })).toHaveFocus();
    expect(actions.finishForm).not.toHaveBeenCalled();
  });
});

describe("a trial with a card", () => {
  it("shows the first payment with its day before the form opens, and starts with the card", async () => {
    const actions = actionsWith({ preview: vi.fn(trialPreview) });
    const { user } = show({ overview: offered() }, actions);
    expect(screen.getByText("The workspace is read-only until the trial starts.")).toBeVisible();
    expect(screen.getByRole("heading", { name: "Start your trial" })).toBeInTheDocument();
    const effect = await screen.findByTestId("plan-change-effect");
    expect(effect).toHaveTextContent("Each month from January 24, 2027");
    expect(effect).toHaveTextContent("Price$0.00$20.00 plus VAT");
    expect(effect).toHaveTextContent("AI credits200K3M");
    expect(effect).toHaveTextContent(
      "Cancel before January 24, 2027, and you pay nothing. A card gives the trial credits once.",
    );

    await user.click(screen.getByRole("button", { name: "Continue to your card" }));
    expect(screen.getByRole("region", { name: "Enter your card" })).toHaveTextContent(
      "1 seat · 14 days for $0 · then $20.00 a month plus VAT",
    );
    await askToStart(user);
    await user.click(await screen.findByRole("button", { name: "Pay with cs_1_secret" }));
    expect(await screen.findByText("Your trial has started")).toBeInTheDocument();
  });

  it("shows the days on a server that uses the pages of Stripe", async () => {
    const { user, actions } = show({ overview: offered(), mode: "stripe" });
    expect(
      screen.getByText("You pay nothing today. The first payment is in 14 days."),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Enter your card at Stripe" })).toBeDisabled();
    await askToStart(user);
    await user.click(screen.getByRole("button", { name: "Enter your card at Stripe" }));
    expect(actions.openStripe).toHaveBeenCalledWith({ plan: "team", seats: 1 }, true);
  });

  it("shows the first payment, and what further seats add to it", async () => {
    const { user } = show(trialWithCard(), actionsWith({ preview: vi.fn(trialPreview) }));
    expect(screen.getByText("Trial ends").nextElementSibling).toHaveTextContent(
      "January 24, 2027The plan goes on after that, with the first payment.",
    );
    expect(screen.getByText("First payment").nextElementSibling).toHaveTextContent(
      "$25.00 in total on January 24, 2027",
    );
    await user.click(screen.getByRole("button", { name: "One seat more" }));
    const effect = await screen.findByTestId("plan-change-effect");
    expect(effect).toHaveTextContent("Each month from January 24, 2027");
    expect(effect).toHaveTextContent("Price$0.00$40.00 plus VAT");
    expect(effect).not.toHaveTextContent("for the rest of the paid month");
    expect(screen.getByRole("button", { name: "Change now" })).toBeInTheDocument();
  });

  it("explains why a card that started another trial gives no credits", () => {
    const reason = "Your card started another trial before, and gives the trial credits once.";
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
    const { user, unmount } = show(trialWithCard());
    await user.click(screen.getByRole("button", { name: "Cancel plan" }));
    expect(screen.getByRole("dialog")).toHaveTextContent(
      "Your trial goes on until January 24, 2027, and you pay nothing.",
    );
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

describe("a payment in the page", () => {
  it("applies a paid form and says so", async () => {
    const { user, actions } = show();
    await user.click(screen.getByRole("button", { name: "Buy credits" }));
    await askToStart(user);
    await user.click(await screen.findByRole("button", { name: "Pay with cs_1_secret" }));
    expect(await screen.findByText("Paid. The credits are in your workspace")).toBeInTheDocument();
    expect(actions.finishForm).toHaveBeenCalledWith("cs_1");
    expect(screen.queryByTestId("payment-panel")).toBeNull();
    expect(screen.getByTestId("billing-status")).toHaveFocus();
  });

  it("applies a paid form again when the server did not answer", async () => {
    const finishForm = vi
      .fn<BillingActions["finishForm"]>()
      .mockRejectedValueOnce(new Error("Bad gateway"))
      .mockResolvedValueOnce({ status: "done" });
    const { user } = show({}, actionsWith({ finishForm }));
    await user.click(screen.getByRole("button", { name: "Buy credits" }));
    await askToStart(user);
    await user.click(await screen.findByRole("button", { name: "Pay with cs_1_secret" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Your purchase is complete");
    await user.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByText("Paid. The credits are in your workspace")).toBeInTheDocument();
  });

  it("shows why the form did not open", async () => {
    const openForm = vi.fn(async () => {
      throw new Error("Stripe is not available");
    });
    const { user } = show({}, actionsWith({ openForm }));
    await user.click(screen.getByRole("button", { name: "Buy credits" }));
    await askToStart(user);
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("The payment form did not open");
    expect(alert).toHaveTextContent("Stripe is not available");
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
    expect(dialog).toHaveTextContent("until February 1, 2027");
    expect(actions.cancel).not.toHaveBeenCalled();
    await user.click(within(dialog).getByRole("button", { name: "Cancel plan" }));
    expect(await screen.findByText("Your plan is cancelled")).toBeInTheDocument();
    expect(actions.cancel).toHaveBeenCalledOnce();
  });

  it("can be undone, and offers no other change until then", async () => {
    const { user, actions } = show(paying(paid({ cancelAt: PERIOD_END, nextPayment: undefined })));
    expect(screen.queryByRole("spinbutton")).toBeNull();
    expect(screen.queryByText("Next payment")).toBeNull();
    await user.click(screen.getByRole("button", { name: "Keep Team" }));
    await waitFor(() => expect(actions.keep).toHaveBeenCalledOnce());
  });

  it("a planned change can be undone", async () => {
    const { user, actions } = show(
      paying(
        paid({ seats: 3, scheduled: { plan: "team", seats: 1, amount: 2000, at: PERIOD_END } }),
      ),
    );
    expect(screen.getByText("Team · 1 seat · $20.00 a month plus VAT")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Undo change" }));
    await waitFor(() => expect(actions.keep).toHaveBeenCalledOnce());
  });
});

describe("the card", () => {
  it("is changed in the page", async () => {
    const { user, actions } = show(paying(paid()));
    await user.click(screen.getByRole("button", { name: "Change card" }));
    const panel = await screen.findByRole("region", { name: "New card" });
    expect(panel).toHaveTextContent("You pay nothing now");
    expect(panel).not.toHaveTextContent("Sold through Link");
    expect(actions.openForm).toHaveBeenCalledWith({ kind: "card" }, false);
    expect(screen.getByRole("button", { name: "Change card" })).toBeDisabled();

    await user.click(await screen.findByRole("button", { name: "Pay with cs_1_secret" }));
    expect(await screen.findByText("Your new card is saved")).toBeInTheDocument();
    expect(actions.finishForm).toHaveBeenCalledWith("cs_1");
    expect(actions.refresh).toHaveBeenCalled();
  });

  it("stays the same when the form is closed", async () => {
    const { user, actions } = show(paying(paid()));
    await user.click(screen.getByRole("button", { name: "Change card" }));
    await screen.findByRole("region", { name: "New card" });
    await user.keyboard("{Escape}");
    expect(screen.queryByTestId("payment-panel")).toBeNull();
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
    show({ ...paying(paid()), account: { subscription: paid(), editors: 1 } });
    expect(screen.getByText("Stored at Stripe")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Change card" })).toBeEnabled();
  });
});

describe("a failed payment", () => {
  const late = () => paying(paid({ status: "past_due", openInvoice: { amount: 2500 } }));

  it("can be paid again or with another card", async () => {
    const { user, actions } = show(late());
    const alert = screen.getByTestId("payment-failed");
    expect(alert).toHaveTextContent("The payment of $25.00 failed");
    expect(alert).toHaveTextContent("New monthly credits are added after the payment.");
    await user.click(within(alert).getByRole("button", { name: "Use another card" }));
    const panel = await screen.findByRole("region", { name: "New card" });
    expect(panel).toHaveTextContent("It pays the open $25.00 at once");
    expect(actions.openForm).toHaveBeenCalledWith({ kind: "card" }, false);
    await user.click(within(alert).getByRole("button", { name: "Pay $25.00" }));
    await waitFor(() => expect(actions.pay).toHaveBeenCalledOnce());
  });

  it("opens the bank's confirmation when the payment waits for it", async () => {
    const pay = vi.fn(async () => ({ status: "confirm", clientSecret: "pi_1_secret" }) as const);
    const { user, actions } = show(
      paying(paid({ status: "past_due", openInvoice: { amount: 2500, confirm: true } })),
      actionsWith({ pay }),
    );
    const alert = screen.getByTestId("payment-failed");
    expect(alert).toHaveTextContent("The payment of $25.00 needs a confirmation");
    expect(within(alert).getByRole("button", { name: "Use another card" })).toBeEnabled();
    await user.click(within(alert).getByRole("button", { name: "Confirm the payment" }));
    await waitFor(() => expect(actions.confirmWithBank).toHaveBeenCalledWith("pi_1_secret"));
    await waitFor(() => expect(screen.getByTestId("billing-status")).toHaveTextContent("Paid"));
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
    expect(screen.queryByTestId("payment-panel")).toBeNull();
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
    const { user, actions } = show({ ...paying(paid({ seats: 2 })), mode: "browser" });
    expect(screen.queryByRole("spinbutton")).toBeNull();
    expect(screen.queryByRole("button", { name: "Buy credits" })).toBeNull();
    await user.click(screen.getByRole("button", { name: "Change in the browser" }));
    expect(actions.openInBrowser).toHaveBeenCalledOnce();
  });

  it("a server without the key of the form uses the pages of Stripe", async () => {
    const { user, actions } = show({ mode: "stripe" });
    expect(screen.getByTestId("seller-note")).toBeInTheDocument();
    await askToStart(user);
    await user.click(screen.getByRole("button", { name: "Pay at Stripe" }));
    expect(actions.openStripe).toHaveBeenCalledWith({ plan: "team", seats: 1 }, true);
    expect(actions.preview).not.toHaveBeenCalled();
    expect(actions.openForm).not.toHaveBeenCalled();
  });

  it("a server without the key of the form changes the seats in the page", async () => {
    const preview = vi.fn(previewOf(paid({ seats: 2 })));
    const { user, actions } = show(
      { ...paying(paid({ seats: 2 })), mode: "stripe" },
      actionsWith({ preview }),
    );
    await user.click(screen.getByRole("button", { name: "One seat more" }));
    await askToStart(user);
    await user.click(await screen.findByRole("button", { name: "Change and pay $12.50" }));
    expect(actions.change).toHaveBeenCalledWith(expect.objectContaining({ seats: 3 }), true);
    expect(actions.openStripe).not.toHaveBeenCalled();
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
    expect(screen.queryByRole("spinbutton")).toBeNull();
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

  it("is offered for each purchase until its last day", () => {
    show({ ...paying(paid({ seats: 3 })), purchases, user: mika });
    const section = within(screen.getByRole("region", { name: "Withdraw from a purchase" }));
    expect(section.getAllByRole("term").map((term) => term.textContent)).toEqual([
      "500K credits",
      "1 added seat",
      "Team, 2 seats",
    ]);
    expect(section.getByText("You can withdraw until January 18, 2027")).toBeInTheDocument();
    expect(section.getAllByText("Withdraw from purchase")).toHaveLength(3);
  });

  it("shows the money and the address, and needs a confirmation", async () => {
    const { user, actions } = show({ ...paying(paid({ seats: 3 })), purchases, user: mika });
    await user.click(screen.getByRole("button", { name: "Withdraw from purchase: Team, 2 seats" }));
    const dialog = within(await screen.findByRole("dialog"));
    const row = (name: string) => dialog.getByText(name).nextElementSibling;
    expect(row("You paid")).toHaveTextContent("$50.00");
    expect(row("Used credits")).toHaveTextContent("-$12.501.5M credits of this purchase");
    expect(row("You get back")).toHaveTextContent("$37.50");
    expect(dialog.getByText("Mika Aaltonen")).toBeInTheDocument();
    expect(dialog.getByText("mika@acme.example")).toBeInTheDocument();
    expect(dialog.getByText(/The workspace is read-only until you subscribe again/)).toBeVisible();
    expect(actions.withdraw).not.toHaveBeenCalled();

    await user.click(dialog.getByRole("button", { name: "Confirm withdrawal" }));
    expect(actions.withdraw).toHaveBeenCalledWith("in_2");
    expect(await screen.findByRole("status")).toHaveTextContent(
      "You have withdrawn from the purchase. You get an email that confirms it.",
    );
    expect(actions.refresh).toHaveBeenCalled();
  });

  it("shows one amount when no credits are used", async () => {
    const { user } = show({ ...paying(paid({ seats: 3 })), purchases, user: mika });
    await user.click(screen.getByRole("button", { name: /1 added seat/ }));
    const dialog = within(await screen.findByRole("dialog"));
    expect(dialog.getByText("$16.13")).toBeInTheDocument();
    expect(dialog.queryByText("Used credits")).toBeNull();
  });

  it("says when the money follows later", async () => {
    const actions = actionsWith({ withdraw: vi.fn(async () => "received" as const) });
    const { user } = show({ ...paying(paid()), purchases: [purchases[0]], user: mika }, actions);
    await user.click(screen.getByRole("button", { name: /500K credits/ }));
    await user.click(await screen.findByRole("button", { name: "Confirm withdrawal" }));
    expect(await screen.findByRole("status")).toHaveTextContent(
      "The rest of your money follows later",
    );
  });

  it("shows no amount for a trial", async () => {
    const { user } = show({ ...trialWithCard(), purchases: [trialPurchase], user: mika });
    await user.click(screen.getByRole("button", { name: /Trial of Team/ }));
    const dialog = within(await screen.findByRole("dialog"));
    expect(dialog.getByText(/Your trial ends now/)).toBeVisible();
    expect(dialog.queryByText("You get back")).toBeNull();
  });

  it.each(["stripe", "browser"] as const)("is there in the mode %s", (mode) => {
    show({ ...paying(paid()), purchases, mode });
    expect(screen.getAllByText("Withdraw from purchase")).toHaveLength(3);
  });

  it("is not there without a purchase", () => {
    show({ ...paying(paid()), purchases: [] });
    expect(screen.queryByText("Withdraw from a purchase")).toBeNull();
  });
});
