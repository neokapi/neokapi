import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { act, screen, waitFor, within } from "@testing-library/react";
import type { Appearance, StripeCheckoutElementsSdkOptions } from "@stripe/stripe-js";
import { paid, plans } from "../stories/billing/billingFixtures";
import { actionsWith, paying, show } from "./billingPage";

// Stripe.js comes from js.stripe.com, so a test has a stand-in for it. The form, the
// dialog and the Billing page are the real ones.

type Confirmed = { type: "success" } | { type: "error"; error: { message: string } };

const stripe = vi.hoisted(() => ({
  confirm: vi.fn<(args: object) => Promise<unknown>>(),
  sessions: [] as unknown[],
  looks: [] as unknown[],
  loadError: undefined as string | undefined,
  destroyed: 0,
}));

vi.mock("@stripe/stripe-js/pure", () => ({
  loadStripe: async () => ({
    initCheckoutElementsSdk: (options: StripeCheckoutElementsSdkOptions) => {
      stripe.sessions.push(options);
      return {
        changeAppearance: (look: Appearance) => stripe.looks.push(look),
        loadActions: async () =>
          stripe.loadError === undefined
            ? { type: "success", actions: { confirm: stripe.confirm } }
            : { type: "error", error: { message: stripe.loadError, code: null } },
        createPaymentElement: () => {
          const on: Record<string, () => void> = {};
          return {
            on: (event: string, handler: () => void) => void (on[event] = handler),
            mount: (place: HTMLElement) => {
              place.append(
                Object.assign(document.createElement("input"), { title: "Card number" }),
              );
              on.ready();
            },
            destroy: () => void stripe.destroyed++,
          };
        },
      };
    },
  }),
}));

beforeEach(() => {
  stripe.confirm.mockReset().mockResolvedValue({ type: "success" } satisfies Confirmed);
  Object.assign(stripe, { sessions: [], looks: [], loadError: undefined, destroyed: 0 });
});

afterEach(() => document.documentElement.classList.remove("dark"));

const rejects = (message: string): Confirmed => ({ type: "error", error: { message } });

/** Opens the form for a new card on Billing, and waits for the fields. */
async function openCard(actions = actionsWith()) {
  const { user } = show(
    {
      ...paying(paid()),
      plans: { ...plans, publishable_key: "pk_test_1" },
      PaymentForm: undefined,
    },
    actions,
  );
  await user.click(screen.getByRole("button", { name: "Change card" }));
  const dialog = within(await screen.findByRole("dialog", { name: "New card" }));
  return { user, actions, dialog, save: () => dialog.findByRole("button", { name: "Save card" }) };
}

describe("the form for a new card", () => {
  it("has the fields of Stripe for the session of the server, and saves the card", async () => {
    const { user, actions, dialog, save } = await openCard();
    await user.click(await save());
    expect(await screen.findByText("Your new card is saved")).toBeInTheDocument();
    expect(stripe.sessions).toEqual([expect.objectContaining({ clientSecret: "cs_1_secret" })]);
    expect(stripe.confirm).toHaveBeenCalledExactlyOnceWith({ redirect: "if_required" });
    expect(actions.finishForm).toHaveBeenCalledExactlyOnceWith("cs_1");
    expect(dialog.queryByRole("alert")).toBeNull();
    await waitFor(() => expect(stripe.destroyed).toBe(1));
  });

  it("shows why a card was declined, and takes the next one in the same form", async () => {
    stripe.confirm.mockResolvedValueOnce(rejects("Your card was declined."));
    const { user, actions, dialog, save } = await openCard();
    await user.click(await save());
    expect(await dialog.findByRole("alert")).toHaveTextContent("Your card was declined.");
    expect(dialog.getByTitle("Card number")).toBeInTheDocument();
    expect(actions.finishForm).not.toHaveBeenCalled();

    await user.click(await save());
    expect(await screen.findByText("Your new card is saved")).toBeInTheDocument();
    expect(actions.openCardForm).toHaveBeenCalledOnce();
    expect(actions.finishForm).toHaveBeenCalledExactlyOnceWith("cs_1");
  });

  it("stays open during the confirmation of the bank, and after it was cancelled", async () => {
    let answer: (result: Confirmed) => void = () => {};
    stripe.confirm.mockReturnValueOnce(new Promise<Confirmed>((resolve) => (answer = resolve)));
    const { user, actions, dialog, save } = await openCard();
    await user.click(await save());
    expect(await save()).toHaveAttribute("aria-disabled", "true");
    await user.click(await save());
    expect(stripe.confirm).toHaveBeenCalledOnce();
    expect(dialog.getByRole("button", { name: "Close" })).toBeDisabled();
    await user.keyboard("{Escape}");
    expect(screen.getByTestId("card-dialog")).toBeInTheDocument();

    const why = "We are unable to authenticate your payment method.";
    await act(async () => answer(rejects(why)));
    expect(dialog.getByRole("alert")).toHaveTextContent(why);
    expect(await save()).toHaveAttribute("aria-disabled", "false");
    expect(await save()).toHaveFocus();
    expect(actions.finishForm).not.toHaveBeenCalled();

    await user.keyboard("{Escape}");
    expect(screen.queryByTestId("card-dialog")).toBeNull();
  });

  it("shows that Stripe did not answer", async () => {
    stripe.confirm.mockRejectedValueOnce(new Error("The network connection was lost"));
    const { user, dialog, save } = await openCard();
    await user.click(await save());
    expect(await dialog.findByRole("alert")).toHaveTextContent("The network connection was lost");
    expect(await save()).toBeEnabled();
  });

  it("opens again after the fields did not load", async () => {
    stripe.loadError = "This session has expired.";
    const { user, actions, dialog, save } = await openCard();
    const alert = await dialog.findByRole("alert");
    expect(alert).toHaveTextContent("The payment form did not open");
    expect(alert).toHaveTextContent("This session has expired.");
    expect(dialog.queryByRole("button", { name: "Save card" })).toBeNull();

    stripe.loadError = undefined;
    await user.click(dialog.getByRole("button", { name: "Try again" }));
    expect(await save()).toBeEnabled();
    expect(actions.openCardForm).toHaveBeenCalledTimes(2);
  });

  it("has the theme of the page, also when it changes", async () => {
    const { save } = await openCard();
    await save();
    expect(stripe.sessions).toEqual([
      expect.objectContaining({
        elementsOptions: expect.objectContaining({
          appearance: expect.objectContaining({ theme: "stripe" }),
        }),
      }),
    ]);
    document.documentElement.classList.add("dark");
    await waitFor(() =>
      expect(stripe.looks).toEqual([expect.objectContaining({ theme: "night" })]),
    );
    document.documentElement.classList.remove("dark");
    await waitFor(() => expect(stripe.looks.at(-1)).toMatchObject({ theme: "stripe" }));
  });
});
