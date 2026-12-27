import { loadStripe } from "@stripe/stripe-js/pure";
import type { Appearance, Stripe, StripeElementLocale } from "@stripe/stripe-js";
import { uiLocaleTag } from "@neokapi/ui-primitives";

// Stripe.js comes from js.stripe.com, and only when a payment form opens or a
// bank asks for a confirmation. This module is loaded then too: see
// PaymentPanel and confirmWithBank.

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

/** Opens the confirmation of the card's bank, and fails when it is refused. */
export async function confirmPayment(publishableKey: string, clientSecret: string): Promise<void> {
  const stripe = await stripeFor(publishableKey);
  if (!stripe) throw new Error("Stripe.js did not load");
  const { error } = await stripe.handleNextAction({ clientSecret });
  if (error) throw new Error(error.message);
}

/** A colour of the page as rgb(), because the form cannot read every colour space. */
function rgb(value: string): string | undefined {
  const canvas = document.createElement("canvas");
  canvas.width = canvas.height = 1;
  const context = canvas.getContext("2d", { willReadFrequently: true });
  if (!context || !value) return undefined;
  context.fillStyle = value;
  context.fillRect(0, 0, 1, 1);
  const [r, g, b] = context.getImageData(0, 0, 1, 1).data;
  return `rgb(${r}, ${g}, ${b})`;
}

/** The form's appearance, from the design tokens of the page as it is now. */
export function appearanceOf(element: HTMLElement): Omit<Appearance, "rules"> {
  const style = getComputedStyle(element);
  const token = (name: string) => rgb(style.getPropertyValue(name).trim());
  const dark = document.documentElement.classList.contains("dark");
  const variables: Appearance["variables"] = {
    colorPrimary: token("--primary"),
    colorBackground: token("--card"),
    colorText: token("--foreground"),
    colorTextSecondary: token("--muted-foreground"),
    colorTextPlaceholder: token("--muted-foreground"),
    colorDanger: token("--destructive"),
    fontFamily: style.fontFamily,
    fontSizeBase: "14px",
    borderRadius: "8px",
    spacingUnit: "4px",
  };
  return {
    theme: dark ? "night" : "stripe",
    variables: Object.fromEntries(
      Object.entries(variables).filter(([, value]) => value !== undefined),
    ),
  };
}
