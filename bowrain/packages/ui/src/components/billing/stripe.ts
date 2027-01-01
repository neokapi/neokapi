import { loadStripe } from "@stripe/stripe-js/pure";
import type { Stripe, StripeElementLocale } from "@stripe/stripe-js";
import { uiLocaleTag } from "@neokapi/ui-primitives";

// Stripe.js comes from js.stripe.com, and only when a payment form opens or a
// bank asks for a confirmation. This module is loaded then too: see
// StripePaymentForm and confirmWithBank.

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

/** Opens the confirmation of the card's bank, and fails when it is refused. */
export async function confirmPayment(publishableKey: string, clientSecret: string): Promise<void> {
  const stripe = await stripeFor(publishableKey);
  if (!stripe) throw new Error("Stripe.js did not load");
  const { error } = await stripe.handleNextAction({ clientSecret });
  if (error) throw new Error(error.message);
}
