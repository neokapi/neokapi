import { describe, it, expect, vi } from "vite-plus/test";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { PaymentOutcome } from "@neokapi/bowrain-client";
import {
  BillingView,
  type BillingActions,
  type BillingViewProps,
} from "../components/billing/BillingView";
import type { PaymentFormProps } from "../components/billing/PaymentPanel";
import { ApiError } from "../errors";
import {
  PERIOD_END,
  account,
  invoices,
  norwegian,
  overview,
  paid,
  plans,
  plansWithVat,
  previewOf,
} from "../stories/billing/billingFixtures";

const done = async (): Promise<PaymentOutcome> => ({ status: "done" });

function actionsWith(more: Partial<BillingActions> = {}) {
  return {
    preview: vi.fn(previewOf()),
    change: vi.fn(done),
    cancel: vi.fn(done),
    keep: vi.fn(done),
    pay: vi.fn(done),
    openForm: vi.fn(async () => ({ id: "cs_1", clientSecret: "cs_1_secret" })),
    finishForm: vi.fn(done),
    saveDetails: vi.fn(async () => {}),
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

function show(props: Partial<BillingViewProps> = {}, actions = actionsWith()) {
  const user = userEvent.setup();
  render(
    <BillingView
      overview={overview("free")}
      plans={plans}
      mode="page"
      account={account(undefined, 1)}
      actions={actions}
      PaymentForm={OneButtonForm}
      {...props}
    />,
  );
  return { user, actions };
}

/** The props and the actions of a workspace that pays for `subscription`. */
function paying(subscription: ReturnType<typeof paid>, custodians = 1) {
  return {
    overview: overview(subscription.plan as "pro" | "team", { status: subscription.status }),
    account: account(subscription, custodians),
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
    show(paying(paid("team", { seats: 3 }), 2));
    expect(screen.getByText("$60 a month")).toBeInTheDocument();
    expect(screen.getByText("2 of 3 taken")).toBeInTheDocument();
    expect(screen.getByText("February 1, 2027 · $60.00")).toBeInTheDocument();
    expect(screen.getByText("4242")).toBeInTheDocument();
  });

  it("shows no seats on a plan with one price", () => {
    show(paying(paid("pro")));
    expect(screen.queryByText(/of 1 taken/)).toBeNull();
  });

  it("lists the invoices with their PDF", () => {
    show({ ...paying(paid("pro")), invoices });
    expect(screen.getByRole("link", { name: "PDF of invoice BWR-0002" })).toHaveAttribute(
      "href",
      "https://pay.stripe.com/invoice/in_2/pdf",
    );
    expect(screen.getByText("$19.84")).toBeInTheDocument();
  });
});

describe("a change of the plan", () => {
  const team = () => paid("team", { seats: 2 });

  it("shows its price before the owner confirms it, and changes by that preview", async () => {
    const actions = actionsWith({ preview: vi.fn(previewOf(team())) });
    const { user } = show(paying(team()), actions);
    expect(screen.queryByTestId("plan-change-effect")).toBeNull();

    await user.click(screen.getByRole("button", { name: "One seat more" }));
    const confirm = await screen.findByRole("button", { name: "Change and pay $10.00" });
    const effect = screen.getByTestId("plan-change-effect");
    expect(effect).toHaveTextContent("Due today$10.00");
    expect(effect).toHaveTextContent("New monthly amount$60.00");
    expect(effect).toHaveTextContent("StartsNow");
    expect(actions.change).not.toHaveBeenCalled();

    await user.click(confirm);
    expect(actions.change).toHaveBeenCalledWith(
      expect.objectContaining({
        plan: "team",
        seats: 3,
        dueNow: 1000,
        prorationDate: 1_800_000_000,
      }),
    );
    expect(await screen.findByText("You are on Team")).toBeInTheDocument();
    expect(screen.getByTestId("billing-status")).toHaveFocus();
  });

  it("starts fewer seats at the end of the paid period", async () => {
    const { user } = show(paying(team(), 2), actionsWith({ preview: vi.fn(previewOf(team())) }));
    await user.click(screen.getByRole("button", { name: "One seat less" }));
    expect(await screen.findByRole("button", { name: "Change on February 1, 2027" })).toBeEnabled();
    expect(screen.getByText(/Your custodians keep their permissions/)).toBeInTheDocument();
  });

  it("keeps the seats within the limit of the plan", async () => {
    const { user } = show(paying(paid("team", { seats: 5 })));
    expect(screen.getByRole("button", { name: "One seat more" })).toBeDisabled();
    const field = screen.getByRole("spinbutton", { name: "Custodian seats" });
    await user.clear(field);
    await user.type(field, "9");
    await user.tab();
    expect(field).toHaveValue(5);
  });

  it("needs a seat for each custodian on the first purchase of Team", async () => {
    const { user } = show({ account: account(undefined, 3) });
    await user.click(screen.getByRole("radio", { name: /Team/ }));
    expect(screen.getByRole("spinbutton", { name: "Custodian seats" })).toHaveValue(3);
    expect(screen.getByRole("button", { name: "One seat less" })).toBeDisabled();
  });

  it("starts with the smallest number of seats that the server sells", async () => {
    const fromTwo = plans.plans.map((p) => (p.per_seat ? { ...p, min_seats: 2 } : p));
    const { user, actions } = show({ plans: { ...plans, plans: fromTwo } });
    await user.click(screen.getByRole("radio", { name: /Team/ }));
    expect(screen.getByRole("button", { name: "One seat less" })).toBeDisabled();
    expect(screen.getByText(/at least 2/)).toBeInTheDocument();
    await waitFor(() => expect(actions.preview).toHaveBeenCalledWith({ plan: "team", seats: 2 }));
  });

  it("opens the confirmation of the bank, and waits for the payment after it", async () => {
    const actions = actionsWith({
      preview: vi.fn(previewOf(team())),
      change: vi.fn(async () => ({ status: "confirm" as const, clientSecret: "pi_1_secret" })),
    });
    const { user } = show(paying(team()), actions);
    await user.click(screen.getByRole("button", { name: "One seat more" }));
    await user.click(await screen.findByRole("button", { name: /Change and pay/ }));
    await screen.findByText("You are on Team");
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
    await user.click(await screen.findByRole("button", { name: /Change and pay/ }));
    expect(await screen.findByText(/The payment is not complete yet/)).toBeInTheDocument();
    expect(screen.queryByText("You are on Team")).toBeNull();
  });
});

describe("VAT", () => {
  const team = () =>
    paid("team", { seats: 3, nextPayment: { at: PERIOD_END, amount: 7500, tax: 1500 } });

  function withVat(vat = true, details = norwegian) {
    const page = paying(team(), 2);
    return {
      props: { ...page, plans: plansWithVat, account: { ...page.account, details }, invoices },
      actions: actionsWith({ preview: vi.fn(previewOf(team(), vat)) }),
    };
  }
  const rows = () =>
    within(screen.getByTestId("plan-change-effect"))
      .getAllByRole("row")
      .map((row) =>
        within(row)
          .getAllByRole("cell")
          .map((cell) => cell.textContent),
      );

  it("is on a row of its own, today and each month", async () => {
    const { props, actions } = withVat();
    const { user } = show(props, actions);
    expect(screen.getByText("$60 a month excl. VAT")).toBeInTheDocument();
    expect(screen.getByText("February 1, 2027 · $75.00 incl. VAT")).toBeInTheDocument();
    expect(screen.getByRole("columnheader", { name: "Total incl. VAT" })).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "One seat more" }));
    expect(
      await screen.findByRole("button", { name: "Change and pay $12.50" }),
    ).toBeInTheDocument();
    const effect = screen.getByTestId("plan-change-effect");
    expect(effect).toHaveTextContent("Amount$10.00$80.00");
    expect(effect).toHaveTextContent("VAT$2.50$20.00");
    expect(effect).toHaveTextContent("Total$12.50$100.00");
    expect(rows()).toHaveLength(4);
  });

  it("has a row for a credit that pays a part", async () => {
    const { props } = withVat();
    const { user } = show(
      props,
      actionsWith({
        preview: vi.fn(async (choice) => {
          const preview = await previewOf(team(), true)(choice);
          return { ...preview, creditUsed: 250, dueNow: 1000 };
        }),
      }),
    );
    await user.click(screen.getByRole("button", { name: "One seat more" }));
    await screen.findByRole("button", { name: "Change and pay $10.00" });
    const effect = screen.getByTestId("plan-change-effect");
    expect(effect).toHaveTextContent("Amount$10.00$80.00");
    expect(effect).toHaveTextContent("VAT$2.50$20.00");
    expect(effect).toHaveTextContent("Your credit-$2.50");
    expect(effect).toHaveTextContent("Total$10.00$100.00");
  });

  it("has only the monthly amount for a change that starts later", async () => {
    const { props, actions } = withVat();
    const { user } = show(props, actions);
    await user.click(screen.getByRole("button", { name: "One seat less" }));
    await screen.findByRole("button", { name: "Change on February 1, 2027" });
    const effect = screen.getByTestId("plan-change-effect");
    expect(effect).toHaveTextContent("Amount$40.00VAT$10.00Total$50.00");
    expect(effect).toHaveTextContent("Due today$0.00");
  });

  it("is zero for a customer abroad", async () => {
    const { props, actions } = withVat(false);
    const { user } = show(props, actions);
    await user.click(screen.getByRole("button", { name: "One seat more" }));
    await screen.findByRole("button", { name: "Change and pay $10.00" });
    expect(screen.getByTestId("plan-change-effect")).toHaveTextContent("VAT$0.00$0.00");
  });

  it("is in the payment form when the address is not known", async () => {
    const { user } = show(
      { plans: plansWithVat },
      actionsWith({ preview: vi.fn(previewOf(undefined, "unknown")) }),
    );
    await user.click(screen.getByRole("radio", { name: /Team/ }));
    await user.click(await screen.findByRole("button", { name: "Continue to payment" }));
    expect(screen.getByText("1 seat · $20.00 a month excl. VAT")).toBeInTheDocument();
  });

  it("is nowhere on a server that adds none", async () => {
    const { user } = show(
      { ...paying(paid("team", { seats: 3 }), 2), invoices },
      actionsWith({ preview: vi.fn(previewOf(paid("team", { seats: 3 }))) }),
    );
    await user.click(screen.getByRole("button", { name: "One seat more" }));
    await screen.findByRole("button", { name: "Change and pay $10.00" });
    expect(screen.queryByText(/VAT|Billing details/)).toBeNull();
  });
});

describe("the billing details", () => {
  const team = () => paid("team", { seats: 3 });
  const page = (details = norwegian) => {
    const props = paying(team(), 2);
    return { ...props, plans: plansWithVat, account: { ...props.account, details } };
  };
  const unknown = {
    ...norwegian,
    address: { ...norwegian.address, line1: "", postalCode: "", city: "", country: "" },
    addressNeeded: true,
  };
  const addressNeeded = refusal(409, { error: "address_needed", message: "add the address" });

  it("are shown, and changed in a form", async () => {
    const { user, actions } = show(page());
    expect(screen.getByTestId("billing-details")).toHaveTextContent(
      "Fjord ASBryggen 2, 5003 Bergen, NorwayTax number 987654321MVA",
    );
    await user.click(screen.getByRole("button", { name: "Edit billing details" }));
    const form = within(screen.getByRole("dialog", { name: "Billing details" }));
    await user.clear(form.getByLabelText("Company name"));
    await user.type(form.getByLabelText("Company name"), " Fluss GmbH ");
    await user.selectOptions(form.getByLabelText("Country"), "Germany");
    await user.click(form.getByRole("button", { name: "Save" }));

    expect(actions.saveDetails).toHaveBeenCalledWith({
      name: "Fluss GmbH",
      address: { ...norwegian.address, country: "DE" },
      taxNumber: "987654321MVA",
    });
    expect(await screen.findByText("Your billing details are saved")).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(actions.refresh).toHaveBeenCalled();
  });

  it("stay in the form with the reason when they are not correct", async () => {
    const saveDetails = vi.fn(async () => {
      throw refusal(400, { error: "the tax number is not correct" });
    });
    const { user } = show(page(), actionsWith({ saveDetails }));
    await user.click(screen.getByRole("button", { name: "Edit billing details" }));
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByText(/The tax number is not correct/)).toBeInTheDocument();
    expect(screen.getByLabelText("Company name")).toHaveValue("Fjord AS");
    expect(screen.getByRole("button", { name: "Save" })).toBeEnabled();
  });

  it("are needed for the price of a change, which is then read again", async () => {
    const preview = vi.fn(previewOf(team(), true)).mockRejectedValueOnce(addressNeeded);
    const { user } = show(page(unknown), actionsWith({ preview }));
    await user.click(screen.getByRole("button", { name: "One seat more" }));
    const needed = within(await screen.findByTestId("address-needed"));
    await user.click(needed.getByRole("button", { name: "Add address" }));

    const form = within(screen.getByRole("dialog"));
    await user.selectOptions(form.getByLabelText("Country"), "Norway");
    await user.type(form.getByLabelText("Address"), "Bryggen 2");
    await user.click(form.getByRole("button", { name: "Save" }));
    expect(
      await screen.findByRole("button", { name: "Change and pay $12.50" }),
    ).toBeInTheDocument();
  });

  it("are opened when the change itself needs the address", async () => {
    const change = vi.fn(async () => {
      throw addressNeeded;
    });
    const { user } = show(page(), actionsWith({ change, preview: vi.fn(previewOf(team(), true)) }));
    await user.click(screen.getByRole("button", { name: "One seat more" }));
    await user.click(await screen.findByRole("button", { name: "Change and pay $12.50" }));
    expect(await screen.findByRole("dialog", { name: "Billing details" })).toBeInTheDocument();
  });
});

describe("a payment in the page", () => {
  it("opens the form for the plan, and moves the focus into it and back", async () => {
    const { user, actions } = show();
    await user.click(screen.getByRole("radio", { name: /Pro/ }));
    const subscribe = await screen.findByRole("button", { name: "Subscribe for $25.00" });
    await user.click(subscribe);

    const panel = await screen.findByRole("region", { name: "Subscribe to Pro" });
    expect(panel).toHaveFocus();
    expect(actions.openForm).toHaveBeenCalledWith({ kind: "plan", plan: "pro", seats: 1 });

    await user.keyboard("{Escape}");
    expect(screen.queryByRole("region", { name: "Subscribe to Pro" })).toBeNull();
    expect(screen.getByRole("button", { name: "Subscribe for $25.00" })).toHaveFocus();
    expect(actions.finishForm).not.toHaveBeenCalled();
  });

  it("applies a paid form and says so", async () => {
    const { user, actions } = show();
    await user.click(screen.getByRole("button", { name: "Buy credits" }));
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
    await user.click(await screen.findByRole("button", { name: "Pay with cs_1_secret" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("The payment is complete");
    await user.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByText("Paid. The credits are in your workspace")).toBeInTheDocument();
  });

  it("shows why the form did not open", async () => {
    const openForm = vi.fn(async () => {
      throw new Error("Stripe is not available");
    });
    const { user } = show({}, actionsWith({ openForm }));
    await user.click(screen.getByRole("button", { name: "Buy credits" }));
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("The payment form did not open");
    expect(alert).toHaveTextContent("Stripe is not available");
  });

  it("finishes the form that a bank sent the owner back from, once", async () => {
    const { actions } = show({ returnedForm: "cs_9" });
    expect(await screen.findByText("The payment is complete")).toBeInTheDocument();
    expect(actions.finishForm).toHaveBeenCalledOnce();
    expect(actions.finishForm).toHaveBeenCalledWith("cs_9");
  });
});

describe("the end of a plan", () => {
  it("is confirmed in a dialog with its date", async () => {
    const { user, actions } = show(paying(paid("pro")));
    await user.click(screen.getByRole("button", { name: "Cancel plan" }));
    const dialog = await screen.findByRole("dialog", { name: "Cancel Pro?" });
    expect(dialog).toHaveTextContent("until February 1, 2027");
    expect(actions.cancel).not.toHaveBeenCalled();
    await user.click(within(dialog).getByRole("button", { name: "Cancel plan" }));
    expect(await screen.findByText("Your plan is cancelled")).toBeInTheDocument();
    expect(actions.cancel).toHaveBeenCalledOnce();
  });

  it("can be undone, and offers no other change until then", async () => {
    const { user, actions } = show(
      paying(paid("pro", { cancelAt: PERIOD_END, nextPayment: undefined })),
    );
    expect(screen.queryByRole("radio")).toBeNull();
    expect(screen.queryByText("Next payment")).toBeNull();
    await user.click(screen.getByRole("button", { name: "Keep Pro" }));
    await waitFor(() => expect(actions.keep).toHaveBeenCalledOnce());
  });

  it("a planned change can be undone", async () => {
    const { user, actions } = show(
      paying(
        paid("team", {
          seats: 3,
          scheduled: { plan: "pro", seats: 1, amount: 2500, at: PERIOD_END },
        }),
      ),
    );
    expect(screen.getByText("Pro · $25.00 a month")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Undo change" }));
    await waitFor(() => expect(actions.keep).toHaveBeenCalledOnce());
  });
});

describe("a failed payment", () => {
  const late = () => paying(paid("pro", { status: "past_due", openInvoice: { amount: 2500 } }));

  it("can be paid again or with another card", async () => {
    const { user, actions } = show(late());
    const alert = screen.getByTestId("payment-failed");
    expect(alert).toHaveTextContent("The payment of $25.00 failed");
    await user.click(within(alert).getByRole("button", { name: "Use another card" }));
    await screen.findByRole("region", { name: "New card" });
    expect(actions.openForm).toHaveBeenCalledWith({ kind: "card" });
    await user.keyboard("{Escape}");
    await user.click(within(alert).getByRole("button", { name: "Pay $25.00" }));
    await waitFor(() => expect(actions.pay).toHaveBeenCalledOnce());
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
    const { user, actions } = show({ ...paying(paid("team", { seats: 2 })), mode: "browser" });
    expect(screen.queryByRole("radio")).toBeNull();
    expect(screen.queryByRole("button", { name: "Buy credits" })).toBeNull();
    await user.click(screen.getByRole("button", { name: "Change in the browser" }));
    expect(actions.openInBrowser).toHaveBeenCalledOnce();
  });

  it("a server without the key of the form uses the pages of Stripe", async () => {
    const { user, actions } = show({ mode: "stripe" });
    await user.click(screen.getByRole("radio", { name: /Pro/ }));
    await user.click(screen.getByRole("button", { name: "Pay at Stripe" }));
    expect(actions.openStripe).toHaveBeenCalledWith({ plan: "pro", seats: 1 });
    expect(actions.preview).not.toHaveBeenCalled();
    expect(actions.openForm).not.toHaveBeenCalled();
  });

  it("a server that sells no plans offers none", () => {
    show({ mode: "unsold", account: undefined });
    expect(screen.getByText("This server sells no plans")).toBeInTheDocument();
    expect(screen.queryByRole("radio")).toBeNull();
    expect(screen.queryAllByRole("button")).toEqual([]);
  });

  it("does not load Stripe before a payment form opens", () => {
    show(paying(paid("pro")));
    expect(document.querySelector('script[src*="stripe.com"]')).toBeNull();
  });
});
