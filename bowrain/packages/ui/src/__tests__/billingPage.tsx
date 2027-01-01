import { expect, vi } from "vite-plus/test";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { PaymentOutcome, WithdrawalStatus } from "@neokapi/bowrain-client";
import {
  BillingView,
  type BillingActions,
  type BillingViewProps,
} from "../components/billing/BillingView";
import type { PaymentFormProps } from "../components/billing/PaymentSteps";
import { ApiError } from "../errors";
import { account, changePreview, overview, paid, plans } from "../stories/billing/billingFixtures";

// What the tests of the Billing page share.

export const done = async (): Promise<PaymentOutcome> => ({ status: "done" });

export function actionsWith(more: Partial<BillingActions> = {}) {
  return {
    preview: vi.fn(changePreview),
    change: vi.fn(done),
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
    openPeople: vi.fn(),
    ...more,
  };
}

/** A form with one button in place of Stripe's fields. */
export function OneButtonForm({ clientSecret, onPaid }: PaymentFormProps) {
  return (
    <button type="button" onClick={onPaid}>
      Pay with {clientSecret}
    </button>
  );
}

/** Asks for an immediate start, without which nothing is for sale. */
export async function askToStart(user: ReturnType<typeof userEvent.setup>) {
  const box = await screen.findByRole("checkbox", { name: /^Start right away/ });
  expect(box).not.toBeChecked();
  await user.click(box);
}

export const inTrial = overview("team", {
  status: "trialing",
  trialEndsAt: "2027-01-24T09:00:00Z",
});

export function show(props: Partial<BillingViewProps> = {}, actions = actionsWith()) {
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
export function paying(subscription: ReturnType<typeof paid>) {
  return {
    overview: overview(subscription.plan, { status: subscription.status }),
    account: account(subscription),
  };
}

export const refusal = (
  status: number,
  body: { error: string; message?: string; code?: string } & Record<string, unknown>,
) =>
  new ApiError({
    message: body.error,
    status,
    code: body.error,
    body,
    bodyText: JSON.stringify(body),
  });
