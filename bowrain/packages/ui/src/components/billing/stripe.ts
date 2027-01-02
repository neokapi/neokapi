import { loadStripe } from "@stripe/stripe-js/pure";
import type { Appearance, Stripe, StripeElementLocale } from "@stripe/stripe-js";
import { uiLocaleTag } from "@neokapi/ui-primitives";
import type { CardLook } from "./cardLook";

// Stripe.js comes from js.stripe.com, and only when a payment form opens or a
// bank asks for a confirmation. This module is loaded then too: see
// StripePaymentForm, StripeCardForm and confirmWithBank.

const loaded = new Map<string, Promise<Stripe | null>>();

/** Stripe.js for a publishable key. A failed load is tried again by the next call. */
export function stripeFor(publishableKey: string): Promise<Stripe | null> {
  let stripe = loaded.get(publishableKey);
  if (!stripe) {
    const locale = uiLocaleTag();
    stripe = loadStripe(publishableKey, {
      // Stripe has no texts for a language of ours that is not a real one.
      locale: /^[a-z]{2}(-[A-Z]{2})?$/.test(locale) ? (locale as StripeElementLocale) : "auto",
    });
    stripe.catch(() => loaded.delete(publishableKey));
    loaded.set(publishableKey, stripe);
  }
  return stripe;
}

/** What a payment page reports. */
export interface PaymentPageEvents {
  onReady: () => void;
  onPaid: () => void;
  onLoadFailed: (error: unknown) => void;
}

/** The removal of the payment page before. Stripe allows one page at a time. */
let removed: Promise<void> = Promise.resolve();

/** Shows Stripe's payment page in an element, and returns the function that removes it. */
export function mountPaymentPage(
  place: HTMLElement,
  publishableKey: string,
  clientSecret: string,
  on: PaymentPageEvents,
): () => void {
  let wanted = true;
  const page = removed.then(async () => {
    if (!wanted) return undefined;
    const stripe = await stripeFor(publishableKey);
    if (!stripe) throw new Error("Stripe.js did not load");
    if (!wanted) return undefined;
    return stripe.createEmbeddedCheckoutPage({
      clientSecret,
      onComplete: () => wanted && on.onPaid(),
    });
  });
  page.then(
    (shown) => {
      if (!wanted || !shown) return;
      shown.mount(place);
      on.onReady();
    },
    (error: unknown) => wanted && on.onLoadFailed(error),
  );
  return () => {
    wanted = false;
    removed = page.then(
      (shown) => shown?.destroy(),
      () => {},
    );
  };
}

/** What the fields for a card report. */
export interface CardFieldsEvents {
  onReady: () => void;
  onLoadFailed: (error: unknown) => void;
}

/** Stripe's fields for a card, in an element of the page. */
export interface CardFields {
  /**
   * Stores the card, with a confirmation of its bank when the bank asks for one. Returns
   * why Stripe or the bank rejected the card, and nothing when it is stored.
   */
  save: () => Promise<string | undefined>;
  restyle: (appearance: Appearance) => void;
  remove: () => void;
}

/**
 * Shows Stripe's fields for a card in an element. Each field is a frame of
 * js.stripe.com, so the card goes from the browser to Stripe.
 */
export function mountCardFields(
  place: HTMLElement,
  publishableKey: string,
  clientSecret: string,
  look: Promise<CardLook>,
  on: CardFieldsEvents,
): CardFields {
  let wanted = true;
  let latest: Appearance | undefined;
  const form = (async () => {
    const [stripe, { appearance, fonts }] = await Promise.all([stripeFor(publishableKey), look]);
    if (!stripe) throw new Error("Stripe.js did not load");
    if (!wanted) return undefined;
    const checkout = stripe.initCheckoutElementsSdk({
      clientSecret,
      elementsOptions: { appearance: latest ?? appearance, fonts, loader: "never" },
    });
    const loaded = await checkout.loadActions();
    if (loaded.type === "error") throw new Error(loaded.error.message);
    if (!wanted) return undefined;
    const fields = checkout.createPaymentElement({
      layout: "tabs",
      // The next payments use the card itself.
      wallets: { applePay: "never", googlePay: "never", link: "never" },
    });
    fields.on("ready", () => wanted && on.onReady());
    fields.on("loaderror", ({ error }) => wanted && on.onLoadFailed(new Error(error.message)));
    fields.mount(place);
    return { checkout, fields, actions: loaded.actions };
  })();
  form.catch((error: unknown) => wanted && on.onLoadFailed(error));
  return {
    save: async () => {
      const shown = await form;
      if (!shown) throw new Error("The form for the card is closed");
      const result = await shown.actions.confirm({ redirect: "if_required" });
      return result.type === "error" ? result.error.message : undefined;
    },
    restyle: (appearance) => {
      latest = appearance;
      form.then(
        (shown) => wanted && shown?.checkout.changeAppearance(appearance),
        () => {},
      );
    },
    remove: () => {
      wanted = false;
      form.then(
        (shown) => shown?.fields.destroy(),
        () => {},
      );
    },
  };
}

/** Opens the confirmation of the card's bank, and fails when it is refused. */
export async function confirmPayment(publishableKey: string, clientSecret: string): Promise<void> {
  const stripe = await stripeFor(publishableKey);
  if (!stripe) throw new Error("Stripe.js did not load");
  const { error } = await stripe.handleNextAction({ clientSecret });
  if (error) throw new Error(error.message);
}
