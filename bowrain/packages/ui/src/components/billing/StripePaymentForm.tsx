import { useEffect, useMemo, useRef, useState } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import {
  CheckoutForm,
  CheckoutFormProvider,
  useCheckoutForm,
} from "@stripe/react-stripe-js/checkout";
import type { StripeCheckoutFormConfirmEvent } from "@stripe/stripe-js";
import { ErrorNotice } from "../../errors/ErrorNotice";
import type { PaymentFormProps } from "./PaymentPanel";
import { appearanceOf, stripeFor } from "./stripe";

/**
 * Stripe's payment form. The fields are in a frame of js.stripe.com, so the
 * card's data goes from the browser to Stripe.
 */
export default function StripePaymentForm({
  publishableKey,
  clientSecret,
  ...on
}: PaymentFormProps) {
  const root = useRef<HTMLDivElement>(null);
  const [mounted, setMounted] = useState(false);
  useEffect(() => setMounted(true), []);
  return (
    <div ref={root}>
      {mounted && root.current && (
        <Provider
          publishableKey={publishableKey}
          clientSecret={clientSecret}
          root={root.current}
          {...on}
        />
      )}
    </div>
  );
}

function Provider({
  publishableKey,
  clientSecret,
  root,
  ...on
}: PaymentFormProps & { root: HTMLElement }) {
  // The provider reads its options once. Fields follows a later change of the theme.
  const options = useMemo(
    () => ({ clientSecret, appearance: appearanceOf(root) }),
    [clientSecret, root],
  );
  const stripe = useMemo(() => stripeFor(publishableKey), [publishableKey]);
  const { onLoadFailed } = on;
  useEffect(() => {
    let current = true;
    stripe.catch((error: unknown) => {
      if (current) onLoadFailed(error);
    });
    return () => {
      current = false;
    };
  }, [stripe, onLoadFailed]);
  return (
    <CheckoutFormProvider stripe={stripe} options={options}>
      <Fields root={root} {...on} />
    </CheckoutFormProvider>
  );
}

function Fields({
  root,
  onReady,
  onSubmitting,
  onPaid,
  onLoadFailed,
}: Omit<PaymentFormProps, "publishableKey" | "clientSecret"> & { root: HTMLElement }) {
  const state = useCheckoutForm();
  const [failed, setFailed] = useState<unknown>(null);
  const checkout = state.type === "success" ? state.checkout : undefined;

  useEffect(() => {
    if (state.type === "error") onLoadFailed(new Error(state.error.message));
  }, [state, onLoadFailed]);

  // A change between light and dark while the form is open.
  const change = checkout?.changeAppearance;
  useEffect(() => {
    if (!change) return;
    const observer = new MutationObserver(() => change(appearanceOf(root)));
    observer.observe(document.documentElement, { attributes: true, attributeFilter: ["class"] });
    return () => observer.disconnect();
  }, [change, root]);

  if (!checkout) return null;

  const confirm = async (event: StripeCheckoutFormConfirmEvent) => {
    setFailed(null);
    onSubmitting(true);
    try {
      const result = await checkout.confirm({ formConfirmEvent: event, redirect: "if_required" });
      if (result.type === "success") onPaid();
      // The form shows the message of a declined card or a wrong field itself.
    } catch (error) {
      setFailed(error);
    } finally {
      onSubmitting(false);
    }
  };

  return (
    <div className="space-y-3">
      <CheckoutForm onReady={onReady} onConfirm={(event) => void confirm(event)} />
      {failed !== null && (
        <ErrorNotice variant="inline" error={failed} title={t("The payment did not go through")} />
      )}
    </div>
  );
}
