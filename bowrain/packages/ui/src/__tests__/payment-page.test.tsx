import { describe, it, expect, vi, afterEach } from "vite-plus/test";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { PaymentOutcome } from "@neokapi/bowrain-client";
import {
  PaymentPage,
  boughtWith,
  type Order,
  type PaymentPageProps,
} from "../components/billing/PaymentPage";
import type { PaymentFormProps } from "../components/billing/PaymentSteps";
import { cardAppearance } from "../components/billing/cardLook";
import { formLook } from "../components/billing/formLook";
import {
  planPreview,
  plans,
  pro,
  team as teamPlan,
  trialPreview,
} from "../stories/billing/billingFixtures";

const trial: Order = {
  kind: "plan",
  plan: teamPlan,
  preview: await trialPreview("team"),
};
const team: Order = {
  kind: "plan",
  plan: teamPlan,
  preview: await planPreview("team"),
};
const credits: Order = { kind: "credit_pack", pack: plans.credit_pack };

/** A form with one button in place of Stripe's fields. */
function OneButtonForm({ clientSecret, onPaid }: PaymentFormProps) {
  return (
    <button type="button" onClick={onPaid}>
      Pay with {clientSecret}
    </button>
  );
}

function show(order: Order, more: Partial<PaymentPageProps> = {}) {
  const calls = {
    open: vi.fn(async () => ({ id: "cs_1", clientSecret: "cs_1_secret" })),
    finish: vi.fn(async (): Promise<PaymentOutcome> => ({ status: "done" })),
    onFinished: vi.fn(),
    onBack: vi.fn(),
  };
  render(
    <PaymentPage
      order={order}
      publishableKey="pk_test_1"
      Form={OneButtonForm}
      {...calls}
      {...more}
    />,
  );
  return { user: userEvent.setup(), ...calls };
}

const startNow = () => screen.getByRole("checkbox", { name: /^Start right away/ });
const pay = () => screen.findByRole("button", { name: "Pay with cs_1_secret" });

describe("the payment page", () => {
  it("shows a trial with nothing to pay today, and the first payment with its day", () => {
    show(trial);
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Start your trial");
    const summary = screen.getByTestId("order-summary");
    expect(summary).toHaveTextContent("TeamEveryone included");
    expect(summary).toHaveTextContent(
      "Today$0.00From January 24, 2027$49.00 a month plus VATCancel before then and pay nothing",
    );
    expect(summary).toHaveTextContent("AI credits today200KAI credits each month2M");
    expect(summary).toHaveTextContent("Payment and receiptLink, a company of Stripe");
  });

  it("shows a plan with its price today and each month", () => {
    show(team);
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Subscribe to Team");
    expect(screen.getByTestId("order-summary")).toHaveTextContent(
      "Today$49.00 plus VATEach month$49.00 plus VAT",
    );
  });

  it("shows the plan that was chosen, and leads to the others", async () => {
    const onOtherPlan = vi.fn();
    const { user } = show(
      { kind: "plan", plan: pro, preview: await planPreview("pro") },
      { onOtherPlan },
    );
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Subscribe to Pro");
    const summary = screen.getByTestId("order-summary");
    expect(summary).toHaveTextContent("Pro1 person");
    expect(summary).toHaveTextContent("Today$9.00 plus VATEach month$9.00 plus VAT");
    expect(summary).toHaveTextContent("AI credits each month300K");
    await user.click(screen.getByRole("button", { name: "Choose another plan" }));
    expect(onOtherPlan).toHaveBeenCalledOnce();
  });

  it("has no way to another plan when there is none", () => {
    show(team);
    expect(screen.queryByRole("button", { name: "Choose another plan" })).toBeNull();
  });

  it("shows a credit pack as one payment", () => {
    show(credits);
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Buy credits");
    expect(screen.getByTestId("order-summary")).toHaveTextContent(
      "AI credits1MToday$15.00 plus VATOne paymentExpiryNever",
    );
  });

  it("opens the form after the person has asked for an immediate start", async () => {
    const { user, open } = show(trial);
    expect(startNow()).not.toBeChecked();
    expect(screen.getByText(/to continue$/)).toBeInTheDocument();
    expect(open).not.toHaveBeenCalled();
    await user.click(startNow());
    expect(await pay()).toBeVisible();
    expect(open).toHaveBeenCalledExactlyOnceWith({ background: undefined, language: "en" });
    expect(screen.queryByText(/to continue$/)).toBeNull();
    // Without the request, the form is gone.
    await user.click(startNow());
    expect(screen.queryByRole("button", { name: "Pay with cs_1_secret" })).toBeNull();
  });

  it("applies the paid form, and cannot be left meanwhile", async () => {
    let answer: (outcome: PaymentOutcome) => void = () => {};
    const finish = vi.fn(() => new Promise<PaymentOutcome>((resolve) => (answer = resolve)));
    const { user, onFinished } = show(trial, { finish });
    await user.click(startNow());
    await user.click(await pay());
    expect(finish).toHaveBeenCalledExactlyOnceWith("cs_1");
    expect(screen.getByRole("button", { name: "Back to Billing" })).toBeDisabled();
    expect(screen.queryByRole("checkbox")).toBeNull();
    answer({ status: "done" });
    await waitFor(() => expect(onFinished).toHaveBeenCalledExactlyOnceWith({ status: "done" }));
  });

  it("applies the paid form again when the server did not answer", async () => {
    const finish = vi
      .fn<PaymentPageProps["finish"]>()
      .mockRejectedValueOnce(new Error("Bad gateway"))
      .mockResolvedValueOnce({ status: "done" });
    const { user, open, onFinished } = show(credits, { finish });
    await user.click(startNow());
    await user.click(await pay());
    expect(await screen.findByRole("alert")).toHaveTextContent("Your purchase is complete");
    await user.click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() => expect(onFinished).toHaveBeenCalledOnce());
    expect(open).toHaveBeenCalledOnce();
  });

  it("shows why the form did not open, and opens it again", async () => {
    const open = vi
      .fn<PaymentPageProps["open"]>()
      .mockRejectedValueOnce(new Error("Stripe is not available"))
      .mockResolvedValueOnce({ id: "cs_1", clientSecret: "cs_1_secret" });
    const { user } = show(trial, { open });
    await user.click(startNow());
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("The payment form did not open");
    expect(alert).toHaveTextContent("Stripe is not available");
    await user.click(screen.getByRole("button", { name: "Try again" }));
    expect(await pay()).toBeVisible();
  });

  it("leads back to Billing", async () => {
    const { user, onBack } = show(trial);
    await user.click(screen.getByRole("button", { name: "Back to Billing" }));
    expect(onBack).toHaveBeenCalledOnce();
  });

  it("has the number of a test card in test mode only", () => {
    show(trial, { testMode: true });
    expect(screen.getByTestId("billing-test-mode")).toHaveTextContent("4242 4242 4242 4242");
  });

  it("tells Billing what was bought", () => {
    expect([trial, team, credits].map(boughtWith)).toEqual(["trial", "plan", "credit_pack"]);
  });
});

describe("the look of the form", () => {
  afterEach(() => vi.restoreAllMocks());

  /** A canvas that knows the colors of the test. */
  function colors(known: Record<string, number[]>) {
    let fill = "";
    vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockReturnValue({
      set fillStyle(color: string) {
        fill = color;
      },
      fillRect() {},
      getImageData: () => ({ data: known[fill] ?? [0, 0, 0, 0] }),
    } as unknown as CanvasRenderingContext2D);
  }

  it("has the color of the nearest element with a background", () => {
    colors({ "rgb(15, 17, 23)": [15, 17, 23, 255] });
    render(
      <div style={{ backgroundColor: "rgb(15, 17, 23)" }}>
        <div style={{ backgroundColor: "rgba(255, 255, 255, 0.1)" }}>
          <p>Place</p>
        </div>
      </div>,
    );
    expect(formLook(screen.getByText("Place"))).toEqual({ background: "#0f1117", language: "en" });
  });

  it("has the colors, the radius and the theme of the page in the fields for a card", () => {
    colors({
      "oklch(1 0 0)": [255, 255, 255, 255],
      "oklch(0.5 0.1 250)": [0, 99, 177, 255],
    });
    render(
      <div className="dark">
        <p
          style={
            {
              "--background": "oklch(1 0 0)",
              "--primary": "oklch(0.5 0.1 250)",
              "--ring": "oklch(0.5 0.1 250)",
              "--radius": "0.5rem",
              fontFamily: "Inter, sans-serif",
            } as React.CSSProperties
          }
        >
          Place
        </p>
      </div>,
    );
    expect(cardAppearance(screen.getByText("Place"))).toEqual({
      theme: "night",
      variables: {
        fontFamily: "Inter, sans-serif",
        fontSizeBase: "14px",
        borderRadius: "8px",
        colorPrimary: "#0063b1",
        colorBackground: "#ffffff",
        inputBoxShadow: "none",
        inputFocusColorBorder: "#0063b1",
        inputFocusBoxShadow: "0 0 0 3px #0063b180",
      },
    });
  });

  it("has no color when the page has none", () => {
    colors({});
    render(<p>Place</p>);
    expect(formLook(screen.getByText("Place")).background).toBeUndefined();
    expect(formLook(null).background).toBeUndefined();
  });
});
